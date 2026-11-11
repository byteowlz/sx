package cli

import "github.com/byteowlz/sx/backends"

// SearchResult is an alias for backends.SearchResult
type SearchResult = backends.SearchResult

type SearchOptions struct {
	Query          string // the query for this execution unit
	Categories     []string
	SearxngEngines []string // SearXNG-specific engines (not to confuse with search backends)
	SafeSearch     string
	Language       string
	TimeRange      string
	Site           string
	PageNo         int
	Expand         bool
	JSON           bool
	First          bool
	Lucky          bool
	NoPrompt       bool
	Interactive    bool
	Unsafe         bool
	LinksOnly      bool
	OutputFile     string
	Top            bool
	Clean          bool
	TextOnly       bool
	HTMLOnly       bool
	ExplicitEngine string // --engine flag: force a specific search backend
	QueriesFile    string // --queries PATH: batch input file (or "-" = stdin)
	Batch          bool   // --batch: treat args/stdin lines as one query each
}
