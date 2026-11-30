package myurls

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"net/http"
	"regexp"
)

var ErrUnavailable = errors.New("myurls unavailable")

// Client is the narrow Gateway boundary for the short-link backend.
type Client interface {
	Create(ctx context.Context, body []byte, headers http.Header) (*http.Response, error)
	Resolve(ctx context.Context, code string, headers http.Header) (*http.Response, error)
	Health(ctx context.Context) error
}

func copyForwardedHeaders(destination, source http.Header) {
	if source == nil {
		return
	}
	for _, name := range []string{"X-Forwarded-For", "X-Forwarded-Host", "X-Forwarded-Proto", "X-Real-IP"} {
		if value := source.Get(name); value != "" {
			destination.Set(name, value)
		}
	}
}

var requestIDPattern = regexp.MustCompile(`^[A-Za-z0-9._-]{1,128}$`)

func validRequestID(value string) bool {
	return requestIDPattern.MatchString(value)
}

func newRequestID() string {
	var value [16]byte
	if _, err := rand.Read(value[:]); err != nil {
		return "myurls-request"
	}
	return hex.EncodeToString(value[:])
}
