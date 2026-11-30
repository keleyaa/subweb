package linkstore

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"
)

func newLinkvirelStoreForServer(t *testing.T, handler http.HandlerFunc) (*LinkvirelStore, *httptest.Server) {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	base, err := url.Parse(server.URL)
	if err != nil {
		t.Fatalf("url.Parse() error = %v", err)
	}
	store, err := NewLinkvirelStore(LinkvirelOptions{BaseURL: base, Token: "secret", ShortHost: "short.example"})
	if err != nil {
		t.Fatalf("NewLinkvirelStore() error = %v", err)
	}
	return store, server
}

func TestLinkvirelStoreCreatesLink(t *testing.T) {
	var authorization string
	store, _ := newLinkvirelStoreForServer(t, func(writer http.ResponseWriter, request *http.Request) {
		authorization = request.Header.Get("Authorization")
		if request.Method != http.MethodPost || request.URL.Path != "/api/short" {
			t.Errorf("unexpected request %s %s", request.Method, request.URL.Path)
		}
		var payload map[string]string
		if err := json.NewDecoder(request.Body).Decode(&payload); err != nil {
			t.Errorf("decode request: %v", err)
		}
		if payload["longUrl"] != "https://example.com/a?b=c" || payload["shortKey"] != "" {
			t.Errorf("payload = %v", payload)
		}
		writer.WriteHeader(http.StatusCreated)
		_, _ = writer.Write([]byte(`{"Code":1,"ShortUrl":"https://short.example/abcd1234"}`))
	})

	link, err := store.Create(context.Background(), "https://example.com/a?b=c", "", time.Time{})
	if err != nil {
		t.Fatalf("Create() error = %v", err)
	}
	if link.Code != "abcd1234" {
		t.Fatalf("Create() code = %q", link.Code)
	}
	if authorization != "Bearer secret" {
		t.Fatalf("Authorization = %q", authorization)
	}
}

func TestLinkvirelStoreSendsAlias(t *testing.T) {
	store, _ := newLinkvirelStoreForServer(t, func(writer http.ResponseWriter, request *http.Request) {
		var payload map[string]string
		_ = json.NewDecoder(request.Body).Decode(&payload)
		if payload["shortKey"] != "alias1234" {
			t.Errorf("shortKey = %q", payload["shortKey"])
		}
		writer.WriteHeader(http.StatusCreated)
		_, _ = writer.Write([]byte(`{"Code":1,"ShortUrl":"https://short.example/alias1234"}`))
	})

	if _, err := store.Create(context.Background(), "https://example.com", "alias1234", time.Time{}); err != nil {
		t.Fatalf("Create() error = %v", err)
	}
}

func TestLinkvirelStoreMapsCreateFailures(t *testing.T) {
	cases := []struct {
		name    string
		status  int
		body    string
		alias   string
		wantErr error
	}{
		{"conflict", http.StatusConflict, "", "alias1234", ErrAliasUnavailable},
		{"bad alias", http.StatusBadRequest, "", "alias1234", ErrAliasUnavailable},
		{"bad target", http.StatusBadRequest, "", "", ErrInvalidTarget},
		{"foreign host", http.StatusCreated, `{"Code":1,"ShortUrl":"https://evil.example/abcd1234"}`, "", nil},
		{"bad code", http.StatusCreated, `{"Code":1,"ShortUrl":"https://short.example/x"}`, "", nil},
		{"wrong code flag", http.StatusCreated, `{"Code":0,"ShortUrl":"https://short.example/abcd1234"}`, "", nil},
		{"server error", http.StatusServiceUnavailable, "", "", nil},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			store, _ := newLinkvirelStoreForServer(t, func(writer http.ResponseWriter, _ *http.Request) {
				writer.WriteHeader(testCase.status)
				_, _ = writer.Write([]byte(testCase.body))
			})
			_, err := store.Create(context.Background(), "https://example.com", testCase.alias, time.Time{})
			if testCase.wantErr != nil {
				if !errors.Is(err, testCase.wantErr) {
					t.Fatalf("Create() error = %v, want %v", err, testCase.wantErr)
				}
				return
			}
			if err == nil {
				t.Fatal("Create() should fail")
			}
		})
	}
}

func TestLinkvirelStoreDoesNotRetryCreate(t *testing.T) {
	attempts := 0
	store, _ := newLinkvirelStoreForServer(t, func(writer http.ResponseWriter, _ *http.Request) {
		attempts++
		writer.WriteHeader(http.StatusServiceUnavailable)
	})

	_, _ = store.Create(context.Background(), "https://example.com", "", time.Time{})
	if attempts != 1 {
		t.Fatalf("attempts = %d, want 1", attempts)
	}
}

func TestLinkvirelStoreResolvesRedirect(t *testing.T) {
	store, _ := newLinkvirelStoreForServer(t, func(writer http.ResponseWriter, request *http.Request) {
		if request.Method != http.MethodGet || request.URL.Path != "/abcd1234" || request.URL.RawQuery != "" {
			t.Errorf("unexpected request %s %s", request.Method, request.URL.Path)
		}
		writer.Header().Set("Location", "https://example.com/target?a=b")
		writer.WriteHeader(http.StatusFound)
	})

	link, err := store.Resolve(context.Background(), "abcd1234")
	if err != nil {
		t.Fatalf("Resolve() error = %v", err)
	}
	if link.URL != "https://example.com/target?a=b" {
		t.Fatalf("Resolve() url = %q", link.URL)
	}
}

func TestLinkvirelStoreMapsResolveFailures(t *testing.T) {
	cases := []struct {
		name    string
		status  int
		header  map[string]string
		wantErr error
	}{
		{"missing", http.StatusNotFound, nil, ErrNotFound},
		{"storage", http.StatusServiceUnavailable, nil, nil},
		{"no location", http.StatusFound, nil, nil},
		{"bad scheme", http.StatusFound, map[string]string{"Location": "file:///etc/passwd"}, nil},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			store, _ := newLinkvirelStoreForServer(t, func(writer http.ResponseWriter, _ *http.Request) {
				for name, value := range testCase.header {
					writer.Header().Set(name, value)
				}
				writer.WriteHeader(testCase.status)
			})
			_, err := store.Resolve(context.Background(), "abcd1234")
			if testCase.wantErr != nil {
				if !errors.Is(err, testCase.wantErr) {
					t.Fatalf("Resolve() error = %v, want %v", err, testCase.wantErr)
				}
				return
			}
			if err == nil {
				t.Fatal("Resolve() should fail")
			}
		})
	}
}

func TestLinkvirelStoreHealth(t *testing.T) {
	status := http.StatusOK
	store, _ := newLinkvirelStoreForServer(t, func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Path != "/api/readyz" {
			t.Errorf("path = %q", request.URL.Path)
		}
		writer.WriteHeader(status)
	})
	if err := store.Health(context.Background()); err != nil {
		t.Fatalf("Health() error = %v", err)
	}
	status = http.StatusServiceUnavailable
	if err := store.Health(context.Background()); err == nil {
		t.Fatal("Health() should fail when Linkvirel is not ready")
	}
	if removed, err := store.Cleanup(context.Background(), time.Now()); err != nil || removed != 0 {
		t.Fatalf("Cleanup() = %d, %v", removed, err)
	}
	if err := store.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}
}

func TestNewLinkvirelStoreRejectsIncompleteOptions(t *testing.T) {
	base, _ := url.Parse("http://linkvirel:28765")
	for name, options := range map[string]LinkvirelOptions{
		"missing base":  {Token: "t", ShortHost: "short.example"},
		"missing token": {BaseURL: base, ShortHost: "short.example"},
		"missing host":  {BaseURL: base, Token: "t"},
		"blank token":   {BaseURL: base, Token: " ", ShortHost: "short.example"},
	} {
		if _, err := NewLinkvirelStore(options); err == nil {
			t.Fatalf("%s: NewLinkvirelStore() should fail", name)
		}
	}
}
