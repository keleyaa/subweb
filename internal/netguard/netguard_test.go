package netguard

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/keleyaa/subweb/internal/submeta"
)

type staticResolver map[string][]netip.Addr

type errorResolver struct{ err error }

type lateResolver struct{}

func (lateResolver) LookupNetIP(ctx context.Context, _, _ string) ([]netip.Addr, error) {
	<-ctx.Done()
	return []netip.Addr{netip.MustParseAddr("1.1.1.1")}, nil
}

func (r errorResolver) LookupNetIP(context.Context, string, string) ([]netip.Addr, error) {
	return nil, r.err
}

func (r staticResolver) LookupNetIP(_ context.Context, _, host string) ([]netip.Addr, error) {
	addrs, ok := r[host]
	if !ok {
		return nil, errors.New("nxdomain")
	}
	return addrs, nil
}

func TestFetcherRejectsOversizedResponseHeaders(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Large", strings.Repeat("x", maxResponseHeaderBytes))
		_, _ = w.Write([]byte("ok"))
	}))
	defer srv.Close()

	f := NewFetcher(Options{AllowLoopbackHTTP: true})
	_, err := f.Fetch(context.Background(), srv.URL, "")
	var fetchErr Error
	if !errors.As(err, &fetchErr) || fetchErr.Code != "upstream_error" {
		t.Fatalf("expected oversized header to be rejected, got %v", err)
	}
}

func TestFetcherRevalidatesRedirectsAndEnforcesHopLimit(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/private":
			http.Redirect(w, r, "https://127.0.0.1/secret", http.StatusFound)
		case "/loop":
			http.Redirect(w, r, "/loop", http.StatusFound)
		default:
			http.Redirect(w, r, "/ok", http.StatusFound)
		}
	}))
	defer srv.Close()

	f := NewFetcher(Options{AllowLoopbackHTTP: true, MaxRedirects: 1})
	for path, want := range map[string]string{"/private": "url_not_allowed", "/loop": "upstream_redirect_blocked"} {
		_, err := f.Fetch(context.Background(), srv.URL+path, "")
		var fetchErr Error
		if !errors.As(err, &fetchErr) || fetchErr.Code != want {
			t.Errorf("%s: got %v, want %s", path, err, want)
		}
	}
}

func TestIsPublicUnicastBlocksSpecialPurposeRanges(t *testing.T) {
	blocked := []string{
		"0.0.0.0", "127.0.0.1", "10.0.0.1", "100.64.1.1", "169.254.169.254",
		"172.16.0.1", "192.168.1.1", "192.0.2.1", "198.18.0.1", "224.0.0.1",
		"240.0.0.1", "255.255.255.255", "::1", "::", "fe80::1", "fc00::1",
		"2001:db8::1", "2002:c0a8:101::1", "::ffff:93.184.216.34",
	}
	for _, raw := range blocked {
		addr := netip.MustParseAddr(raw)
		if IsPublicUnicast(addr) {
			t.Fatalf("expected %s to be blocked", raw)
		}
	}

	allowed := []string{"93.184.216.34", "1.1.1.1", "2606:2800:220:1:248:1893:25c8:1946"}
	for _, raw := range allowed {
		addr := netip.MustParseAddr(raw)
		if !IsPublicUnicast(addr) {
			t.Fatalf("expected %s to be allowed", raw)
		}
	}
}

func TestValidateURLBlocksBadPortsAndPrivateAddresses(t *testing.T) {
	f := NewFetcher(Options{
		Resolver: staticResolver{
			"public.example": {netip.MustParseAddr("93.184.216.34")},
		},
	})

	if _, addrs, port, err := f.ValidateURL(context.Background(), "https://public.example/sub?token=abc"); err != nil || len(addrs) != 1 || port != 443 {
		t.Fatalf("expected public.example to pass, got err=%v addrs=%v port=%d", err, addrs, port)
	}

	for _, bad := range []string{
		"http://public.example/sub",
		"https://public.example:8443/sub",
		"https://user:pass@public.example/sub",
		"https://169.254.169.254/latest/meta-data",
		"https://public.example/sub\nheader:inject",
	} {
		if _, _, _, err := f.ValidateURL(context.Background(), bad); err == nil {
			t.Fatalf("expected %q to be rejected", bad)
		}
	}
}

func TestValidateURLDeduplicatesResolvedAddressesInOrder(t *testing.T) {
	first := netip.MustParseAddr("93.184.216.34")
	second := netip.MustParseAddr("1.1.1.1")
	f := NewFetcher(Options{Resolver: staticResolver{
		"duplicate.example": {first, first, netip.MustParseAddr("::ffff:93.184.216.34"), second, first},
	}})
	_, addresses, _, err := f.ValidateURL(t.Context(), "https://duplicate.example/sub")
	if err != nil {
		t.Fatal(err)
	}
	if len(addresses) != 2 || addresses[0] != first || addresses[1] != second {
		t.Fatalf("expected two unique addresses in resolver order, got %v", addresses)
	}
}

func TestValidateURLClassifiesResolverTimeout(t *testing.T) {
	f := NewFetcher(Options{Resolver: errorResolver{err: &net.DNSError{Err: "timeout", IsTimeout: true}}})
	_, _, _, err := f.ValidateURL(t.Context(), "https://source.example/sub")
	var classified Error
	if !errors.As(err, &classified) || classified.Code != "dns_timeout" || classified.Status != http.StatusGatewayTimeout {
		t.Fatalf("resolver timeout was misclassified: %v", err)
	}
}

func TestValidateURLRejectsLateDNSResult(t *testing.T) {
	f := NewFetcher(Options{Resolver: lateResolver{}, DNSTimeout: 10 * time.Millisecond})
	_, _, _, err := f.ValidateURL(t.Context(), "https://source.example/sub")
	var classified Error
	if !errors.As(err, &classified) || classified.Code != "dns_timeout" || classified.Status != http.StatusGatewayTimeout {
		t.Fatalf("late DNS result did not return dns_timeout: %v", err)
	}
}

func TestFetcherSanitizesMetadataAndEnforcesSizeLimit(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("User-Agent") != UAMihomo {
			t.Errorf("unexpected UA: %s", r.Header.Get("User-Agent"))
		}
		w.Header().Set("Subscription-Userinfo", "upload=1024; download=2048; total=10737418240; expire=1893456000")
		w.Header().Set("Profile-Update-Interval", "24")
		w.Header().Set("Content-Disposition", "attachment; filename=airport.yaml")
		_, _ = w.Write([]byte("proxies: []\n"))
	}))
	defer srv.Close()

	f := NewFetcher(Options{AllowLoopbackHTTP: true, MaxResponse: 1024})
	res, err := f.Fetch(context.Background(), srv.URL+"/sub", "")
	if err != nil {
		t.Fatalf("Fetch() failed: %v", err)
	}
	if res.SubscriptionUserinfo == "" || res.ProfileUpdateInterval != "24" || res.ContentDisposition == "" {
		t.Fatalf("expected sanitized headers, got %+v", res)
	}

	smallFetcher := NewFetcher(Options{AllowLoopbackHTTP: true, MaxResponse: 4})
	if _, err := smallFetcher.Fetch(context.Background(), srv.URL+"/sub", ""); err == nil {
		t.Fatal("expected oversized response to fail")
	}
}

func TestFetcherRejectsUnexpectedPartialResponse(t *testing.T) {
	for _, status := range []int{http.StatusPartialContent, http.StatusOK} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Range") != "" {
					t.Error("fetcher unexpectedly requested a range")
				}
				w.Header().Set("Content-Range", "bytes 0-11/100")
				w.WriteHeader(status)
				_, _ = w.Write([]byte("proxies: []\n"))
			}))
			defer srv.Close()

			f := NewFetcher(Options{AllowLoopbackHTTP: true})
			result, err := f.Fetch(t.Context(), srv.URL, "")
			var fetchErr Error
			if !errors.As(err, &fetchErr) || fetchErr.Code != "upstream_http_error" || fetchErr.Status != http.StatusBadGateway {
				t.Fatalf("partial response returned %q, %v", result.Body, err)
			}
		})
	}
}

func TestFetcherPreservesCancellationWhileReadingBody(t *testing.T) {
	bodyStarted := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("first part\n"))
		w.(http.Flusher).Flush()
		close(bodyStarted)
		<-r.Context().Done()
	}))
	defer srv.Close()

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	fetched := make(chan error, 1)
	f := NewFetcher(Options{AllowLoopbackHTTP: true})
	go func() {
		_, err := f.Fetch(ctx, srv.URL, "")
		fetched <- err
	}()

	select {
	case <-bodyStarted:
		cancel()
	case <-ctx.Done():
		t.Fatal("server did not start sending the response")
	}
	if err := <-fetched; !errors.Is(err, context.Canceled) {
		t.Fatalf("expected client cancellation, got %v", err)
	}
}

func TestSanitizeDispositionRequiresValidDisposition(t *testing.T) {
	for _, value := range []string{"attachmentevil", "inline-bogus; filename=a", "attachment; filename", "attachment; filename=\"unterminated"} {
		if got := sanitizeDisposition(value); got != "" {
			t.Errorf("accepted invalid Content-Disposition %q as %q", value, got)
		}
	}
	for _, value := range []string{"attachment; filename=airport.yaml", `inline; filename="airport config.yaml"`, "attachment; filename*=UTF-8''config.yaml"} {
		if got := sanitizeDisposition(value); got != value {
			t.Errorf("rejected valid Content-Disposition %q", value)
		}
	}
}

func TestMetadataRejectsHeaderControls(t *testing.T) {
	for r := rune(0); r <= 127; r++ {
		if r == '\t' || (r >= 32 && r != 127) {
			continue
		}
		c := string(r)
		if sanitizeTitle("a"+c+"b") != "" || sanitizeDisposition("inline"+c) != "" || submeta.Userinfo("upload=1;"+c+"download=2") != "" || submeta.Userinfo("download=2"+c) != "" {
			t.Errorf("accepted control U+%04X", r)
		}
	}
	if sanitizeTitle(" a\tb ") != "a\tb" || sanitizeDisposition("inline;\tfilename=a") != "inline;\tfilename=a" || submeta.Userinfo("upload=1;\tdownload=2") != "upload=1;\tdownload=2" {
		t.Fatal("valid horizontal whitespace lost")
	}
}

func TestRedirectIgnoresFragmentButPreservesQuery(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/start":
			w.Header().Set("Location", "/finish?name=a%23b#part%2Ftwo")
			w.WriteHeader(http.StatusFound)
		case "/finish":
			_, _ = w.Write([]byte(r.RequestURI))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	f := NewFetcher(Options{AllowLoopbackHTTP: true, MaxRedirects: 1})
	out, err := f.Fetch(t.Context(), srv.URL+"/start", "")
	if err != nil || string(out.Body) != "/finish?name=a%23b" {
		t.Fatalf("follow redirect: %q %v", out.Body, err)
	}
	if _, _, _, err := f.ValidateURL(t.Context(), srv.URL+"/finish#fragment"); err == nil {
		t.Fatal("initial URL should still reject fragments")
	}
}
