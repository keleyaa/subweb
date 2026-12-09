// Package managedlinks implements an opt-in subscription namespace independent of Linkvirel.
package managedlinks

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/keleyaa/subweb/services/gateway/internal/conversion"
	_ "modernc.org/sqlite"
)

const maxSnapshot = 256 << 10
const ttl = 90 * 24 * time.Hour
const limit = 128

const schema = `CREATE TABLE IF NOT EXISTS subscriptions (
	owner BLOB PRIMARY KEY NOT NULL, access TEXT NOT NULL UNIQUE, query TEXT NOT NULL,
	expires INTEGER NOT NULL, keep INTEGER NOT NULL,
	result TEXT NOT NULL DEFAULT 'never', checked INTEGER NOT NULL DEFAULT 0,
	success INTEGER NOT NULL DEFAULT 0, mime TEXT NOT NULL DEFAULT '', snapshot BLOB
)`

type Handler struct {
	db             *sql.DB
	admin          [32]byte
	base           string
	allowSnapshots bool
	converter      http.Handler
	recognize      func([]byte) bool
	now            func() time.Time
	flights        chan struct{}
}

func Open(dir, admin, apiHost string, allowSnapshots bool, converter http.Handler, recognize func([]byte) bool) (*Handler, error) {
	if !filepath.IsAbs(dir) || !validToken(admin) || apiHost == "" || converter == nil || recognize == nil {
		return nil, errors.New("managed subscription configuration is invalid")
	}
	canonical, err := filepath.EvalSymlinks(dir)
	if err != nil || canonical != dir {
		return nil, errors.New("managed subscription directory is unavailable")
	}
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return nil, errors.New("managed subscription directory must be private")
	}
	path := filepath.Join(dir, "managed.sqlite")
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err == nil {
		err = file.Close()
	} else if errors.Is(err, os.ErrExist) {
		info, err = os.Lstat(path)
		if err == nil && (!info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0) {
			err = errors.New("unsafe file mode")
		}
	}
	if err != nil {
		return nil, errors.New("managed subscription database is unavailable")
	}
	dsn := (&url.URL{Scheme: "file", Path: path, RawQuery: "_pragma=secure_delete%281%29"}).String()
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, errors.New("managed subscription database is unavailable")
	}
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(schema); err != nil {
		_ = db.Close()
		return nil, errors.New("initialize managed subscriptions")
	}
	if !allowSnapshots {
		if _, err := db.Exec(`UPDATE subscriptions SET snapshot=NULL,mime='' WHERE snapshot IS NOT NULL`); err != nil {
			_ = db.Close()
			return nil, errors.New("disable managed subscription snapshots")
		}
	}
	return &Handler{db: db, admin: sha256.Sum256([]byte(admin)), base: "https://" + apiHost, allowSnapshots: allowSnapshots,
		converter: converter, recognize: recognize, now: time.Now, flights: make(chan struct{}, 8)}, nil
}

func (h *Handler) Close() error { return h.db.Close() }

func token() (string, error) {
	var data [32]byte
	if _, err := rand.Read(data[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(data[:]), nil
}

func validToken(v string) bool {
	if len(v) != 64 {
		return false
	}
	_, err := hex.DecodeString(v)
	return err == nil && v == strings.ToLower(v)
}

type action struct {
	Action        string `json:"action"`
	AdminToken    string `json:"adminToken"`
	OwnerToken    string `json:"ownerToken"`
	ConversionURL string `json:"conversionUrl"`
	KeepSnapshot  bool   `json:"keepSnapshot"`
}

type state struct {
	URL             string `json:"url,omitempty"`
	OwnerToken      string `json:"ownerToken,omitempty"`
	ExpiresAt       int64  `json:"expiresAt,omitempty"`
	LastResult      string `json:"lastResult,omitempty"`
	LastChecked     int64  `json:"lastChecked,omitempty"`
	LastSuccess     int64  `json:"lastSuccess,omitempty"`
	SnapshotEnabled bool   `json:"snapshotEnabled,omitempty"`
	Revoked         bool   `json:"revoked,omitempty"`
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.URL.RawQuery != "" {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	select {
	case h.flights <- struct{}{}:
		defer func() { <-h.flights }()
	default:
		w.WriteHeader(http.StatusTooManyRequests)
		return
	}
	if r.Method == http.MethodPost && r.URL.Path == "/managed-api/links" {
		h.manage(w, r)
		return
	}
	if code, ok := strings.CutPrefix(r.URL.Path, "/managed/"); ok && r.Method == http.MethodGet && validToken(code) {
		h.serveLink(w, r, code)
		return
	}
	w.WriteHeader(http.StatusNotFound)
}

func (h *Handler) manage(w http.ResponseWriter, r *http.Request) {
	if !strings.EqualFold(strings.TrimSpace(strings.SplitN(r.Header.Get("Content-Type"), ";", 2)[0]), "application/json") {
		w.WriteHeader(http.StatusUnsupportedMediaType)
		return
	}
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 20<<10))
	d.DisallowUnknownFields()
	var input action
	if d.Decode(&input) != nil || d.Decode(new(any)) != io.EOF {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	ctx, now := r.Context(), h.now().Unix()
	var result state
	var err error
	status := http.StatusOK
	if input.Action == "create" {
		admin := sha256.Sum256([]byte(input.AdminToken))
		if subtle.ConstantTimeCompare(admin[:], h.admin[:]) != 1 {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		query, valid := h.conversionQuery(input.ConversionURL)
		if !valid || (input.KeepSnapshot && !h.allowSnapshots) {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		result, err = h.create(ctx, now, query, input.KeepSnapshot)
		status = http.StatusCreated
	} else {
		if !validToken(input.OwnerToken) {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		owner := sha256.Sum256([]byte(input.OwnerToken))
		result, err = h.ownerAction(ctx, now, owner[:], input.Action)
	}
	switch {
	case errors.Is(err, sql.ErrNoRows):
		w.WriteHeader(http.StatusNotFound)
		return
	case errors.Is(err, errInvalidAction):
		w.WriteHeader(http.StatusBadRequest)
		return
	case err != nil:
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(result)
}

var errInvalidAction = errors.New("invalid action")

func (h *Handler) ownerAction(ctx context.Context, now int64, owner []byte, action string) (state, error) {
	switch action {
	case "status":
	case "rotate":
		access, err := token()
		if err != nil {
			return state{}, err
		}
		row := h.db.QueryRowContext(ctx, `UPDATE subscriptions SET access=? WHERE owner=? AND expires>?
		 RETURNING access,expires,result,checked,success,keep`, access, owner, now)
		return h.scanState(row)
	case "revoke":
		res, err := h.db.ExecContext(ctx, `DELETE FROM subscriptions WHERE owner=? AND expires>?`, owner, now)
		if err != nil {
			return state{}, err
		}
		n, err := res.RowsAffected()
		if n == 0 && err == nil {
			err = sql.ErrNoRows
		}
		return state{Revoked: n == 1}, err
	default:
		return state{}, errInvalidAction
	}
	return h.scanState(h.db.QueryRowContext(ctx, `SELECT access,expires,result,checked,success,keep FROM subscriptions WHERE owner=? AND expires>?`, owner, now))
}

func (h *Handler) scanState(row *sql.Row) (state, error) {
	var s state
	var access string
	err := row.Scan(&access, &s.ExpiresAt, &s.LastResult, &s.LastChecked, &s.LastSuccess, &s.SnapshotEnabled)
	if err == nil {
		s.URL = h.base + "/managed/" + access
	}
	s.SnapshotEnabled = s.SnapshotEnabled && h.allowSnapshots
	return s, err
}

func (h *Handler) conversionQuery(value string) (string, bool) {
	parsed, err := url.Parse(value)
	if err != nil || parsed.User != nil || strings.Contains(value, "#") || parsed.Scheme+"://"+parsed.Host != h.base ||
		parsed.EscapedPath() != "/sub" || len(parsed.RawQuery) == 0 || len(parsed.RequestURI()) > 16<<10 {
		return "", false
	}
	query, err := url.ParseQuery(parsed.RawQuery)
	if err != nil || query.Get("target") == "" || query.Get("url") == "" {
		return "", false
	}
	for key, items := range query {
		if len(items) != 1 {
			return "", false
		}
		switch key {
		case "target", "ver", "url", "config", "include", "exclude", "emoji", "udp", "sort", "list", "scv", "append_type", "filename", "native", "direct", "dedupe":
		default:
			return "", false
		}
	}
	return query.Encode(), true
}

func (h *Handler) create(ctx context.Context, now int64, query string, keep bool) (state, error) {
	ownerToken, err := token()
	if err != nil {
		return state{}, err
	}
	access, err := token()
	if err != nil {
		return state{}, err
	}
	owner := sha256.Sum256([]byte(ownerToken))
	if _, err := h.db.ExecContext(ctx, `DELETE FROM subscriptions WHERE expires<=?`, now); err != nil {
		return state{}, err
	}
	expires := now + int64(ttl.Seconds())
	result, err := h.db.ExecContext(ctx, `INSERT INTO subscriptions(owner,access,query,expires,keep)
	 SELECT ?,?,?,?,? WHERE (SELECT count(*) FROM subscriptions) < ?`, owner[:], access, query, expires, keep, limit)
	if err != nil {
		return state{}, err
	}
	if n, err := result.RowsAffected(); n != 1 || err != nil {
		return state{}, errors.New("managed subscription capacity reached")
	}
	return state{URL: h.base + "/managed/" + access, OwnerToken: ownerToken, ExpiresAt: expires, LastResult: "never", SnapshotEnabled: keep}, nil
}

func (h *Handler) serveLink(w http.ResponseWriter, r *http.Request, access string) {
	ctx := r.Context()
	var query string
	var keep bool
	err := h.db.QueryRowContext(ctx, `SELECT query,keep FROM subscriptions WHERE access=? AND expires>?`, access, h.now().Unix()).Scan(&query, &keep)
	if errors.Is(err, sql.ErrNoRows) {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	if err != nil {
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	accessHash := sha256.Sum256([]byte(access))
	subRequest := r.Clone(conversion.WithClientScope(ctx, "managed:"+hex.EncodeToString(accessHash[:])))
	if subRequest.RemoteAddr == "" {
		subRequest.RemoteAddr = "127.0.0.1:0"
	}
	subRequest.URL = &url.URL{Path: "/sub", RawQuery: query}
	subRequest.RequestURI = subRequest.URL.RequestURI()
	output := &capture{header: make(http.Header)}
	h.converter.ServeHTTP(output, subRequest)
	if ctx.Err() != nil {
		return
	}
	mime := strings.TrimSpace(strings.SplitN(output.header.Get("Content-Type"), ";", 2)[0])
	valid := output.status == http.StatusOK && !output.oversize && allowedMIME(mime) && h.recognize(output.body)
	now := h.now().Unix()
	var row *sql.Row
	status := http.StatusBadGateway
	note := "failed"
	if valid {
		var snapshot []byte
		var storedMIME string
		if keep && h.allowSnapshots && len(output.body) <= maxSnapshot {
			snapshot, storedMIME = output.body, mime
		}
		row = h.db.QueryRowContext(ctx, `UPDATE subscriptions SET result='live',checked=?,success=?,snapshot=?,mime=?
		 WHERE access=? AND expires>? RETURNING access`, now, now, snapshot, storedMIME, access, now)
	} else {
		// Access/policy errors and rate limits are not bypassed with a snapshot.
		if output.status == http.StatusTooManyRequests || output.status == http.StatusForbidden || output.status == http.StatusBadRequest {
			status, note = output.status, "rejected"
		}
		row = h.db.QueryRowContext(ctx, `UPDATE subscriptions SET result=?,checked=? WHERE access=? AND expires>?
		 RETURNING access`, note, now, access, now)
	}
	var stillActive string
	if err := row.Scan(&stillActive); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			w.WriteHeader(http.StatusNotFound)
		} else {
			w.WriteHeader(http.StatusServiceUnavailable)
		}
		return
	}
	if valid {
		writeSubscription(w, mime, managedContent(output.body, h.base+"/managed/"+access))
		return
	}
	if keep && h.allowSnapshots && note == "failed" {
		var snapshot []byte
		var storedMIME string
		if err := h.db.QueryRowContext(ctx, `SELECT mime,snapshot FROM subscriptions WHERE access=? AND keep=1 AND expires>?`, access, h.now().Unix()).Scan(&storedMIME, &snapshot); err == nil &&
			len(snapshot) > 0 && len(snapshot) <= maxSnapshot && allowedMIME(storedMIME) {
			w.Header().Set("X-Subscription-Status", "stale")
			writeSubscription(w, storedMIME, managedContent(snapshot, h.base+"/managed/"+access))
			return
		}
	}
	w.WriteHeader(status)
}

func allowedMIME(mime string) bool {
	switch mime {
	case "application/yaml", "text/yaml", "text/x-yaml", "application/json", "text/plain", "application/octet-stream":
		return true
	default:
		return false
	}
}

func writeSubscription(w http.ResponseWriter, mime string, body []byte) {
	w.Header().Set("Content-Type", mime)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(body)
}

type capture struct {
	header   http.Header
	status   int
	body     []byte
	oversize bool
}

func (c *capture) Header() http.Header { return c.header }
func (c *capture) WriteHeader(status int) {
	if c.status == 0 {
		c.status = status
	}
}
func (c *capture) Write(data []byte) (int, error) {
	c.WriteHeader(http.StatusOK)
	if !c.oversize && len(data) <= (512<<10)-len(c.body) {
		c.body = append(c.body, data...)
	} else {
		c.body, c.oversize = nil, true
	}
	return len(data), nil
}

// A Surge managed profile must refresh its managed link, not the raw /sub URL.
func managedContent(body []byte, accessURL string) []byte {
	first, rest, found := strings.Cut(string(body), "\n")
	fields := strings.Fields(strings.TrimPrefix(first, "\ufeff"))
	if !found || len(fields) < 2 || fields[0] != "#!MANAGED-CONFIG" {
		return body
	}
	fields[1] = accessURL
	return []byte(strings.Join(fields, " ") + "\n" + rest)
}
