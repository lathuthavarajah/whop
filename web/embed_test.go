package web

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestEmbeddedDashboardAssets(t *testing.T) {
	h := Handler()
	for _, path := range []string{"/", "/styles.css", "/app.js"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, req)
		if rr.Code != http.StatusOK {
			t.Fatalf("GET %s status = %d, want 200", path, rr.Code)
		}
		if len(strings.TrimSpace(rr.Body.String())) == 0 {
			t.Fatalf("GET %s returned empty body", path)
		}
	}
}
