package conversion

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/keleyaa/subweb/services/gateway/internal/egress"
	"github.com/keleyaa/subweb/services/gateway/internal/policy"
)

const maxInspectionSources = 4

type sourceSummary struct {
	Index     int                  `json:"index"`
	Status    string               `json:"status"`
	Kind      string               `json:"kind,omitempty"`
	Nodes     *int                 `json:"nodes,omitempty"`
	Deferred  bool                 `json:"deferred,omitempty"`
	ExpiresAt int64                `json:"expiresAt,omitempty"`
	Traffic   *subscriptionTraffic `json:"traffic,omitempty"`
}

type inspectionReport struct {
	Inspection   int               `json:"inspection"`
	OutputStatus string            `json:"outputStatus"`
	Output       sourceSummary     `json:"output"`
	Sources      []sourceSummary   `json:"sources"`
	Comparison   profileComparison `json:"comparison"`
	Changes      *overlayChanges   `json:"changes,omitempty"`
}

func subscriptionItems(value string) []string {
	items := make([]string, 0)
	for _, item := range strings.Split(value, "|") {
		if trimmed := strings.TrimSpace(item); trimmed != "" {
			items = append(items, trimmed)
		}
	}
	return items
}

func summarize(index int, p profile) sourceSummary {
	signal := sourceSummary{Index: index, Kind: p.kind, Nodes: p.nodeCount, Deferred: p.deferred, Status: "parsed"}
	if p.kind == "" {
		signal.Status = "unrecognized"
	}
	return signal
}

func (service *Service) inspect(response http.ResponseWriter, request *http.Request) {
	ctx := request.Context()
	query := request.URL.Query()
	items := subscriptionItems(query.Get("url"))
	if len(items) == 0 || len(items) > maxInspectionSources || len(query["url"]) != 1 || len(query["inspect"]) != 1 {
		service.writeProblem(response, request.Header.Get("X-Request-ID"), http.StatusBadRequest, "invalid_request", 0)
		return
	}
	result := inspectionReport{Inspection: 1, OutputStatus: "unavailable", Sources: make([]sourceSummary, 0, len(items))}
	var input, output profile
	for i, item := range items {
		p, metadata, status := service.inspectSource(ctx, item)
		summary := summarize(i+1, p)
		if status != "" {
			summary.Status = status
		}
		if len(items) == 1 {
			input = p
			if p.kind != "" {
				summary.ExpiresAt, summary.Traffic = metadata.expiry, metadata.traffic
			}
		}
		result.Sources = append(result.Sources, summary)
	}
	if query.Get("native") == "1" {
		if len(items) == 1 && validOverlayQuery(query) {
			patched, changes, err := applyMihomoOverlay(input, query.Get("direct"), query.Get("dedupe") == "1")
			if err == nil {
				output, result.Changes = patched, &changes
			}
		}
	} else if service.validateQuery(ctx, query) == nil {
		upstream, body, err := service.fetch(ctx, request)
		if err == nil {
			defer upstream.Body.Close()
			output = parseProfile(body)
			result.OutputStatus = "unrecognized"
		}
	}
	if request.Context().Err() != nil && !errors.Is(request.Context().Err(), context.DeadlineExceeded) {
		return
	}
	result.Output = summarize(0, output)
	result.Comparison = compareProfiles(input, output)
	if output.kind != "" {
		result.OutputStatus = "parsed"
	}
	if query.Get("target") == "shadowrocket" && output.kind == "nodes" && input.kind != "" {
		if input.dns != nil {
			result.Comparison.DNS = "unsupported"
		}
		if input.rules != nil {
			result.Comparison.Rules = "unsupported"
		}
	}
	response.Header().Set("Content-Type", "application/json")
	response.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(response).Encode(result)
}

func (service *Service) inspectSource(ctx context.Context, item string) (profile, subscriptionMetadata, string) {
	if parsed := parseProfile([]byte(item)); parsed.kind == "nodes" && parsed.family == "uri" {
		return parsed, subscriptionMetadata{}, ""
	}
	if !strings.HasPrefix(strings.ToLower(item), "https://") {
		return profile{}, subscriptionMetadata{}, "blocked"
	}
	// One slow source may not starve the remaining sources or the output check.
	sourceCtx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
	defer cancel()
	body, metadata, err := service.readRemoteSource(sourceCtx, item)
	if err != nil {
		var rejection policy.PolicyError
		if errors.As(err, &rejection) && rejection.Status == http.StatusForbidden {
			return profile{}, subscriptionMetadata{}, "blocked"
		}
		return profile{}, subscriptionMetadata{}, "unavailable"
	}
	return parseProfile(body), metadata, ""
}

// readRemoteSource reads exactly one HTTPS response using already authorized
// public dial addresses, never redirects and never interprets remote references.
func (service *Service) readRemoteSource(ctx context.Context, value string) ([]byte, subscriptionMetadata, error) {
	target, err := service.Policy.AuthorizeURL(ctx, value)
	if err != nil {
		return nil, subscriptionMetadata{}, err
	}
	if target.URL == nil || !strings.EqualFold(target.URL.Scheme, "https") {
		return nil, subscriptionMetadata{}, policy.PolicyError{Code: "url_not_allowed", Status: http.StatusForbidden}
	}
	timeBound, ok := ctx.Deadline()
	if !ok {
		return nil, subscriptionMetadata{}, errors.New("remote source requires a deadline")
	}
	dialer, err := egress.NewDialer(3 * time.Second)
	if err != nil {
		return nil, subscriptionMetadata{}, err
	}
	authorization := egress.Authorization{
		Token: "subscription-read", Hostname: target.URL.Hostname(), Port: 443,
		Addresses: target.Addresses, ExpiresAt: timeBound,
	}
	transport := &http.Transport{
		DisableKeepAlives: true, MaxResponseHeaderBytes: 16 << 10,
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return dialer.DialContext(ctx, authorization)
		},
	}
	defer transport.CloseIdleConnections()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, target.URL.String(), nil)
	if err != nil {
		return nil, subscriptionMetadata{}, err
	}
	request.Header.Set("User-Agent", "subscription-check/1")
	response, err := transport.RoundTrip(request)
	if err != nil {
		return nil, subscriptionMetadata{}, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, subscriptionMetadata{}, errors.New("remote subscription is unavailable")
	}
	bits, err := policy.ReadResponseBody(ctx, response.Body, maxProfileBytes)
	if err != nil {
		return nil, subscriptionMetadata{}, err
	}
	return bits, parseSubscriptionMetadata(response.Header.Values("Subscription-Userinfo")), nil
}

type subscriptionTraffic struct {
	Used  int64 `json:"used"`
	Total int64 `json:"total"`
}

type subscriptionMetadata struct {
	expiry  int64
	traffic *subscriptionTraffic
}

func parseSubscriptionMetadata(values []string) subscriptionMetadata {
	if len(values) != 1 || len(values[0]) > 512 {
		return subscriptionMetadata{}
	}
	const maxSafeInteger = 1<<53 - 1
	fields := make(map[string]int64, 4)
	for _, entry := range strings.Split(values[0], ";") {
		key, raw, ok := strings.Cut(entry, "=")
		key = strings.ToLower(strings.TrimSpace(key))
		switch key {
		case "upload", "download", "total", "expire":
		default:
			continue
		}
		if _, duplicate := fields[key]; duplicate || !ok {
			return subscriptionMetadata{}
		}
		number, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
		if err != nil || number < 0 || number > maxSafeInteger {
			return subscriptionMetadata{}
		}
		fields[key] = number
	}
	var metadata subscriptionMetadata
	if seconds := fields["expire"]; seconds >= 946684800 && seconds <= 4102444800 {
		metadata.expiry = seconds
	}
	upload, up := fields["upload"]
	download, down := fields["download"]
	if total := fields["total"]; up && down && total > 0 && upload+download <= maxSafeInteger {
		metadata.traffic = &subscriptionTraffic{Used: upload + download, Total: total}
	}
	return metadata
}

func validOverlayQuery(values url.Values) bool {
	if values.Get("target") != "clash" || values.Get("native") != "1" || len(values["url"]) != 1 ||
		(values.Get("direct") == "" && values.Get("dedupe") != "1") {
		return false
	}
	for name, entries := range values {
		if len(entries) != 1 {
			return false
		}
		switch name {
		case "target", "url", "native", "direct", "inspect":
		case "dedupe":
			if entries[0] != "1" {
				return false
			}
		default:
			return false
		}
	}
	return len(subscriptionItems(values.Get("url"))) == 1 && strings.HasPrefix(strings.ToLower(values.Get("url")), "https://")
}
