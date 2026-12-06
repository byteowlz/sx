package cli

import (
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/byteowlz/sx/backends"
)

var timeRangeOptions = []string{"day", "week", "month", "year"}
var timeRangeShortOptions = []string{"d", "w", "m", "y"}

var searxngCategories = []string{
	"general", "news", "videos", "images", "music",
	"map", "science", "it", "files", "social media",
}

// categoryAliases maps alternative names to canonical category names
var categoryAliases = map[string]string{
	"social+media": "social media",
	"social-media": "social media",
	"social_media": "social media",
	"socialmedia":  "social media",
}

// initBackendManager creates and configures the backend manager from config
func initBackendManager(config *Config, managed *managedOpenserp) *backends.Manager {
	mgr := backends.NewManager()

	// Register SearXNG backend (single or multi-instance)
	searxngURLs := make([]string, 0, len(config.SearxngURLs)+1)
	if config.SearxngURL != "" {
		searxngURLs = append(searxngURLs, config.SearxngURL)
	}
	searxngURLs = append(searxngURLs, config.SearxngURLs...)
	searxngURLs = backends.DeduplicateSearxngURLs(searxngURLs)

	searxngStrategy := config.SearxngStrategy
	if searxngStrategy == "" {
		searxngStrategy = backends.SearxngStrategyOrdered
	}
	if searxngStrategy != backends.SearxngStrategyOrdered && searxngStrategy != backends.SearxngStrategyParallelFastest {
		fmt.Fprintf(os.Stderr, "Warning: invalid searxng_strategy %q, using %q\n", searxngStrategy, backends.SearxngStrategyOrdered)
		searxngStrategy = backends.SearxngStrategyOrdered
	}

	searxng := backends.NewMultiSearxngBackend(
		searxngURLs,
		config.SearxngUsername,
		config.SearxngPassword,
		config.HTTPMethod,
		time.Duration(config.Timeout)*time.Second,
		config.NoVerifySSL,
		config.NoUserAgent,
		searxngStrategy,
	)
	mgr.Register(searxng)

	// Register Brave backend
	braveAPIKey := config.EnginesBrave.APIKey
	if envKey := os.Getenv("BRAVE_API_KEY"); envKey != "" {
		braveAPIKey = envKey
	}
	brave := backends.NewBraveBackend(
		braveAPIKey,
		time.Duration(config.Timeout)*time.Second,
	)
	mgr.Register(brave)

	// Register Tavily backend
	tavilyAPIKey := config.EnginesTavily.APIKey
	if envKey := os.Getenv("TAVILY_API_KEY"); envKey != "" {
		tavilyAPIKey = envKey
	}
	searchDepth := config.EnginesTavily.SearchDepth
	if searchDepth == "" {
		searchDepth = "basic"
	}
	tavily := backends.NewTavilyBackend(
		tavilyAPIKey,
		time.Duration(config.Timeout)*time.Second,
		searchDepth,
		config.EnginesTavily.IncludeRawContent,
		config.EnginesTavily.IncludeAnswer,
	)
	mgr.Register(tavily)

	// Register Exa backend (API + MCP + auto mode)
	exaAPIKey := config.EnginesExa.APIKey
	if envKey := os.Getenv("EXA_API_KEY"); envKey != "" {
		exaAPIKey = envKey
	}
	exa := backends.NewExaBackend(
		config.EnginesExa.Mode,
		exaAPIKey,
		time.Duration(config.Timeout)*time.Second,
		config.EnginesExa.MCPURL,
		config.EnginesExa.MCPTool,
		config.EnginesExa.NumResults,
	)
	mgr.Register(exa)

	// Register keyless scraper backends (no API key or configuration needed)
	mgr.Register(backends.NewBingBackend(time.Duration(config.Timeout) * time.Second))
	mgr.Register(backends.NewBraveWebBackend(time.Duration(config.Timeout) * time.Second))

	// OpenSERP is opt-in in both modes; registration doesn't start it.
	openserpTimeout := time.Duration(config.Timeout * float64(time.Second))
	if managed == nil {
		mgr.Register(backends.NewOpenserpBackend(config.OpenserpURL, config.OpenserpEngines, openserpTimeout, config.NoVerifySSL))
	} else {
		mgr.Register(backends.NewOnDemandOpenserpBackend(managed.endpoint, config.OpenserpEngines, openserpTimeout))
	}

	// Register Jina backend (keyed or keyless)
	jinaAPIKey := config.EnginesJina.APIKey
	if envKey := os.Getenv("JINA_API_KEY"); envKey != "" {
		jinaAPIKey = envKey
	}
	jina := backends.NewJinaBackend(
		jinaAPIKey,
		time.Duration(config.Timeout)*time.Second,
		config.EnginesJina.AllowKeyless,
		config.EnginesJina.BaseURL,
	)
	mgr.Register(jina)

	// Set primary engine
	engine := config.Engine
	if engine == "" {
		engine = "searxng"
	}
	if err := mgr.SetPrimary(engine); err != nil {
		fmt.Fprintf(os.Stderr, "Warning: %v, falling back to searxng\n", err)
		mgr.SetPrimary("searxng")
	}

	// Set fallback engines
	if len(config.FallbackEngines) > 0 {
		if err := mgr.SetFallbacks(config.FallbackEngines); err != nil {
			fmt.Fprintf(os.Stderr, "Warning: %v\n", err)
		}
	}

	return mgr
}

// performSearch executes one backend call for one query page. It converts the
// invocation's app options into the backend's, and is the only seam both
// runSearch and batch mode use.
func performSearch(query string, pageNo int, optsIn *SearchOptions, config *Config, mgr *backends.Manager, explicitEngine string) ([]backends.SearchResult, string, error) {
	opts := backends.SearchOptions{
		Query:      query,
		Categories: optsIn.Categories,
		Engines:    optsIn.SearxngEngines,
		Language:   optsIn.Language,
		TimeRange:  optsIn.TimeRange,
		Site:       optsIn.Site,
		SafeSearch: optsIn.SafeSearch,
		PageNo:     pageNo,
		NumResults: config.ResultCount,
	}

	if explicitEngine != "" {
		results, err := mgr.SearchExplicit(explicitEngine, opts)
		return results, explicitEngine, err
	}
	return mgr.Search(opts)
}

// runQueryPages runs the page loop for one query using the same app options a
// lone invocation passes: it pages until NumResults are held, stops at an
// empty page, and keeps the fallback chain. Batch mode reuses this whole.
func runQueryPages(opts *SearchOptions, mgr *backends.Manager, explicitEngine string) ([]backends.SearchResult, string, error) {
	var allResults []backends.SearchResult
	var usedEngine string

	// Each backend call returns its own page-sized slice; stop once the
	// requested page count is filled OR split the last overrun page down to
	// exactly that count. A -n 5 search that fetched 10 rows over one page used
	// to emit all 10 (values before this fix), so truncation is part of the
	// page policy, not a display concern.
	// ResultCount 0 means "all results": one page, no truncation, stop.
	// Otherwise fetch pages until the count is filled, splitting the last
	// overrun page down to the requested count.
	// A single page is enough for "all" because every backend returns everything
	// it is willing to serve in one response, capped by its own page size.
	pageSize := config.ResultCount
	if pageSize == 0 {
		pageSize = 1
	}

	for len(allResults) < pageSize {
		results, engine, err := performSearch(opts.Query, opts.PageNo, opts, config, mgr, explicitEngine)
		if err != nil {
			return allResults, usedEngine, err
		}
		if usedEngine == "" {
			usedEngine = engine
		}

		if len(results) == 0 {
			break
		}

		allResults = append(allResults, results...)
		opts.PageNo++
	}

	if config.ResultCount > 0 && len(allResults) > config.ResultCount {
		allResults = allResults[:config.ResultCount]
	}
	return allResults, usedEngine, nil
}

func validateCategory(category string) bool {
	for _, cat := range searxngCategories {
		if cat == category {
			return true
		}
	}
	if _, ok := categoryAliases[category]; ok {
		return true
	}
	return false
}

func normalizeCategory(category string) string {
	if canonical, ok := categoryAliases[category]; ok {
		return canonical
	}
	return category
}

func validateTimeRange(timeRange string) bool {
	for _, tr := range timeRangeOptions {
		if tr == timeRange {
			return true
		}
	}
	for _, tr := range timeRangeShortOptions {
		if tr == timeRange {
			return true
		}
	}
	return false
}

func expandTimeRange(timeRange string) string {
	switch timeRange {
	case "d":
		return "day"
	case "w":
		return "week"
	case "m":
		return "month"
	case "y":
		return "year"
	default:
		return timeRange
	}
}

// validEngineNames returns all valid engine names for help text
func validEngineNames() string {
	return strings.Join([]string{"searxng", "bing", "brave-web", "brave", "tavily", "exa", "jina", "openserp"}, ", ")
}
