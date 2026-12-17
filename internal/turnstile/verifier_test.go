package turnstile

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestVerifierSuccessAndFailClosedCases(t *testing.T) {
	mode := "ok"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch mode {
		case "ok":
			_, _ = w.Write([]byte(`{"success":true,"hostname":"APP.EXAMPLE.COM"}`))
		case "wrong_host":
			_, _ = w.Write([]byte(`{"success":true,"hostname":"evil.example.com"}`))
		case "redirect":
			http.Redirect(w, r, "https://evil.example.com", http.StatusFound)
		default:
			w.WriteHeader(http.StatusInternalServerError)
		}
	}))
	defer srv.Close()

	v := New("secret", "app.example.com", 2*time.Second)
	v.Endpoint = srv.URL

	if err := v.Verify(context.Background(), "tok123", "203.0.113.1"); err != nil {
		t.Fatalf("expected case-insensitive hostname match to pass: %v", err)
	}
	if err := v.Verify(context.Background(), "", "203.0.113.1"); err == nil {
		t.Fatal("empty token must fail")
	}
	mode = "wrong_host"
	if err := v.Verify(context.Background(), "tok123", ""); err == nil {
		t.Fatal("mismatched hostname must fail")
	}
	mode = "redirect"
	if err := v.Verify(context.Background(), "tok123", ""); err == nil {
		t.Fatal("redirect must fail closed")
	}
	mode = "500"
	if err := v.Verify(context.Background(), "tok123", ""); err == nil {
		t.Fatal("HTTP 500 must fail closed")
	}
}

func TestVerifierRejectsIncompleteOrOversizedJSONResponse(t *testing.T) {
	response := `{"success":true,"hostname":"app.example.com"}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(response))
	}))
	defer srv.Close()
	v := New("secret", "app.example.com", 2*time.Second)
	v.Endpoint = srv.URL
	for _, suffix := range []string{`{}`, `{`, strings.Repeat(" ", maxVerifyResponseSize)} {
		response = `{"success":true,"hostname":"app.example.com"}` + suffix
		if err := v.Verify(context.Background(), "token", ""); err == nil {
			t.Fatalf("accepted invalid verification response with suffix length %d", len(suffix))
		}
	}
	for _, malformed := range []string{
		`{"success":false,"success":true,"hostname":"app.example.com"}`,
		"{\"success\":true,\"hostname\":\"app.example.com\",\"error-codes\":[\"\xff\"]}",
		`{"success":true,"hostname":"app.example.com","error-codes":["\ud800"]}`,
	} {
		response = malformed
		if err := v.Verify(context.Background(), "token", ""); err == nil {
			t.Fatal("accepted an ambiguous or invalid Unicode response")
		}
	}
}

func TestVerifierBoundsResponseHeaders(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("X-Test-Metadata", strings.Repeat("x", maxVerifyResponseHeaderBytes))
		_, _ = w.Write([]byte(`{"success":true,"hostname":"app.example.com"}`))
	}))
	defer srv.Close()
	v := New("secret", "app.example.com", time.Second)
	v.Endpoint = srv.URL
	if err := v.Verify(t.Context(), "token", ""); !errors.Is(err, ErrInvalid) {
		t.Fatalf("verification accepted oversized response headers: %v", err)
	}
}

func TestVerifierRejectsPartialVerificationResponse(t *testing.T) {
	for _, status := range []int{http.StatusOK, http.StatusPartialContent} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Range", "bytes 0-44/100")
				w.WriteHeader(status)
				_, _ = w.Write([]byte(`{"success":true,"hostname":"app.example.com"}`))
			}))
			defer srv.Close()
			v := New("secret", "app.example.com", time.Second)
			v.Endpoint = srv.URL
			if err := v.Verify(t.Context(), "token", ""); err == nil {
				t.Fatal("partial verification response was accepted")
			}
		})
	}
}

func TestVerifierPreservesCanceledAndTimedOutRequests(t *testing.T) {
	started := make(chan struct{}, 1)
	transport := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		started <- struct{}{}
		<-r.Context().Done()
		return nil, r.Context().Err()
	})
	v := New("secret", "app.example.com", 50*time.Millisecond)
	v.Client.Transport = transport
	if err := v.Verify(t.Context(), "token", ""); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("client timeout was not preserved: %v", err)
	}
	<-started
	v.Client.Timeout = time.Second
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- v.Verify(ctx, "token", "") }()
	<-started
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("client cancellation was not preserved: %v", err)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestNilClientReleasesIdleConnection(t *testing.T) {
	closed := make(chan struct{}, 1)
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"success":true,"hostname":"app.example.com"}`))
	}))
	srv.Config.ConnState = func(_ net.Conn, state http.ConnState) {
		if state == http.StateClosed {
			select {
			case closed <- struct{}{}:
			default:
			}
		}
	}
	srv.Start()
	defer srv.Close()
	v := Verifier{Secret: "fixture", Hostname: "app.example.com", Endpoint: srv.URL}
	if err := v.Verify(t.Context(), "token", ""); err != nil {
		t.Fatal(err)
	}
	select {
	case <-closed:
	case <-time.After(2 * time.Second):
		t.Fatal("temporary client retained an idle connection")
	}
}
