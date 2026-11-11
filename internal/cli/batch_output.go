package cli

import (
	"errors"
	"fmt"
	"os"
	"strings"
)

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
		out.WriteString(renderLinks(e.Results))
	}
	return writeOutput(out.String(), searchOpts.OutputFile)
}

// renderBatchText writes each query's heading and ranked results. Failures
// print their backend error under the heading, keeping both the empty-result
// case and the degraded-backend case legible.
func renderBatchText(entries []BatchEntry) error {
	return writeOutput(renderBatchListing(entries), searchOpts.OutputFile)
}

func renderBatchListing(entries []BatchEntry) string {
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
	return out.String()
}
