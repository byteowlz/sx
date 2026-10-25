package main

// batch.go: input discovery and the batch envelope types.
//
// One sx invocation can run N queries concurrently against one backend
// manager and emit results in input order. That crosses a boundary the
// single-query path never offered: agents firing ten searches used to shell
// out ten sx processes to get overlap (0.84 s for 3 concurrent, 4.7 s for 10).
//
// Deliberate choices:
//   - results are indexed by input order, not streamed by completion, so
//     JSON and ranked output stay deterministic for agents that parse them;
//   - identical queries within one batch coalesce into one backend call and
//     share the entry (in-batch dedupe), cutting the backend pressure that
//     parallel subagents create;
//   - one failing query never cancels the batch: each entry carries its own
//     error and stage, and stdout stays exit 0 when at least one succeeded;
//   - --output-file writes the whole envelope, so a file consumer sees every
//     query rather than only the last one.
//
// Batch mode adds orchestration only. Per-query execution reuses
// performSearch (search.go) exactly as a lone invocation does: no new search
// policy, no change to fallback ordering or page sizing.

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/byteowlz/sx/backends"
)

// maxBatchQueries caps a batch so a runaway input cannot spawn unbounded
// backend pressure. 200 simultaneous queries would exceed what one SearXNG
// instance (or a free-tier scraper) tolerates; the worker cap already
// throttles execution, and this also keeps output volume sane.
const maxBatchQueries = 200

// defaultBatchParallelism is the default cross-query worker count. It leaves
// room for per-query backend fan-out (fallback chain + SearXNG instances)
// without stampeding a single instance.
const defaultBatchParallelism = 4

// BatchEntry is one query's outcome inside a batch. Stage marks the
// distinction an agent needs: "results":[] with no error is a genuinely
// result-less query; "stage":"failed" means the backend refused (degraded
// SearXNG instance, rate limit) and the next call should retry the real
// backend rather than caching emptiness.
type BatchEntry struct {
	Query   string                  `json:"query"`
	Engine  string                  `json:"engine,omitempty"`
	Stage   string                  `json:"stage,omitempty"`
	Results []backends.SearchResult `json:"results"`
	Error   string                  `json:"error,omitempty"`
}

// BatchEnvelope is the JSON shape of a batch run; Queries preserves input
// order, which is also output order.
type BatchEnvelope struct {
	Queries []BatchEntry `json:"queries"`
}

// batchJob carries one unique query into the worker pool. Duplicate queries
// share a job so the backend is hit once per unique query.
type batchJob struct {
	queries []string
	done    chan struct{}
	entry   BatchEntry
}

// discoverQueries resolves the invocation's queries and whether the run is a
// batch. Sources in precedence order:
//
//  1. --queries PATH ("-" = stdin): a JSON envelope {"queries":[...]}, a JSON
//     array, or one query per line. Always a batch.
//  2. positional args: one query joined by spaces (legacy single search),
//     or, with --batch, each argument is its own query.
//  3. piped stdin with no args and no --queries: JSON-shaped input is a batch
//     (agents emit {"queries":[...]} or [...]); with --batch, one query per
//     line is a batch; otherwise stdin lines are one query, joined by spaces
//     exactly as before, so existing pipelines keep working.
//
// Returns (queries, batch, error). Queries are whitespace-normalized, empties
// dropped, duplicates collapsed and the count capped.
func discoverQueries(args []string) ([]string, bool, error) {
	if searchOpts.QueriesFile != "" {
		queries, err := readQueryFile(searchOpts.QueriesFile)
		return queries, true, err
	}

	if len(args) > 0 {
		if searchOpts.Batch {
			queries, err := normalizeQueries(args)
			return queries, true, err
		}
		joined := strings.Join(args, " ")
		norm := strings.Join(strings.Fields(joined), " ")
		if norm == "" {
			return nil, false, errors.New("empty query")
		}
		return []string{norm}, false, nil
	}

	if isPipeInput() {
		data, err := readStdinAll()
		if err != nil {
			return nil, false, fmt.Errorf("reading stdin: %w", err)
		}
		trimmed := strings.TrimSpace(data)
		if trimmed == "" {
			return nil, false, errors.New("empty input from stdin")
		}
		if looksLikeJSON(trimmed) {
			queries, err := parseJSONQueries(trimmed)
			return queries, true, err
		}
		if searchOpts.Batch {
			queries, err := parseLines(trimmed)
			return queries, true, err
		}
		norm := strings.Join(strings.Fields(trimmed), " ")
		return []string{norm}, false, nil
	}

	return nil, false, errors.New("no queries provided")
}

func readQueryFile(path string) ([]string, error) {
	if path == "-" {
		data, err := readStdinAll()
		if err != nil {
			return nil, fmt.Errorf("reading stdin: %w", err)
		}
		return parseQueryInputData(data)
	}

	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("reading queries file %q: %w", path, err)
	}
	return parseQueryInputData(string(raw))
}

// parseQueryInputData accepts JSON envelope, JSON array, or one-query-per-line
// text, in that order.
func parseQueryInputData(data string) ([]string, error) {
	trimmed := strings.TrimSpace(data)
	if trimmed == "" {
		return nil, errors.New("no queries in input")
	}
	if looksLikeJSON(trimmed) {
		return parseJSONQueries(trimmed)
	}
	return parseLines(trimmed)
}

func looksLikeJSON(data string) bool {
	t := strings.TrimSpace(data)
	return strings.HasPrefix(t, "{") || strings.HasPrefix(t, "[")
}

// parseJSONQueries accepts {"queries": [...]} or a bare [...] array. Each
// element may be a plain string or an object carrying {"query": "..."} — the
// shapes agents usually emit for search lists.
func parseJSONQueries(data string) ([]string, error) {
	queries, err := decodeJSONQueries(strings.TrimSpace(data))
	if err != nil {
		return nil, fmt.Errorf("invalid JSON queries input: %w", err)
	}
	return normalizeQueries(queries)
}

func decodeJSONQueries(data string) ([]string, error) {
	var envelope struct {
		Queries []json.RawMessage `json:"queries"`
	}
	var bare []json.RawMessage

	if strings.HasPrefix(data, "{") {
		if err := json.Unmarshal([]byte(data), &envelope); err != nil {
			return nil, fmt.Errorf("invalid queries envelope: %w", err)
		}
		if envelope.Queries == nil {
			return nil, errors.New(`JSON object must carry a "queries" array`)
		}
		return decodeQueryElements(envelope.Queries)
	}

	if err := json.Unmarshal([]byte(data), &bare); err != nil {
		return nil, fmt.Errorf("invalid query array: %w", err)
	}
	return decodeQueryElements(bare)
}

func decodeQueryElements(elements []json.RawMessage) ([]string, error) {
	out := make([]string, 0, len(elements))
	for i, el := range elements {
		var s string
		if err := json.Unmarshal(el, &s); err == nil {
			out = append(out, s)
			continue
		}
		var obj struct {
			Query string `json:"query"`
		}
		if err := json.Unmarshal(el, &obj); err == nil && strings.TrimSpace(obj.Query) != "" {
			out = append(out, obj.Query)
			continue
		}
		return nil, fmt.Errorf("element %d is not a query string or {\"query\":...} object", i+1)
	}
	return out, nil
}

// parseLines keeps one query per non-empty line: a line is the query, not a
// fragment of one, so a batch never re-joins lines.
func parseLines(data string) ([]string, error) {
	out := make([]string, 0)
	for _, line := range strings.Split(data, "\n") {
		line = strings.Join(strings.Fields(line), " ")
		if line == "" {
			continue
		}
		out = append(out, line)
	}
	if len(out) == 0 {
		return nil, errors.New("no queries in input")
	}
	return normalizeQueries(out)
}

// normalizeQueries collapses internal whitespace, drops empties, coalesces
// case-insensitive duplicates and caps the count.
func normalizeQueries(queries []string) ([]string, error) {
	seen := make(map[string]struct{}, len(queries))
	out := make([]string, 0, len(queries))
	for _, q := range queries {
		norm := strings.Join(strings.Fields(q), " ")
		if norm == "" {
			continue
		}
		key := strings.ToLower(norm)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, norm)
	}

	if len(out) == 0 {
		return nil, errors.New("no queries in input")
	}
	if len(out) > maxBatchQueries {
		return nil, fmt.Errorf("batch has %d queries, exceeding the cap of %d", len(out), maxBatchQueries)
	}
	return out, nil
}

// readStdinAll reads all of stdin, not merely its first line.
func readStdinAll() (string, error) {
	var b strings.Builder
	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for scanner.Scan() {
		if b.Len() > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(scanner.Text())
	}
	return b.String(), scanner.Err()
}
