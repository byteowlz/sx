package main

// batch_run.go: the worker pool, per-query execution and batch output.
// Orchestration only; per-query search reuses runQueryPages from search.go.

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"

	"github.com/byteowlz/sx/backends"
)

// failedStage marks an entry whose backend call produced an error.
const failedStage = "failed"

// runBatch executes a discovered batch and writes it whole. A batch is never
// paged interactively; incompatible output modes are rejected before here.
// A wholly failed batch exits 1 so an agent sees failure from the process
// status alone; any success keeps 0.
func runBatch(queries []string) { batchExecute(queries) }

func batchExecute(queries []string) {
	parallel := config.BatchParallelism
	if parallel <= 0 {
		parallel = defaultBatchParallelism
	}
	if parallel > len(queries) {
		parallel = len(queries)
	}

	entries := batchRun(queries, parallel, backendMgr, searchOpts.ExplicitEngine)
	if err := renderBatch(entries); err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
}

// batchRun executes every unique query with bounded concurrency and returns
// one entry per input query, in input order. Duplicates share the leader's
// entry, so the backend is called once per unique query.
func batchRun(queries []string, parallel int, mgr *backends.Manager, explicitEngine string) []BatchEntry {
	jobs := make([]*batchJob, 0, len(queries))
	byKey := make(map[string]*batchJob, len(queries))
	owner := make([]*batchJob, len(queries))
	for i, q := range queries {
		key := strings.ToLower(strings.Join(strings.Fields(q), " "))
		if job, ok := byKey[key]; ok {
			job.queries = append(job.queries, q)
			owner[i] = job
			continue
		}
		job := &batchJob{queries: []string{q}, done: make(chan struct{})}
		byKey[key] = job
		jobs = append(jobs, job)
		owner[i] = job
	}

	work := make(chan *batchJob)
	var wg sync.WaitGroup
	for w := 0; w < parallel; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for job := range work {
				job.entry = executeBatchEntry(job.queries[0], mgr, explicitEngine)
				close(job.done)
			}
		}()
	}

	go func() {
		defer close(work)
		for _, job := range jobs {
			work <- job
		}
	}()

	entries := make([]BatchEntry, len(queries))
	for i := range queries {
		job := owner[i]
		<-job.done
		entry := job.entry
		entry.Query = queries[i]
		if entry.Results == nil {
			// Failed and empty entries serialize as [] not null: agents
			// iterating the envelope should never need a nil check. Done here
			// (not in executeBatchEntry) so the defensive copy below cannot
			// re-nil an emptied slice.
			entry.Results = []backends.SearchResult{}
		} else {
			entry.Results = append([]backends.SearchResult(nil), entry.Results...)
		}
		entries[i] = entry
	}
	wg.Wait()
	return entries
}

// executeBatchEntry runs one query's search using the same page policy a lone
// invocation uses, and packages its outcome including the backend error text.
func executeBatchEntry(query string, mgr *backends.Manager, explicitEngine string) BatchEntry {
	opts := SearchOptions{
		Query:          query,
		Categories:     searchOpts.Categories,
		SearxngEngines: searchOpts.SearxngEngines,
		Language:       searchOpts.Language,
		TimeRange:      searchOpts.TimeRange,
		Site:           searchOpts.Site,
		SafeSearch:     searchOpts.SafeSearch,
		PageNo:         1,
		ExplicitEngine: explicitEngine,
	}

	results, engine, err := runQueryPages(&opts, mgr, explicitEngine)
	entry := BatchEntry{Query: query, Engine: engine, Results: results}
	if err != nil {
		entry.Error = err.Error()
		entry.Stage = failedStage
	}
	return entry
}

// renderBatch writes the batch to stdout or --output-file. JSON emits the full
// envelope; links-mode emits every URL in input order; the human listing
// prints each query's heading and ranked results with single-mode formatting.
func renderBatch(entries []BatchEntry) error {
	failed := 0
	for _, e := range entries {
		if e.Error != "" {
			failed++
		}
	}
	if failed == len(entries) {
		fmt.Fprintf(os.Stderr, "All %d queries failed:\n", failed)
		for _, e := range entries {
			fmt.Fprintf(os.Stderr, "  %s: %s\n", e.Query, e.Error)
		}
		return errors.New("all queries failed")
	}

	if searchOpts.JSON {
		return renderBatchJSON(entries)
	}
	if searchOpts.LinksOnly {
		return renderBatchLinks(entries)
	}
	return renderBatchText(entries)
}

func renderBatchJSON(entries []BatchEntry) error {
	if searchOpts.OutputFile != "" {
		return writeJSONFile(searchOpts.OutputFile, BatchEnvelope{Queries: entries})
	}
	return printJSON(BatchEnvelope{Queries: entries})
}

// renderBatchLinks emits one URL per line across every query, in input order,
// mirroring single-mode --links-only.
func renderBatchLinks(entries []BatchEntry) error {
	var out strings.Builder
	for _, e := range entries {
		for _, r := range e.Results {
			if link := resultLink(r); link != "" {
				out.WriteString(link)
				out.WriteByte('\n')
			}
		}
	}
	if searchOpts.OutputFile != "" {
		return writeTextFile(searchOpts.OutputFile, out.String())
	}
	fmt.Print(out.String())
	return nil
}

// renderBatchText writes each query's heading and ranked results. Failures
// print their backend error under the heading, keeping both the empty-result
// case and the degraded-backend case legible.
func renderBatchText(entries []BatchEntry) error {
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
		// Renderers must not assume a loaded config: nil-tolerant access keeps a
		// batch renderable in tests and in any embedding that skips config load.
		count := fallbackConfig().ResultCount
		if count <= 0 || count > len(e.Results) {
			count = len(e.Results)
		}
		rendered := renderedResults(e.Results[:count], fallbackConfig().NoColor, e.Engine)
		out.WriteString(rendered)
	}
	if searchOpts.OutputFile != "" {
		return writeTextFile(searchOpts.OutputFile, out.String())
	}
	fmt.Print(out.String())
	return nil
}
