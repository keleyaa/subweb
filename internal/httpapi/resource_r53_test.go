package httpapi

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/keleyaa/subweb/internal/ratelimit"
)

func TestR53PreflightPreservesDeleteReadSlots(t *testing.T) {
	s := newTestServer(t)
	s.managedDeleteReadGate = ratelimit.NewInFlightGate(4, 2)
	for range 2 {
		release, _ := s.managedDeleteReadGate.TryAcquireWithReason("fixture-shared")
		if release == nil {
			t.Fatal("could not fill shared capacity")
		}
		defer release()
	}
	req := httptest.NewRequest(http.MethodOptions, "/sub", nil)
	req.Host = "api.example.com"
	req.RemoteAddr = "192.0.2.2:1234"
	w := httptest.NewRecorder()
	s.ServeHTTP(w, req)
	if w.Code != http.StatusNoContent {
		t.Fatalf("status=%d", w.Code)
	}
	release, reason := s.managedDeleteReadGate.TryAcquireWithReason(s.clientKey(req))
	if release == nil {
		t.Fatalf("preflight changed the admission of a new client: %v", reason)
	}
	release()
}
