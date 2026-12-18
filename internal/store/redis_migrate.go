package store

import (
	"bufio"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	bolt "go.etcd.io/bbolt"
)

const (
	// MigrationMaxInputBytes bounds the JSON transfer payload and raw TSV input.
	MigrationMaxInputBytes = 32 << 20
	// MigrationMaxEntries bounds the number of retained migration records.
	MigrationMaxEntries = 100_000
)

// LegacyLinkEntry represents one short-link record migrated from a legacy Linkvirel Redis store.
type LegacyLinkEntry struct {
	Code            string
	URL             string
	ExpiryEstimated bool  `json:",omitempty"` // Set only for Redis TIME + PTTL estimates.
	ExpiresAtMS     int64 // Unix milliseconds; 0 or -1 means no expiration
}

// migrationBudget bounds retained records independently of serialization.
type migrationBudget struct {
	bytes int
	count int
}

func (p *migrationBudget) add(entry LegacyLinkEntry) error {
	if p.count >= MigrationMaxEntries {
		return errors.New("migration input exceeds 100,000 records")
	}
	if !ValidShortCode(entry.Code) || !utf8.ValidString(entry.URL) || strings.TrimSpace(entry.URL) == "" || !ValidLegacyExpiry(entry.ExpiresAtMS) {
		return errors.New("invalid legacy short link")
	}
	size := len(entry.Code) + len(entry.URL)
	if size > MigrationMaxInputBytes-p.bytes {
		return errors.New("migration input exceeds 32 MiB of raw code and URL data")
	}
	p.bytes += size
	p.count++
	return nil
}

// WriteLegacyMigrationPayload validates and encodes records for container import.
func WriteLegacyMigrationPayload(dst io.Writer, entries []LegacyLinkEntry) error {
	var budget migrationBudget
	encodedSize := 2 // Opening and closing array brackets.
	for i, entry := range entries {
		if err := budget.add(entry); err != nil {
			return err
		}
		data, err := json.Marshal(entry)
		if err != nil {
			return err
		}
		encodedSize += len(data)
		if i > 0 {
			encodedSize++
		}
	}
	if encodedSize > MigrationMaxInputBytes {
		return fmt.Errorf("encoded migration payload is %d bytes, exceeding 32 MiB (raw code and URL data: %d bytes)", encodedSize, budget.bytes)
	}

	if _, err := io.WriteString(dst, "["); err != nil {
		return err
	}
	for i, entry := range entries {
		data, err := json.Marshal(entry)
		if err != nil {
			return err
		}
		if i > 0 {
			if _, err := io.WriteString(dst, ","); err != nil {
				return err
			}
		}
		if _, err := dst.Write(data); err != nil {
			return err
		}
	}
	_, err := io.WriteString(dst, "]")
	return err
}

// ValidLegacyExpiry reports whether an expiry can be represented in a stored
// short link. A value of 0 or -1 denotes a permanent link.
func ValidLegacyExpiry(expiryMS int64) bool {
	if expiryMS == 0 || expiryMS == -1 {
		return true
	}
	return expiryMS > 0 && time.UnixMilli(expiryMS).UTC().Year() <= 9999
}

// ImportLegacyLinks writes migrated short links atomically without replacing active links.
func (s *DB) ImportLegacyLinks(entries []LegacyLinkEntry) (int, error) {
	return s.ImportLegacyLinksContext(context.Background(), entries)
}
func (s *DB) ImportLegacyLinksContext(ctx context.Context, entries []LegacyLinkEntry) (int, error) {
	imported := 0
	err := s.updateContext(ctx, func(tx *bolt.Tx) error {
		now := s.now().UTC().Round(0)
		b := tx.Bucket(bucketShortLinks)
		for _, item := range entries {
			if err := ctx.Err(); err != nil {
				return err
			}
			code := item.Code
			target := item.URL
			if !ValidShortCode(code) || !utf8.ValidString(target) || strings.TrimSpace(target) == "" || !ValidLegacyExpiry(item.ExpiresAtMS) {
				return fmt.Errorf("invalid legacy short link %q", code)
			}
			var exp time.Time
			if item.ExpiresAtMS > 0 {
				exp = time.UnixMilli(item.ExpiresAtMS).UTC()
				if !exp.After(now) {
					continue
				}
			}
			if existing := b.Get([]byte(code)); existing != nil {
				var old ShortLink
				if err := json.Unmarshal(existing, &old); err != nil || old.Code != code {
					return fmt.Errorf("existing short link %q is invalid", code)
				}
				if old.ExpiresAt.IsZero() || old.ExpiresAt.After(now) {
					sameExpiry := old.ExpiresAt.Equal(exp)
					if item.ExpiryEstimated && !old.ExpiresAt.IsZero() && !exp.IsZero() {
						delta := old.ExpiresAt.Sub(exp)
						sameExpiry = delta >= -2*time.Millisecond && delta <= 2*time.Millisecond
					}
					if old.URL != target || !sameExpiry {
						return fmt.Errorf("existing short link %q conflicts with migration", code)
					}
					imported++
					continue
				}
			}
			rec := ShortLink{
				Code:      code,
				URL:       target,
				CreatedAt: now,
				ExpiresAt: exp,
				Imported:  true,
			}
			raw, err := json.Marshal(rec)
			if err != nil {
				return err
			}
			if err := putIndexedShortLink(tx, rec, raw); err != nil {
				return err
			}
			imported++
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return imported, nil
}

// ParseLegacyTSV reads `code\turl` with an optional Unix expiry in seconds or milliseconds.
func ParseLegacyTSV(r io.Reader) ([]LegacyLinkEntry, error) {
	return ParseLegacyTSVWithExpiryUnit(r, "auto")
}

// ParseLegacyTSVWithExpiryUnit reads the expiry column using the specified Unix timestamp unit.
// Use an explicit unit for historical or ambiguous timestamps.
func ParseLegacyTSVWithExpiryUnit(r io.Reader, unit string) ([]LegacyLinkEntry, error) {
	switch unit {
	case "auto", "seconds", "milliseconds":
	default:
		return nil, errors.New("TSV expiry unit must be auto, seconds, or milliseconds")
	}
	limited := &io.LimitedReader{R: r, N: MigrationMaxInputBytes + 1}
	scanner := bufio.NewScanner(limited)
	scanner.Buffer(make([]byte, 64<<10), 1<<20)
	var out []LegacyLinkEntry
	for lineNumber := 1; scanner.Scan(); lineNumber++ {
		line := scanner.Text()
		if lineNumber == 1 {
			line = strings.TrimPrefix(line, "\uFEFF")
		}
		if strings.ContainsRune(line, '\uFEFF') {
			return nil, fmt.Errorf("invalid TSV line %d: unexpected BOM", lineNumber)
		}
		if strings.TrimSpace(line) == "" {
			continue
		}
		if len(out) >= MigrationMaxEntries {
			return nil, errors.New("TSV input exceeds the supported record count")
		}
		parts := strings.Split(line, "\t")
		if len(parts) < 2 || len(parts) > 3 {
			return nil, fmt.Errorf("invalid TSV line %d: expected 2 or 3 columns", lineNumber)
		}
		if shortCodeRe.MatchString(parts[0]) && !ValidShortCode(parts[0]) {
			return nil, fmt.Errorf("invalid TSV line %d: reserved short code", lineNumber)
		}
		if !ValidShortCode(parts[0]) || !utf8.ValidString(parts[1]) || strings.TrimSpace(parts[1]) == "" {
			return nil, fmt.Errorf("invalid TSV line %d: invalid short code or URL", lineNumber)
		}
		var expMS int64
		if len(parts) >= 3 && strings.TrimSpace(parts[2]) != "" {
			v, err := strconv.ParseInt(strings.TrimSpace(parts[2]), 10, 64)
			if err != nil {
				return nil, fmt.Errorf("invalid TSV line %d: expiry must be an integer", lineNumber)
			}
			if v < -1 {
				return nil, fmt.Errorf("invalid TSV line %d: expiry must be -1, 0, or a positive timestamp", lineNumber)
			}
			if v > 0 {
				if unit == "auto" && v >= 10_000_000_000 && v < 100_000_000_000 {
					return nil, fmt.Errorf("invalid TSV line %d: ambiguous expiry; set --tsv-expiry-unit", lineNumber)
				}
				expMS = v
				if unit == "seconds" || (unit == "auto" && v < 100_000_000_000) {
					if v > math.MaxInt64/1000 {
						return nil, fmt.Errorf("invalid TSV line %d: expiry cannot be stored", lineNumber)
					}
					expMS = v * 1000
				}
			}
			if !ValidLegacyExpiry(expMS) {
				return nil, fmt.Errorf("invalid TSV line %d: expiry cannot be stored", lineNumber)
			}
		}
		entry := LegacyLinkEntry{Code: parts[0], URL: parts[1], ExpiresAtMS: expMS}
		out = append(out, entry)
	}
	if limited.N == 0 {
		return nil, errors.New("TSV input exceeds the byte limit")
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("read legacy TSV: %w", err)
	}
	return out, nil
}

// DumpFromLiveRedis connects directly to a Redis server using minimal RESP2,
// enumerates string short-link keys + PEXPIRETIME, and returns them for atomic bbolt import.
func DumpFromLiveRedis(addr, password string, timeout time.Duration) ([]LegacyLinkEntry, error) {
	return DumpFromLiveRedisContext(context.Background(), addr, password, timeout)
}

// DumpFromLiveRedisContext allows a migration to be canceled while reading Redis.
// timeout bounds connection establishment and idle network operations.
func DumpFromLiveRedisContext(ctx context.Context, addr, password string, timeout time.Duration) ([]LegacyLinkEntry, error) {
	entries, _, err := ScanLiveRedisShortLinks(ctx, addr, password, timeout, false)
	return entries, err
}

// ScanLiveRedisShortLinks also returns the count of skipped non-short-link keys.
func ScanLiveRedisShortLinks(ctx context.Context, addr, password string, timeout time.Duration, strict bool) ([]LegacyLinkEntry, int, error) {
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	conn, err := dialRedisMigration(ctx, addr, timeout)
	if err != nil {
		return nil, 0, err
	}
	defer conn.Close()
	stopCancel := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stopCancel()
	entries, skipped, err := dumpFromRedis(&redisIdleTimeoutConn{Conn: conn, timeout: timeout}, password, strict)
	if contextErr := ctx.Err(); contextErr != nil {
		return nil, 0, contextErr
	}
	return entries, skipped, err
}

func dialRedisMigration(ctx context.Context, addr string, timeout time.Duration) (net.Conn, error) {
	dialer := &net.Dialer{Timeout: timeout}
	if strings.HasPrefix(addr, "rediss://") {
		u, err := url.Parse(addr)
		if err != nil || u.Hostname() == "" || u.User != nil || (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.ForceQuery || strings.Contains(addr, "#") {
			return nil, errors.New("invalid Redis TLS address: expected rediss://host[:port]")
		}
		port := u.Port()
		if port == "" {
			port = "6379"
		}
		tlsDialer := tls.Dialer{NetDialer: dialer, Config: &tls.Config{MinVersion: tls.VersionTLS12}}
		conn, err := tlsDialer.DialContext(ctx, "tcp", net.JoinHostPort(u.Hostname(), port))
		if err != nil {
			return nil, fmt.Errorf("connect to Redis with TLS: %w", err)
		}
		return conn, nil
	}
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, errors.New("invalid Redis address: expected loopback host:port or rediss://host[:port]")
	}
	if ip, err := netip.ParseAddr(host); err == nil && ip.Unmap().IsLoopback() {
		return dialer.DialContext(ctx, "tcp", addr)
	}
	if strings.EqualFold(host, "localhost") {
		for _, address := range []string{"127.0.0.1", "::1"} {
			if conn, dialErr := dialer.DialContext(ctx, "tcp", net.JoinHostPort(address, port)); dialErr == nil {
				return conn, nil
			} else {
				err = dialErr
			}
		}
		return nil, err
	}
	return nil, errors.New("remote Redis migration requires rediss://")
}

type redisIdleTimeoutConn struct {
	net.Conn
	timeout time.Duration
}

func (c *redisIdleTimeoutConn) Read(p []byte) (int, error) {
	if err := c.SetReadDeadline(time.Now().Add(c.timeout)); err != nil {
		return 0, err
	}
	return c.Conn.Read(p)
}

func (c *redisIdleTimeoutConn) Write(p []byte) (int, error) {
	if err := c.SetWriteDeadline(time.Now().Add(c.timeout)); err != nil {
		return 0, err
	}
	return c.Conn.Write(p)
}

func dumpFromRedis(conn io.ReadWriter, password string, strict bool) ([]LegacyLinkEntry, int, error) {
	br := bufio.NewReader(conn)
	if password != "" {
		if _, err := respCmd(conn, br, "AUTH", password); err != nil {
			return nil, 0, fmt.Errorf("redis AUTH failed: %w", err)
		}
	}

	keys, skipped, err := scanRedisKeys(conn, br, strict)
	if err != nil {
		return nil, 0, err
	}
	var entries []LegacyLinkEntry
	var budget migrationBudget
	expiryCommand := ""
	for _, key := range keys {
		tVal, err := respCmd(conn, br, "TYPE", key)
		if err != nil {
			return nil, 0, fmt.Errorf("redis TYPE for %q: %w", key, err)
		}
		if tVal == "none" {
			continue // The key expired after SCAN.
		}
		if tVal != "string" {
			return nil, 0, fmt.Errorf("redis key %q has unexpected type %v", key, tVal)
		}
		uVal, err := respCmd(conn, br, "GET", key)
		if err != nil {
			return nil, 0, fmt.Errorf("redis GET for %q: %w", key, err)
		}
		if uVal == nil {
			continue // The key expired after TYPE.
		}
		urlStr, _ := uVal.(string)
		if !utf8.ValidString(urlStr) || strings.TrimSpace(urlStr) == "" {
			return nil, 0, fmt.Errorf("redis GET for %q returned an invalid value", key)
		}
		if expiryCommand == "" {
			expiryCommand, err = redisExpiryCommand(conn, br)
			if err != nil {
				return nil, 0, err
			}
		}
		var expiryReply any
		if expiryCommand == "PEXPIRETIME" {
			expiryReply, err = respCmd(conn, br, expiryCommand, key)
			// Older servers can deny COMMAND INFO yet lack PEXPIRETIME.
			// Retry only an unknown command, never an ACL or transport failure.
			var response redisResponseError
			if errors.As(err, &response) && strings.HasPrefix(strings.ToLower(string(response)), "err unknown command") {
				expiryCommand = "EVAL"
			}
		}
		if expiryCommand == "EVAL" {
			// Use the Redis server's clock to avoid migration-clock skew.
			const expiryScript = `local now = redis.call('TIME')
local ttl = redis.call('PTTL', KEYS[1])
if ttl < 0 then return ttl end
return now[1] * 1000 + math.floor(now[2] / 1000) + ttl`
			expiryReply, err = respCmd(conn, br, "EVAL", expiryScript, "1", key)
		}
		if err != nil {
			return nil, 0, fmt.Errorf("redis expiry lookup for %q: %w", key, err)
		}
		expiry, ok := expiryReply.(int64)
		if !ok || expiry < -2 || expiry == 0 {
			return nil, 0, fmt.Errorf("redis expiry lookup for %q returned an invalid expiry", key)
		}
		if expiry == -2 {
			continue
		}
		expMS := max(0, expiry)

		if !ValidLegacyExpiry(expMS) {
			return nil, 0, fmt.Errorf("redis expiry lookup for %q returned an unrepresentable expiry", key)
		}
		entry := LegacyLinkEntry{Code: key, URL: urlStr, ExpiresAtMS: expMS, ExpiryEstimated: expiryCommand == "EVAL"}
		if err := budget.add(entry); err != nil {
			return nil, 0, err
		}
		entries = append(entries, entry)
	}
	return entries, skipped, nil
}

func redisExpiryCommand(conn io.Writer, br *bufio.Reader) (string, error) {
	reply, err := respCmd(conn, br, "COMMAND", "INFO", "PEXPIRETIME")
	if err != nil {
		var serverError redisResponseError
		if errors.As(err, &serverError) {
			// Redis ACLs may block COMMAND while allowing PEXPIRETIME.
			return "PEXPIRETIME", nil
		}
		return "", fmt.Errorf("probe Redis expiry capability: %w", err)
	}
	commands, ok := reply.([]any)
	if !ok || len(commands) != 1 {
		return "", errors.New("invalid Redis COMMAND INFO response")
	}
	if commands[0] == nil {
		return "EVAL", nil
	}
	command, ok := commands[0].([]any)
	if !ok || len(command) == 0 || command[0] != "pexpiretime" {
		return "", errors.New("invalid Redis expiry command metadata")
	}
	return "PEXPIRETIME", nil
}

type redisResponseError string

func (e redisResponseError) Error() string { return string(e) }

const (
	// Keep reply allocation, cursor iterations and raw scan work independent
	// of the retained short code limit. Duplicate keys still cost work.
	maxRESPArrayItems = 100_000
	maxRedisScanPages = 100_000
	maxRedisScanItems = 4 * MigrationMaxEntries
	maxRESPBulkBytes  = 1 << 20
	maxRESPReplyBytes = 16 << 20
)

func scanRedisKeys(conn io.Writer, br *bufio.Reader, strict bool) ([]string, int, error) {
	cursor := "0"
	seen := make(map[[sha256.Size]byte]struct{})
	var keys []string
	skipped := 0
	remaining := maxRedisScanItems
	for page := 0; page < maxRedisScanPages; page++ {
		reply, err := respCmd(conn, br, "SCAN", cursor, "COUNT", "256")
		if err != nil {
			return nil, 0, fmt.Errorf("redis SCAN failed: %w", err)
		}
		fields, ok := reply.([]any)
		if !ok || len(fields) != 2 {
			return nil, 0, errors.New("unexpected Redis SCAN response")
		}
		rawCursor, ok := fields[0].(string)
		next, err := strconv.ParseUint(rawCursor, 10, 64)
		if !ok || err != nil {
			return nil, 0, errors.New("invalid Redis SCAN cursor")
		}
		batch, ok := fields[1].([]any)
		if !ok {
			return nil, 0, errors.New("invalid Redis SCAN key list")
		}
		if len(batch) > remaining {
			return nil, 0, errors.New("Redis SCAN exceeded the scan item limit")
		}
		remaining -= len(batch)
		for _, value := range batch {
			key, ok := value.(string)
			if !ok {
				return nil, 0, errors.New("invalid Redis SCAN key")
			}
			keyID := sha256.Sum256([]byte(key))
			if _, present := seen[keyID]; present {
				continue
			}
			seen[keyID] = struct{}{}
			if strings.HasPrefix(key, "myurl:") || !ValidShortCode(key) {
				if shortCodeRe.MatchString(key) {
					return nil, 0, errors.New("Redis SCAN encountered a reserved short code")
				}
				if strict && !strings.HasPrefix(key, "myurl:") {
					return nil, 0, errors.New("Redis SCAN encountered a key that is not a valid short code")
				}
				skipped++
				continue
			}
			if len(keys) >= MigrationMaxEntries {
				return nil, 0, errors.New("Redis SCAN exceeded the short-link candidate limit")
			}
			keys = append(keys, key)
		}
		if next == 0 {
			return keys, skipped, nil
		}
		cursor = strconv.FormatUint(next, 10)
	}
	return nil, 0, errors.New("Redis SCAN exceeded the supported page count")
}

func respCmd(w io.Writer, br *bufio.Reader, args ...string) (any, error) {
	var sb strings.Builder
	fmt.Fprintf(&sb, "*%d\r\n", len(args))
	for _, a := range args {
		fmt.Fprintf(&sb, "$%d\r\n%s\r\n", len(a), a)
	}
	command := sb.String()
	if n, err := io.WriteString(w, command); err != nil {
		return nil, err
	} else if n != len(command) {
		return nil, io.ErrShortWrite
	}
	if args[0] == "COMMAND" {
		remaining := maxRESPReplyBytes
		return readRESPValue(br, 0, 7, &remaining)
	}
	return readRESP(br)
}

func readRESP(br *bufio.Reader) (any, error) {
	remaining := maxRESPReplyBytes
	return readRESPValue(br, 0, 2, &remaining)
}

func readRESPValue(br *bufio.Reader, depth, maxDepth int, remaining *int) (any, error) {
	// SCAN contains one nested key array.
	const maxHeaderBytes = 64 << 10
	var lineBytes []byte
	for {
		part, err := br.ReadSlice('\n')
		if len(lineBytes)+len(part) > maxHeaderBytes {
			return nil, errors.New("RESP header too large")
		}
		if len(part) > *remaining {
			return nil, errors.New("RESP reply too large")
		}
		*remaining -= len(part)
		lineBytes = append(lineBytes, part...)
		if err == bufio.ErrBufferFull {
			continue
		}
		if err != nil {
			return nil, err
		}
		break
	}
	line := string(lineBytes)
	if len(line) < 3 || !strings.HasSuffix(line, "\r\n") {
		return nil, errors.New("malformed RESP line")
	}
	prefix := line[0]
	payload := line[1 : len(line)-2]
	switch prefix {
	case '+':
		return payload, nil
	case '-':
		return nil, redisResponseError(payload)
	case ':':
		return strconv.ParseInt(payload, 10, 64)
	case '$':
		n, err := strconv.Atoi(payload)
		if err != nil {
			return nil, err
		}
		if n == -1 {
			return nil, nil
		}
		if n < 0 || n > maxRESPBulkBytes {
			return nil, errors.New("invalid RESP bulk length")
		}
		if n+2 > *remaining {
			return nil, errors.New("RESP reply too large")
		}
		*remaining -= n + 2
		buf, err := io.ReadAll(io.LimitReader(br, int64(n)+2))
		if err != nil {
			return nil, err
		}
		if len(buf) != n+2 {
			return nil, io.ErrUnexpectedEOF
		}
		if buf[n] != '\r' || buf[n+1] != '\n' {
			return nil, errors.New("invalid RESP bulk terminator")
		}
		return string(buf[:n]), nil
	case '*':
		if depth >= maxDepth {
			return nil, errors.New("nested RESP arrays are not supported")
		}
		n, err := strconv.Atoi(payload)
		if err != nil {
			return nil, err
		}
		if n == -1 {
			return nil, nil
		}
		if n < 0 || n > maxRESPArrayItems {
			return nil, errors.New("invalid RESP array length")
		}
		var arr []any
		for i := 0; i < n; i++ {
			v, err := readRESPValue(br, depth+1, maxDepth, remaining)
			if err != nil {
				return nil, err
			}
			arr = append(arr, v)
		}
		return arr, nil
	default:
		return nil, fmt.Errorf("unknown RESP prefix %q", prefix)
	}
}
