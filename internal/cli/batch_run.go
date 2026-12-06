package cli

// Cross-query worker pool and per-query execution; presentation lives in batch_output.go.
// Orchestration only; per-query search reuses runQueryPages from search.go.

import (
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
func runBatch(queries []string) int {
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
		return 1
	}
	return 0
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
			owner[i] = job
			continue
		}
		job := &batchJob{query: q, done: make(chan struct{})}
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
				job.entry = executeBatchEntry(job.query, mgr, explicitEngine)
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
