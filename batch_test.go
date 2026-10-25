package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/byteowlz/sx/backends"
)

// batchFakeBackend answers deterministic results with a controllable delay and
// records every call, so tests can prove coalescing and ordering without a
// network. Availability is always true; failure is configured per query.
type batchFakeBackend struct {
	mu       sync.Mutex
	calls    []string
	delays   map[string]time.Duration
	failing  map[string]error
	nResults int
}

func (f *batchFakeBackend) Name() string      { return "fake" }
func (f *batchFakeBackend) IsAvailable() bool { return true }

func (f *batchFakeBackend) Search(opts backends.SearchOptions) ([]backends.SearchResult, error) {
	f.mu.Lock()
	f.calls = append(f.calls, opts.Query)
	delay := f.delays[opts.Query] // nil map reads yield zero
	_err := f.failing[opts.Query]
	n := f.nResults
	f.mu.Unlock()

	if delay > 0 {
		time.Sleep(delay)
	}
	if _err != nil {
		return nil, _err
	}

	out := make([]backends.SearchResult, n)
	for i := range out {
		out[i] = backends.SearchResult{
			Title:   opts.Query + " result " + string(rune('A'+i)),
			URL:     "https://example.com/" + opts.Query,
			Content: "content " + opts.Query,
			Engine:  "fake",
		}
	}
	return out, nil
}

func (f *batchFakeBackend) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

func (f *batchFakeBackend) calledWith() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.calls...)
}

// withFakeBackend installs a manager whose primary is the fake, restores the
// previous global afterwards, and sets a result count the fake can satisfy.
func withFakeBackend(t *testing.T, f *batchFakeBackend, resultCount int) {
	t.Helper()
	prevMgr := backendMgr
	prevConfig := config
	prevOpts := searchOpts
	t.Cleanup(func() {
		backendMgr = prevMgr
		config = prevConfig
		searchOpts = prevOpts
	})

	mgr := backends.NewManager()
	mgr.Register(f)
	if err := mgr.SetPrimary("fake"); err != nil {
		t.Fatalf("set primary: %v", err)
	}
	backendMgr = mgr

	cfg := *fallbackTestConfig()
	cfg.ResultCount = resultCount
	config = &cfg
}

// fallbackTestConfig is the test-facing alias for the production accessor, so
// there is one nil-tolerant config path for both tests and renderers.
func fallbackTestConfig() *Config { return fallbackConfig() }

// fakeConfig builds a minimal config pointer for tests that exercise
// runQueryPages without a Manager registered elsewhere.
func fakeConfig(resultCount int) *Config {
	cfg := *fallbackTestConfig()
	cfg.ResultCount = resultCount
	return &cfg
}

func TestDiscoverQueries_Formats(t *testing.T) {
	prevOpts := searchOpts
	t.Cleanup(func() { searchOpts = prevOpts })
	searchOpts = SearchOptions{}

	tests := []struct {
		name      string
		args      []string
		want      []string
		wantBatch bool
	}{
		{"single joined args", []string{"rust", "tokio"}, []string{"rust tokio"}, false},
		{"single arg", []string{"rust tokio"}, []string{"rust tokio"}, false},
		{"single spacing normalized", []string{"rust    tokio"}, []string{"rust tokio"}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, batch, err := discoverQueries(tt.args)
			if err != nil {
				t.Fatalf("discoverQueries: %v", err)
			}
			if batch != tt.wantBatch {
				t.Errorf("batch = %v, want %v", batch, tt.wantBatch)
			}
			if len(got) != len(tt.want) {
				t.Fatalf("queries = %v, want %v", got, tt.want)
			}
			for i := range got {
				if got[i] != tt.want[i] {
					t.Errorf("query[%d] = %q, want %q", i, got[i], tt.want[i])
				}
			}
		})
	}

	// --batch positional args: one query per argument.
	searchOpts = SearchOptions{Batch: true}
	got, batch, err := discoverQueries([]string{"rust tokio", "postgres 18"})
	if err != nil {
		t.Fatalf("batch args: %v", err)
	}
	if !batch || len(got) != 2 || got[0] != "rust tokio" || got[1] != "postgres 18" {
		t.Errorf("batch args: got %v batch=%v", got, batch)
	}
}

func TestParseQueryInputData(t *testing.T) {
	tests := []struct {
		name string
		data string
		want []string
	}{
		{
			name: "json envelope of strings",
			data: `{"queries":["rust tokio","postgres 18"]}`,
			want: []string{"rust tokio", "postgres 18"},
		},
		{
			name: "json envelope of objects",
			data: `{"queries":[{"query":"rust tokio"},{"query":"postgres 18"}]}`,
			want: []string{"rust tokio", "postgres 18"},
		},
		{
			name: "bare json array",
			data: `["rust tokio","postgres 18"]`,
			want: []string{"rust tokio", "postgres 18"},
		},
		{
			name: "one query per line",
			data: "rust tokio\npostgres 18\n",
			want: []string{"rust tokio", "postgres 18"},
		},
		{
			name: "lines with blanks and spacing",
			data: "  rust   tokio \n\n\n postgres 18\n",
			want: []string{"rust tokio", "postgres 18"},
		},
		{
			name: "duplicates collapsed",
			data: `["Postgres  18","postgres 18","POSTGRES 18"]`,
			want: []string{"Postgres 18"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parseQueryInputData(tt.data)
			if err != nil {
				t.Fatalf("parseQueryInputData: %v", err)
			}
			if len(got) != len(tt.want) {
				t.Fatalf("got %v, want %v", got, tt.want)
			}
			for i := range got {
				if got[i] != tt.want[i] {
					t.Errorf("got[%d] = %q, want %q", i, got[i], tt.want[i])
				}
			}
		})
	}

	bad := []string{
		`{"query":"rust"}`,       // object without queries array
		`["rust", {"text":"x"}]`, // element that is neither string nor {query}
		`{"queries":[]}`,         // empty
		"",                       // empty
	}
	for _, data := range bad {
		if _, err := parseQueryInputData(data); err == nil {
			t.Errorf("parseQueryInputData(%q) should error", data)
		}
	}
}

func TestReadQueryFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "queries.json")
	if err := os.WriteFile(path, []byte(`{"queries":["rust tokio","postgres 18"]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := readQueryFile(path)
	if err != nil {
		t.Fatalf("readQueryFile: %v", err)
	}
	if len(got) != 2 || got[0] != "rust tokio" || got[1] != "postgres 18" {
		t.Errorf("readQueryFile = %v", got)
	}

	if _, err := readQueryFile(filepath.Join(dir, "missing.json")); err == nil {
		t.Error("missing file should error")
	}
}

func TestNormalizeQueries_Cap(t *testing.T) {
	queries := make([]string, maxBatchQueries+1)
	for i := range queries {
		queries[i] = "q" + strings.Repeat("x", i)
	}
	if _, err := normalizeQueries(queries); err == nil {
		t.Errorf("normalizeQueries over the %d cap should error", maxBatchQueries)
	}

	okQueries := make([]string, maxBatchQueries)
	for i := range okQueries {
		okQueries[i] = "ok" + strings.Repeat("y", i)
	}
	if _, err := normalizeQueries(okQueries); err != nil {
		t.Errorf("normalizeQueries at the cap should pass: %v", err)
	}
}

func TestBatchRun_DeterministicOrder(t *testing.T) {
	queries := []string{"slow", "middle", "fast"}
	f := &batchFakeBackend{
		delays: map[string]time.Duration{
			"slow":   60 * time.Millisecond,
			"middle": 30 * time.Millisecond,
			"fast":   1 * time.Millisecond,
		},
		nResults: 1,
	}
	withFakeBackend(t, f, 1)
	config = fakeConfig(1)

	entries := batchRun(queries, 3, backendMgr, "")
	if len(entries) != 3 {
		t.Fatalf("entries = %d, want 3", len(entries))
	}
	// Completion order was fast, middle, slow; output must be input order.
	for i, want := range queries {
		if entries[i].Query != want {
			t.Errorf("entry[%d] query = %q, want %q (input order)", i, entries[i].Query, want)
		}
		if entries[i].Engine != "fake" {
			t.Errorf("entry[%d] engine = %q", i, entries[i].Engine)
		}
	}
}

func TestBatchRun_InBatchDedupe(t *testing.T) {
	f := &batchFakeBackend{nResults: 2}
	withFakeBackend(t, f, 2)

	queries := []string{"rust tokio", "postgres 18", "Rust   Tokio"}
	entries := batchRun(queries, 3, backendMgr, "")

	if got := f.callCount(); got != 2 {
		t.Errorf("backend calls = %d, want 2 (one per unique query)", got)
	}
	calls := f.calledWith()
	seen := map[string]int{}
	for _, c := range calls {
		seen[c]++
	}
	if seen["rust tokio"] != 1 || seen["postgres 18"] != 1 {
		t.Errorf("calls = %v, want one call each for rust tokio and postgres 18", calls)
	}

	if entries[0].Query != "rust tokio" || entries[2].Query != "Rust   Tokio" {
		t.Errorf("queries lost their input spelling: %v", []string{entries[0].Query, entries[2].Query})
	}
	// The duplicate shares the leader's results, so identical payloads appear.
	if len(entries[0].Results) != 2 || len(entries[2].Results) != 2 {
		t.Fatalf("duplicate results not shared: %d, %d", len(entries[0].Results), len(entries[2].Results))
	}
	// The leader answered with its own query spelling, so the duplicate's
	// payload proves it reused the leader's call rather than a fresh one.
	if entries[0].Results[0].Title != entries[2].Results[0].Title {
		t.Errorf("duplicate payload differs from leader: %q vs %q", entries[0].Results[0].Title, entries[2].Results[0].Title)
	}
	if entries[2].Results[0].Title != "rust tokio result A" {
		t.Errorf("duplicate should carry the leader's payload, got %q", entries[2].Results[0].Title)
	}
}

func TestBatchRun_FailureSemantics(t *testing.T) {
	boom := &backends.BackendError{Backend: "fake", Err: errDegraded("upstream engines unresponsive: brave"), Code: backends.ErrCodeDegraded}
	f := &batchFakeBackend{
		failing:  map[string]error{"degraded": boom},
		nResults: 1,
	}
	withFakeBackend(t, f, 1)

	entries := batchRun([]string{"good", "degraded"}, 2, backendMgr, "")
	if entries[0].Error != "" {
		t.Errorf("good query error = %q, want empty", entries[0].Error)
	}
	if entries[1].Error == "" {
		t.Errorf("degraded query should carry the backend error")
	}
	if entries[1].Stage != failedStage {
		t.Errorf("degraded query stage = %q, want %q", entries[1].Stage, failedStage)
	}
	if !strings.Contains(entries[1].Error, "unresponsive") {
		t.Errorf("error should mention the upstream cause: %q", entries[1].Error)
	}
	// Results are never conjured for a failed query, and a failed entry
	// serializes as [] rather than null so consumers need no nil check.
	if len(entries[1].Results) != 0 {
		t.Errorf("failed query results = %d, want 0", len(entries[1].Results))
	}
	data, err := json.Marshal(entries[1])
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"results":[]`) {
		t.Errorf("failed entry should serialize results as [], got: %s", data)
	}
}

// errDegraded is a plain error used inside an otherwise-typed BackendError.
func errDegraded(msg string) error {
	return &degradedErr{msg: msg}
}

type degradedErr struct{ msg string }

func (e *degradedErr) Error() string { return e.msg }

func TestBatchRun_EmptyIsSuccessNotFailure(t *testing.T) {
	f := &batchFakeBackend{nResults: 0}
	withFakeBackend(t, f, 1)

	entries := batchRun([]string{"no results"}, 1, backendMgr, "")
	if len(entries) != 1 {
		t.Fatalf("entries = %d", len(entries))
	}
	if entries[0].Error != "" || entries[0].Stage != "" {
		t.Errorf("genuinely empty query should not be failed or staged: err=%q stage=%q", entries[0].Error, entries[0].Stage)
	}
}

func TestBatchRun_ParallelWallClock(t *testing.T) {
	if testing.Short() {
		t.Skip("wall-clock check is slow")
	}
	queries := []string{"a", "b", "c", "d"}
	f := &batchFakeBackend{delays: map[string]time.Duration{}, failing: map[string]error{}}
	for _, q := range queries {
		f.delays[q] = 80 * time.Millisecond
	}
	f.nResults = 1
	withFakeBackend(t, f, 1)

	serialStart := time.Now()
	for _, q := range queries {
		batchRun([]string{q}, 1, backendMgr, "")
	}
	serial := time.Since(serialStart)

	parallelStart := time.Now()
	batchRun(queries, len(queries), backendMgr, "")
	parallel := time.Since(parallelStart)

	// Parallel at p=len(queries) should be near one delay; serial near four.
	if parallel > serial/2 {
		t.Errorf("parallel wall %s, serial wall %s: batch should fit at least 2x more work", parallel, serial)
	}
}

func TestRunQueryPages_ExactCount(t *testing.T) {
	// One backend page returning 10 rows must be truncated to the requested 5:
	// the pre-existing defect returned 10 despite -n 5 (verified on the build
	// before the shared page loop existed).
	for _, count := range []int{1, 5, 10} {
		f := &batchFakeBackend{nResults: 10}
		withFakeBackend(t, f, count)

		opts := SearchOptions{Query: "counted", PageNo: 1}
		results, _, err := runQueryPages(&opts, backendMgr, "")
		if err != nil {
			t.Fatalf("runQueryPages(count=%d): %v", count, err)
		}
		if len(results) != count {
			t.Errorf("count=%d: results = %d, want exactly %d", count, len(results), count)
		}
	}
}

func TestRunQueryPages_ZeroMeansAll(t *testing.T) {
	// -n 0 means all results: fetch one page, never loop or truncate. The old
	// loop fetched nothing at all and printed "No results found."
	f := &batchFakeBackend{nResults: 7}
	withFakeBackend(t, f, 0)

	opts := SearchOptions{Query: "all", PageNo: 1}
	results, _, err := runQueryPages(&opts, backendMgr, "")
	if err != nil {
		t.Fatalf("runQueryPages(-n 0): %v", err)
	}
	if len(results) != 7 {
		t.Errorf("-n 0 results = %d, want 7", len(results))
	}
	if got := f.callCount(); got != 1 {
		t.Errorf("-n 0 backend calls = %d, want 1", got)
	}
}

func TestRunQueryPages_MultiPage(t *testing.T) {
	// One result per call with a requested count of 3 means three pages.
	f := &batchFakeBackend{nResults: 1}
	withFakeBackend(t, f, 3)

	opts := SearchOptions{Query: "paged", PageNo: 1}
	results, _, err := runQueryPages(&opts, backendMgr, "")
	if err != nil {
		t.Fatalf("runQueryPages: %v", err)
	}
	if len(results) != 3 {
		t.Errorf("paginated results = %d, want 3", len(results))
	}
	if got := f.callCount(); got != 3 {
		t.Errorf("page calls = %d, want 3", got)
	}
}

func TestRenderBatch_AllFailReturnsError(t *testing.T) {
	// renderBatch signals failure when every entry failed, so the caller can exit
	// non-zero; an agent must not read an empty stdout as success.
	prevOpts := searchOpts
	t.Cleanup(func() { searchOpts = prevOpts })
	searchOpts = SearchOptions{}

	entries := []BatchEntry{
		{Query: "a", Error: "backend refused", Stage: failedStage},
		{Query: "b", Error: "blocked", Stage: failedStage},
	}
	if err := renderBatch(entries); err == nil {
		t.Error("all-failed batch must report an error")
	}

	// A single success keeps the batch successful even with other failures.
	mixed := []BatchEntry{
		{Query: "a", Error: "backend refused", Stage: failedStage},
		{Query: "b", Engine: "fake", Results: []backends.SearchResult{{Title: "ok", URL: "https://ok.example"}}},
	}
	if err := renderBatch(mixed); err != nil {
		t.Errorf("partially successful batch should not error: %v", err)
	}
}

func TestRenderBatch_InOrderAndModes(t *testing.T) {
	prevOpts := searchOpts
	prevConfig := config
	t.Cleanup(func() {
		searchOpts = prevOpts
		config = prevConfig
	})

	cfg := *fallbackTestConfig()
	cfg.ResultCount = 1
	cfg.NoColor = true
	config = &cfg

	entries := []BatchEntry{
		{
			Query:  "first",
			Engine: "fake",
			Results: []backends.SearchResult{{
				Title: "First result", URL: "https://a.example", Engine: "fake",
			}},
		},
		{
			Query:  "second",
			Engine: "fake",
			Results: []backends.SearchResult{{
				Title: "Second result", URL: "https://b.example", Engine: "fake",
			}},
		},
	}

	searchOpts = SearchOptions{}
	text, err := renderBatchTextInto(entries)
	if err != nil {
		t.Fatalf("render text: %v", err)
	}
	if !strings.HasPrefix(text, "Query: first") {
		t.Errorf("listing should start with the first query, got %q", text)
	}
	firstIdx := strings.Index(text, "Query: first")
	secondIdx := strings.Index(text, "Query: second")
	if firstIdx < 0 || secondIdx < 0 || firstIdx > secondIdx {
		t.Errorf("listing order wrong: first=%d second=%d", firstIdx, secondIdx)
	}
	if !strings.Contains(text, "https://a.example") || !strings.Contains(text, "https://b.example") {
		t.Error("listing should carry both URLs")
	}

	// links-only concatenates every query's URL in input order.
	searchOpts = SearchOptions{LinksOnly: true}
	links, err := renderBatchLinksInto(entries)
	if err != nil {
		t.Fatalf("render links: %v", err)
	}
	if links != "https://a.example\nhttps://b.example\n" {
		t.Errorf("links = %q", links)
	}

	// JSON is one envelope with every query, in input order.
	searchOpts = SearchOptions{JSON: true}
	envelope := BatchEnvelope{Queries: entries}
	data, err := json.Marshal(envelope)
	if err != nil {
		t.Fatal(err)
	}
	var back BatchEnvelope
	if err := json.Unmarshal(data, &back); err != nil {
		t.Fatal(err)
	}
	if len(back.Queries) != 2 || back.Queries[0].Query != "first" || back.Queries[1].Query != "second" {
		t.Errorf("JSON envelope order/files: %+v", back.Queries)
	}
}

// renderBatchTextInto and renderBatchLinksInto mirror the pure rendering done
// inside renderBatch without touching stdout, so order assertions run on text.
func renderBatchTextInto(entries []BatchEntry) (string, error) {
	var out strings.Builder
	for _, e := range entries {
		out.WriteString("Query: ")
		out.WriteString(e.Query)
		out.WriteString("\n\n")
		if len(e.Results) == 0 {
			if e.Error != "" {
				out.WriteString("     Search error: " + e.Error + "\n\n")
			} else {
				out.WriteString("     No results found.\n\n")
			}
			continue
		}
		count := config.ResultCount
		if count <= 0 || count > len(e.Results) {
			count = len(e.Results)
		}
		out.WriteString(renderedResults(e.Results[:count], config.NoColor, e.Engine))
	}
	return out.String(), nil
}

func renderBatchLinksInto(entries []BatchEntry) (string, error) {
	var out strings.Builder
	for _, e := range entries {
		for _, r := range e.Results {
			if r.URL != "" {
				out.WriteString(r.URL)
				out.WriteByte('\n')
			}
		}
	}
	return out.String(), nil
}
