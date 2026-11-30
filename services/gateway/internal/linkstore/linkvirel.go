package linkstore

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/keleyaa/subweb/services/gateway/internal/shortcode"
)

const (
	linkvirelRequestTimeout = 5 * time.Second
	linkvirelMaxResponse    = 64 << 10
)

// LinkvirelOptions configures the Linkvirel-backed Store.
type LinkvirelOptions struct {
	BaseURL   *url.URL
	Token     string
	ShortHost string
	Client    *http.Client
}

// LinkvirelStore stores short links in Linkvirel over its private HTTP API.
type LinkvirelStore struct {
	baseURL   *url.URL
	token     string
	shortHost string
	client    *http.Client
}

// NewLinkvirelStore validates options and returns a Linkvirel-backed store.
func NewLinkvirelStore(options LinkvirelOptions) (*LinkvirelStore, error) {
	if options.BaseURL == nil || options.BaseURL.Scheme == "" || options.BaseURL.Host == "" {
		return nil, errors.New("linkstore: Linkvirel base URL is required")
	}
	if strings.TrimSpace(options.Token) == "" {
		return nil, errors.New("linkstore: Linkvirel API token is required")
	}
	if strings.TrimSpace(options.ShortHost) == "" {
		return nil, errors.New("linkstore: short-link host is required")
	}

	client := options.Client
	if client == nil {
		client = &http.Client{
			Timeout: linkvirelRequestTimeout,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		}
	}
	return &LinkvirelStore{
		baseURL:   options.BaseURL,
		token:     options.Token,
		shortHost: options.ShortHost,
		client:    client,
	}, nil
}

type linkvirelCreateRequest struct {
	LongURL  string `json:"longUrl"`
	ShortKey string `json:"shortKey,omitempty"`
}

type linkvirelCreateResponse struct {
	Code     int    `json:"Code"`
	ShortURL string `json:"ShortUrl"`
}

// Create stores url, using alias as the short key when one is provided.
func (store *LinkvirelStore) Create(ctx context.Context, url, alias string, expiresAt time.Time) (Link, error) {
	if err := ctx.Err(); err != nil {
		return Link{}, err
	}
	if err := validateTarget(url); err != nil {
		return Link{}, err
	}
	if alias != "" && !validCode(alias) {
		return Link{}, ErrAliasUnavailable
	}

	payload, err := json.Marshal(linkvirelCreateRequest{LongURL: url, ShortKey: alias})
	if err != nil {
		return Link{}, err
	}
	endpoint := store.baseURL.JoinPath("api", "short")
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint.String(), bytes.NewReader(payload))
	if err != nil {
		return Link{}, err
	}
	request.Header.Set("Authorization", "Bearer "+store.token)
	request.Header.Set("Content-Type", "application/json")

	response, err := store.client.Do(request)
	if err != nil {
		return Link{}, err
	}
	defer drainAndClose(response.Body)

	switch response.StatusCode {
	case http.StatusCreated:
	case http.StatusConflict:
		return Link{}, ErrAliasUnavailable
	case http.StatusBadRequest:
		if alias != "" {
			return Link{}, ErrAliasUnavailable
		}
		return Link{}, ErrInvalidTarget
	default:
		return Link{}, errors.New("linkstore: Linkvirel create failed")
	}

	body, err := readLimited(response.Body)
	if err != nil {
		return Link{}, err
	}
	var created linkvirelCreateResponse
	if err := json.Unmarshal(body, &created); err != nil || created.Code != 1 {
		return Link{}, errors.New("linkstore: Linkvirel create response is invalid")
	}

	code, err := store.codeFromShortURL(created.ShortURL)
	if err != nil {
		return Link{}, err
	}
	return Link{Code: code, URL: url, CreatedAt: time.Now(), ExpiresAt: expiresAt}, nil
}

// Resolve returns the stored target for code.
func (store *LinkvirelStore) Resolve(ctx context.Context, code string) (Link, error) {
	if err := ctx.Err(); err != nil {
		return Link{}, err
	}
	if !validCode(code) {
		return Link{}, ErrNotFound
	}

	endpoint := store.baseURL.JoinPath(code)
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint.String(), nil)
	if err != nil {
		return Link{}, err
	}
	response, err := store.client.Do(request)
	if err != nil {
		return Link{}, err
	}
	defer drainAndClose(response.Body)

	switch response.StatusCode {
	case http.StatusNotFound:
		return Link{}, ErrNotFound
	case http.StatusMovedPermanently, http.StatusFound, http.StatusTemporaryRedirect, http.StatusPermanentRedirect:
	default:
		return Link{}, errors.New("linkstore: Linkvirel resolve failed")
	}

	location := response.Header.Get("Location")
	target, err := url.Parse(location)
	if err != nil || (target.Scheme != "http" && target.Scheme != "https") || target.Host == "" {
		return Link{}, errors.New("linkstore: Linkvirel redirect target is invalid")
	}
	return Link{Code: code, URL: target.String()}, nil
}

// Health reports whether Linkvirel considers its storage ready.
func (store *LinkvirelStore) Health(ctx context.Context) error {
	if store == nil || store.client == nil {
		return errors.New("linkstore: Linkvirel store is not configured")
	}
	endpoint := store.baseURL.JoinPath("api", "readyz")
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint.String(), nil)
	if err != nil {
		return err
	}
	response, err := store.client.Do(request)
	if err != nil {
		return err
	}
	drainAndClose(response.Body)
	if response.StatusCode != http.StatusOK {
		return errors.New("linkstore: Linkvirel is not ready")
	}
	return nil
}

// Cleanup is a no-op: Redis expires short keys through their TTL.
func (store *LinkvirelStore) Cleanup(context.Context, time.Time) (int, error) {
	return 0, nil
}

// Close releases idle connections held by the HTTP client.
func (store *LinkvirelStore) Close() error {
	if store != nil && store.client != nil {
		store.client.CloseIdleConnections()
	}
	return nil
}

// codeFromShortURL validates the host and trailing short code of a created link.
func (store *LinkvirelStore) codeFromShortURL(value string) (string, error) {
	parsed, err := url.Parse(value)
	if err != nil || parsed.Scheme != "https" || !strings.EqualFold(parsed.Host, store.shortHost) {
		return "", errors.New("linkstore: Linkvirel returned a foreign short URL")
	}
	code := strings.Trim(parsed.Path, "/")
	if strings.Contains(code, "/") || !validCode(code) {
		return "", errors.New("linkstore: Linkvirel returned an invalid short code")
	}
	if !shortcode.ValidCode(code) {
		return "", errors.New("linkstore: Linkvirel code violates the short-code contract")
	}
	return code, nil
}

func readLimited(body io.Reader) ([]byte, error) {
	limited := io.LimitReader(body, linkvirelMaxResponse+1)
	data, err := io.ReadAll(limited)
	if err != nil {
		return nil, err
	}
	if len(data) > linkvirelMaxResponse {
		return nil, errors.New("linkstore: Linkvirel response is too large")
	}
	return data, nil
}

func drainAndClose(body io.ReadCloser) {
	_, _ = io.Copy(io.Discard, io.LimitReader(body, linkvirelMaxResponse))
	_ = body.Close()
}
