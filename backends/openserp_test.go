package backends

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// capturedMegaEnvelope mirrors a real OpenSERP /mega/search response shape
// (captured live during the 2026-10-22 evaluation).
const capturedMegaEnvelope = `{
  "query": {"text": "postgres 18 release notes", "engines_requested": ["google"]},
  "meta": {"took_ms": 3635, "engines_responded": ["google"], "engines_failed": []},
  "results": [
    {
      "id": "s_1", "rank": 1, "type": "organic",
      "title": "PostgreSQL 18.0 Release Notes",
      "url": "https://www.postgresql.org/docs/release/18.0/",
      "display_url": "postgresql.org › docs › release › 18.0",
      "snippet": "Release date: 2025-09-25. Migration to Version 18...",
      "domain": "postgresql.org",
      "engine": "google"
    },
    {
      "id": "s_2", "rank": 2, "type": "organic",
      "title": "PostgreSQL: Release Notes",
      "url": "https://www.postgresql.org/docs/release/",
      "snippet": "Appendix E. Release notes...",
      "domain": "postgresql.org",
      "engine": "google"
    }
  ]
}`

func openserpTestServer(t *testing.T, handler http.HandlerFunc) *OpenserpBackend {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	return NewOpenserpBackend(server.URL, []string{"google"}, 10*time.Second, false)
}

func TestOpenserpBackend_Name(t *testing.T) {
	b := NewOpenserpBackend("http://localhost:7000", nil, 10*time.Second, false)
	if b.Name() != "openserp" {
		t.Errorf("Name() = %q, want openserp", b.Name())
	}
}

func TestOpenserpBackend_DefaultEngines(t *testing.T) {
	b := NewOpenserpBackend("http://localhost:7000", nil, 10*time.Second, false)
	if len(b.Engines) != 1 || b.Engines[0] != "google" {
		t.Errorf("default engines = %v, want [google]", b.Engines)
	}
}

func TestOpenserpBackend_IsAvailable(t *testing.T) {
	tests := []struct {
		baseURL string
		want    bool
	}{
		{"", false},
		{"not-a-url", false},
		{"http://127.0.0.1:7000", true},
	}
	for _, tt := range tests {
		b := NewOpenserpBackend(tt.baseURL, nil, 10*time.Second, false)
		if got := b.IsAvailable(); got != tt.want {
			t.Errorf("IsAvailable(%q) = %v, want %v", tt.baseURL, got, tt.want)
		}
	}
}

func TestOpenserpBackend_Search_Unavailable(t *testing.T) {
	b := NewOpenserpBackend("", nil, 10*time.Second, false)
	_, err := b.Search(SearchOptions{Query: "test"})
	if err == nil {
		t.Fatal("expected error for unconfigured backend")
	}
	be, ok := err.(*BackendError)
	if !ok || be.Code != ErrCodeUnavailable {
		t.Fatalf("expected ErrCodeUnavailable BackendError, got %v", err)
	}
}

func TestOpenserpBackend_Search_MapsResults(t *testing.T) {
	var gotQuery urlValues
	b := openserpTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		gotQuery = urlValues(r.URL.Query())
		w.Write([]byte(capturedMegaEnvelope))
	})

	results, err := b.Search(SearchOptions{Query: "postgres 18 release notes", NumResults: 10})
	if err != nil {
		t.Fatalf("Search: %v", err)
	}

	if gotQuery.Get("text") != "postgres 18 release notes" {
		t.Errorf("text = %q", gotQuery.Get("text"))
	}
	if gotQuery.Get("engines") != "google" {
		t.Errorf("engines = %q, want google", gotQuery.Get("engines"))
	}
	if gotQuery.Get("limit") != "10" {
		t.Errorf("limit = %q, want 10", gotQuery.Get("limit"))
	}
	if gotQuery.Get("merge") != "1" || gotQuery.Get("dedupe") != "1" {
		t.Errorf("merge/dedupe = %q/%q, want 1/1", gotQuery.Get("merge"), gotQuery.Get("dedupe"))
	}
	if gotQuery.Has("start") {
		t.Errorf("start should be absent on page 1, got %q", gotQuery.Get("start"))
	}

	if len(results) != 2 {
		t.Fatalf("results = %d, want 2", len(results))
	}
	r := results[0]
	if r.Title != "PostgreSQL 18.0 Release Notes" {
		t.Errorf("title = %q", r.Title)
	}
	if r.URL != "https://www.postgresql.org/docs/release/18.0/" {
		t.Errorf("url = %q", r.URL)
	}
	if r.Content != "Release date: 2025-09-25. Migration to Version 18..." {
		t.Errorf("snippet not mapped to content: %q", r.Content)
	}
	// The backend tag is sx's name; the upstream engine rides in Engines.
	if r.Engine != "openserp" {
		t.Errorf("engine = %q, want openserp", r.Engine)
	}
	if len(r.Engines) != 1 || r.Engines[0] != "google" {
		t.Errorf("engines = %v, want [google]", r.Engines)
	}
}

func TestOpenserpBackend_Search_PaginationAndFilters(t *testing.T) {
	var gotQuery urlValues
	b := openserpTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		gotQuery = urlValues(r.URL.Query())
		w.Write([]byte(capturedMegaEnvelope))
	})

	_, err := b.Search(SearchOptions{
		Query: "ripgrep", NumResults: 5, PageNo: 3,
		Language: "de", Site: "github.com", TimeRange: "month",
	})
	if err != nil {
		t.Fatalf("Search: %v", err)
	}

	if gotQuery.Get("start") != "10" {
		t.Errorf("start = %q, want 10 ((3-1)*5)", gotQuery.Get("start"))
	}
	if gotQuery.Get("lang") != "de" {
		t.Errorf("lang = %q", gotQuery.Get("lang"))
	}
	if gotQuery.Get("site") != "github.com" {
		t.Errorf("site = %q", gotQuery.Get("site"))
	}
	date := gotQuery.Get("date")
	if !strings.Contains(date, "..") {
		t.Fatalf("date = %q, want YYYYMMDD..YYYYMMDD range", date)
	}
	parts := strings.Split(date, "..")
	if len(parts) != 2 || len(parts[0]) != 8 || len(parts[1]) != 8 {
		t.Errorf("date format = %q", date)
	}
}

func TestOpenserpBackend_Search_DegradedWhenEnginesFailed(t *testing.T) {
	b := openserpTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{
		  "meta": {"engines_responded": [], "engines_failed": ["google"]},
		  "results": []
		}`))
	})

	_, err := b.Search(SearchOptions{Query: "test", NumResults: 10})
	if err == nil {
		t.Fatal("empty results with failed engines must error (degraded), not return empty success")
	}
	be, ok := err.(*BackendError)
	if !ok || be.Code != ErrCodeDegraded {
		t.Fatalf("expected ErrCodeDegraded, got %v", err)
	}
	if !strings.Contains(err.Error(), "google") {
		t.Errorf("error should name the failed engine: %v", err)
	}
}

func TestOpenserpBackend_Search_EmptyIsSuccessWithoutFailures(t *testing.T) {
	b := openserpTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"meta": {"engines_responded": ["google"], "engines_failed": []}, "results": []}`))
	})

	results, err := b.Search(SearchOptions{Query: "genuinely resultless", NumResults: 10})
	if err != nil {
		t.Fatalf("genuinely empty result set should not error: %v", err)
	}
	if len(results) != 0 {
		t.Errorf("results = %d, want 0", len(results))
	}
}

func TestOpenserpBackend_Search_AllEnginesFailedEnvelope(t *testing.T) {
	// Real shape observed live: mega returns 502 with an error envelope.
	b := openserpTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadGateway)
		w.Write([]byte(`{"error":"all_engines_failed","code":502,"message":"all selected engines failed; google: blocked"}`))
	})

	_, err := b.Search(SearchOptions{Query: "test", NumResults: 10})
	if err == nil {
		t.Fatal("all_engines_failed envelope must error so sx falls back")
	}
	be, ok := err.(*BackendError)
	if !ok {
		t.Fatalf("expected *BackendError, got %T", err)
	}
	if be.Code != http.StatusBadGateway {
		t.Errorf("code = %d, want 502", be.Code)
	}
	if !strings.Contains(err.Error(), "google: blocked") {
		t.Errorf("error should carry upstream detail: %v", err)
	}
}

func TestOpenserpBackend_Search_NonJSONErrorPage(t *testing.T) {
	b := openserpTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		w.Write([]byte("<html>blocked by proxy</html>"))
	})

	_, err := b.Search(SearchOptions{Query: "test", NumResults: 10})
	if err == nil {
		t.Fatal("non-JSON error page must error")
	}
	be, ok := err.(*BackendError)
	if !ok || be.Code != http.StatusForbidden {
		t.Fatalf("expected 403 BackendError, got %v", err)
	}
	if !strings.Contains(err.Error(), "HTTP 403") {
		t.Errorf("error should carry HTTP status: %v", err)
	}
}

func TestOpenserpDateRange(t *testing.T) {
	now := time.Now()
	cases := map[string]bool{
		"day": true, "week": true, "month": true, "year": true, "": false, "fortnight": false,
	}
	for tr, want := range cases {
		got := openserpDateRange(tr)
		if want != (got != "") {
			t.Errorf("openserpDateRange(%q) = %q, want non-empty=%v", tr, got, want)
		}
	}

	// Day range is today..today.
	if got := openserpDateRange("day"); got != now.Format("20060102")+".."+now.Format("20060102") {
		t.Errorf("day range = %q, want today..today", got)
	}
	// Week starts 7 days back.
	week := openserpDateRange("week")
	from := strings.Split(week, "..")[0]
	if from != now.AddDate(0, 0, -7).Format("20060102") {
		t.Errorf("week from = %q, want %q", from, now.AddDate(0, 0, -7).Format("20060102"))
	}
	// Unknown ranges never guess a filter.
	if got := openserpDateRange("fortnight"); got != "" {
		t.Errorf("unknown range should map to no filter, got %q", got)
	}
}

func TestOpenserpBackend_MultiEngineParam(t *testing.T) {
	var gotQuery urlValues
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotQuery = urlValues(r.URL.Query())
		w.Write([]byte(capturedMegaEnvelope))
	}))
	defer server.Close()

	b := NewOpenserpBackend(server.URL, []string{"google", "bing"}, 10*time.Second, false)
	if _, err := b.Search(SearchOptions{Query: "test"}); err != nil {
		t.Fatalf("Search: %v", err)
	}
	if gotQuery.Get("engines") != "google,bing" {
		t.Errorf("engines = %q, want google,bing", gotQuery.Get("engines"))
	}
}

// urlValues is a thin alias keeping test signatures short.
type urlValues map[string][]string

func (u urlValues) Get(key string) string {
	if v, ok := u[key]; ok && len(v) > 0 {
		return v[0]
	}
	return ""
}

func (u urlValues) Has(key string) bool {
	_, ok := u[key]
	return ok
}

// Silence the unused-import guard when json is only used above conditionally.
var _ = json.Marshal
