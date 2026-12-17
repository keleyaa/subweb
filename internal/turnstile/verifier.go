// Package turnstile verifies Cloudflare Turnstile challenge tokens with fail-closed hostname checking.
package turnstile

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	defaultEndpoint              = "https://challenges.cloudflare.com/turnstile/v0/siteverify"
	maxVerifyResponseSize        = 64 << 10
	maxVerifyResponseHeaderBytes = 64 << 10
)

var ErrInvalid = errors.New("turnstile verification failed")

type Verifier struct {
	Secret   string
	Hostname string
	Endpoint string
	Client   *http.Client
}

func New(secret, hostname string, timeout time.Duration) *Verifier {
	if timeout <= 0 {
		timeout = 3 * time.Second
	}
	return &Verifier{
		Secret:   secret,
		Hostname: hostname,
		Client: &http.Client{
			Timeout: timeout,
			Transport: &http.Transport{
				Proxy:                  nil,
				MaxResponseHeaderBytes: maxVerifyResponseHeaderBytes,
			},
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	}
}

func (v *Verifier) Verify(ctx context.Context, token, remoteIP string) error {
	if v == nil || v.Secret == "" || strings.TrimSpace(token) == "" {
		return ErrInvalid
	}
	form := url.Values{}
	form.Set("secret", v.Secret)
	form.Set("response", token)
	if remoteIP != "" {
		form.Set("remoteip", remoteIP)
	}
	endpoint := v.Endpoint
	if endpoint == "" {
		endpoint = defaultEndpoint
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return ErrInvalid
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	client := v.Client
	if client == nil {
		client = New(v.Secret, v.Hostname, 3*time.Second).Client
		defer client.CloseIdleConnections()
	}
	resp, err := client.Do(req)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		if errors.Is(err, context.DeadlineExceeded) {
			return context.DeadlineExceeded
		}
		return ErrInvalid
	}
	defer func() {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxVerifyResponseSize))
		_ = resp.Body.Close()
	}()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return fmt.Errorf("%w: HTTP %d", ErrInvalid, resp.StatusCode)
	}
	// Verification must be based on the complete response, even when a partial
	// JSON representation happens to contain the success and hostname fields.
	if resp.StatusCode == http.StatusPartialContent || resp.Header.Get("Content-Range") != "" {
		return ErrInvalid
	}
	var payload struct {
		Success  bool     `json:"success"`
		Hostname string   `json:"hostname"`
		Errors   []string `json:"error-codes"`
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxVerifyResponseSize+1))
	if ctxErr := ctx.Err(); ctxErr != nil {
		return ctxErr
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return context.DeadlineExceeded
	}
	if err != nil || len(body) > maxVerifyResponseSize || json.Unmarshal(body, &payload) != nil {
		return ErrInvalid
	}
	if !payload.Success {
		return ErrInvalid
	}
	if v.Hostname != "" && !strings.EqualFold(strings.TrimSpace(payload.Hostname), v.Hostname) {
		return ErrInvalid
	}
	return nil
}
