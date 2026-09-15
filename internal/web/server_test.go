package web

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/pridkett/paperless-dashboard/internal/checks"
	"github.com/pridkett/paperless-dashboard/internal/config"
)

// TestRenderIndex exercises the template end to end. template.Must would
// already panic on a syntax error, but only a real render catches a field or
// method the page refers to and the Result type does not have.
func TestRenderIndex(t *testing.T) {
	cfg := &config.Config{
		URL:    config.Setting{Value: "https://paperless.example.com"},
		Listen: config.Setting{Value: "127.0.0.1:0"},
	}
	s := New(nil, cfg)
	s.results = []checks.Result{{
		Check:      config.Check{Name: "Paycheck", Frequency: "biweekly"},
		Anchor:     time.Date(2026, time.January, 9, 0, 0, 0, 0, time.Local),
		AnchorFrom: checks.AnchorConfigured,
		Periods: []checks.Period{
			{Label: "Jun 8–21", Status: checks.StatusOK, Count: 1, DocID: 4, Doc: "stub"},
			{Label: "Jun 22–Jul 5", Status: checks.StatusMissing},
		},
		Missing: 1,
	}}

	rec := httptest.NewRecorder()
	s.handleIndex(rec, httptest.NewRequest(http.MethodGet, "/", nil))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{"Paycheck", "Jun 8–21", "Cycle anchored to Jan 9, 2026"} {
		if !strings.Contains(body, want) {
			t.Errorf("page does not mention %q", want)
		}
	}
}
