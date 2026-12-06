package cli

import (
	"fmt"
	"math/rand"
	"os"
	"strings"

	"github.com/spf13/cobra"
)

func runSearchCommand(cmd *cobra.Command, args []string) int {
	if !config.OpenserpOnDemand || cmd.Flags().Changed("openserp-url") {
		return runSearch(cmd, args, nil)
	}
	return withManagedOpenserp(config, func(managed *managedOpenserp) int {
		return runSearch(cmd, args, managed)
	})
}

func runSearch(cmd *cobra.Command, args []string, managed *managedOpenserp) int {
	// Discover queries
	queries, batchMode, err := discoverQueries(args)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		return 0
	}
	if len(queries) == 0 {
		cmd.Help()
		return 0
	}

	// Ensure config file exists for actual searches
	if err := ensureConfig(); err != nil {
		fmt.Fprintf(os.Stderr, "Error creating config: %v\n", err)
		return 0
	}

	// Initialize backend manager
	backendMgr = initBackendManager(config, managed)

	// Determine interactive mode:
	// 1. Explicit -i/--interactive flag wins
	// 2. Config default_output = "interactive" enables it
	// 3. Auto-detect: interactive when stdout is TTY and no special output flags
	// 4. Default: non-interactive
	interactive := searchOpts.Interactive
	if !interactive && config.DefaultOutput == "interactive" {
		interactive = true
	}
	// Piped output is never interactive
	if !isTerminal(os.Stdout) || isPipeInput() {
		interactive = false
	}
	// Special output formats are never interactive
	if searchOpts.JSON || searchOpts.LinksOnly || searchOpts.HTMLOnly || searchOpts.TextOnly || searchOpts.Top {
		interactive = false
	}

	// Handle category shortcuts
	if images, _ := cmd.Flags().GetBool("images"); images {
		searchOpts.Categories = []string{"images"}
	}
	if files, _ := cmd.Flags().GetBool("files"); files {
		searchOpts.Categories = []string{"files"}
	}
	if music, _ := cmd.Flags().GetBool("music"); music {
		searchOpts.Categories = []string{"music"}
	}
	if news, _ := cmd.Flags().GetBool("news"); news {
		searchOpts.Categories = []string{"news"}
	}
	if social, _ := cmd.Flags().GetBool("social"); social {
		searchOpts.Categories = []string{"social media"}
	}
	if videos, _ := cmd.Flags().GetBool("videos"); videos {
		searchOpts.Categories = []string{"videos"}
	}

	// Handle unsafe flag
	if searchOpts.Unsafe {
		searchOpts.SafeSearch = "none"
	}

	// Handle top flag - show only first result
	if searchOpts.Top {
		config.ResultCount = 1
	}

	if imageErr := validateImageOptions(searchOpts); imageErr != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", imageErr)
		return 1
	}

	// Batch mode needs a validated engine check up front too, but a batch
	// spanning engines would need per-query checks; one invocation keeps one
	// engine selection for the whole batch, exactly like a single search.
	engineToUse := searchOpts.ExplicitEngine
	if engineToUse == "" {
		engineToUse = config.Engine
	}
	if engineToUse == "" {
		engineToUse = "searxng"
	}
	if engineToUse == "searxng" && !hasSearxngConfigured(config) {
		fmt.Fprintf(os.Stderr, "Error: no SearXNG instance configured (set searxng_url or searxng_urls)\n")
		fmt.Fprintf(os.Stderr, "Set searxng_url/searxng_urls in config.toml or use --engine brave/tavily/exa/jina\n")
		return 0
	}

	// Validate categories
	for _, category := range searchOpts.Categories {
		if !validateCategory(category) {
			fmt.Fprintf(os.Stderr, "Error: Invalid category '%s'. Supported categories are: %s\n",
				category, strings.Join(searxngCategories, ", "))
			return 0
		}
	}

	// Validate time range
	if searchOpts.TimeRange != "" {
		if !validateTimeRange(searchOpts.TimeRange) {
			fmt.Fprintf(os.Stderr, "Error: Invalid time range '%s'. Use: %s\n",
				searchOpts.TimeRange, strings.Join(timeRangeOptions, ", "))
			return 0
		}
		searchOpts.TimeRange = expandTimeRange(searchOpts.TimeRange)
	}

	// Set defaults from config
	if searchOpts.SafeSearch == "" {
		searchOpts.SafeSearch = config.SafeSearch
	}

	// Record the queries in history, under the same cross-process lock. Batch
	// mode appends every query, so a batch is traceable in sx history.
	for _, query := range queries {
		if err := appendHistory(query); err != nil {
			fmt.Fprintf(os.Stderr, "Warning: history: %v\n", err)
		}
	}

	// Batch mode is its own top-level path, never fan-out inside interactive
	// mode. text/html extraction renders per-result pages rather than per
	// query, so it stays a single-query feature; interactive paging is banned
	// because a batch is written whole.
	if batchMode {
		switch {
		case searchOpts.TextOnly || searchOpts.HTMLOnly || searchOpts.Interactive:
			fmt.Fprintf(os.Stderr, "Error: --batch cannot be combined with --text, --html or --interactive\n")
			return 0
		}
		return runBatch(queries)
	}

	query := queries[0]
	startAt := 0
	var allResults []SearchResult

	for {
		// Fetch the requested count through the same policy batch mode uses:
		// runQueryPages pages until the count is filled and truncates overrun,
		// so -n 5 emits exactly 5 in either path. Later iterations happen only
		// when the interactive pager commits a new query/page/range/site.
		opts := searchOpts
		opts.Query = query
		results, _, err := runQueryPages(&opts, backendMgr, searchOpts.ExplicitEngine)
		if err != nil {
			// Every backend failed. Exit non-zero like an all-failed batch so
			// scripts and agents read failure from the process status.
			fmt.Fprintf(os.Stderr, "Search error: %v\n", err)
			return 1
		}
		allResults = results
		if len(allResults) == 0 {
			fmt.Println("No results found.")
			return 0
		}

		// Handle special output formats
		if searchOpts.JSON {
			if searchOpts.OutputFile != "" {
				if err := printJSONToFile(allResults, searchOpts.OutputFile, query, searchOpts.Clean); err != nil {
					fmt.Fprintf(os.Stderr, "Error writing JSON to file: %v\n", err)
				}
			} else {
				if searchOpts.Clean {
					if err := printJSONResultsClean(allResults, query); err != nil {
						fmt.Fprintf(os.Stderr, "Error formatting JSON: %v\n", err)
					}
				} else {
					if err := printJSONResults(allResults, query); err != nil {
						fmt.Fprintf(os.Stderr, "Error formatting JSON: %v\n", err)
					}
				}
			}
			return 0
		}

		if searchOpts.LinksOnly {
			count := config.ResultCount
			if count == 0 {
				count = len(allResults)
			}
			end := startAt + count
			if end > len(allResults) {
				end = len(allResults)
			}
			linksResults := allResults[startAt:end]
			if err := printLinksOnly(linksResults, searchOpts.OutputFile); err != nil {
				fmt.Fprintf(os.Stderr, "Error outputting links: %v\n", err)
			}
			return 0
		}

		if searchOpts.HTMLOnly {
			count := config.ResultCount
			if count == 0 {
				count = len(allResults)
			}
			end := startAt + count
			if end > len(allResults) {
				end = len(allResults)
			}
			htmlResults := allResults[startAt:end]
			if err := printHTMLOnly(htmlResults, searchOpts.OutputFile, config); err != nil {
				fmt.Fprintf(os.Stderr, "Error outputting HTML: %v\n", err)
			}
			return 0
		}

		if searchOpts.TextOnly {
			count := config.ResultCount
			if count == 0 {
				count = len(allResults)
			}
			end := startAt + count
			if end > len(allResults) {
				end = len(allResults)
			}
			textResults := allResults[startAt:end]
			if err := printTextOnly(textResults, searchOpts.OutputFile, config); err != nil {
				fmt.Fprintf(os.Stderr, "Error outputting text: %v\n", err)
			}
			return 0
		}

		// Handle first/lucky options
		if searchOpts.First && len(allResults) > 0 {
			if err := openURL(allResults[0].URL); err != nil {
				fmt.Fprintf(os.Stderr, "Error opening URL: %v\n", err)
			}
			return 0
		}

		if searchOpts.Lucky && len(allResults) > 0 {
			randomResult := allResults[rand.Intn(len(allResults))]
			if err := openURL(randomResult.URL); err != nil {
				fmt.Fprintf(os.Stderr, "Error opening URL: %v\n", err)
			}
			return 0
		}

		// Display results
		count := config.ResultCount
		if count == 0 {
			count = len(allResults)
		}

		if searchOpts.OutputFile != "" {
			if err := printResultsToFile(allResults, count, startAt, searchOpts.Expand, config.NoColor, query, searchOpts.OutputFile); err != nil {
				fmt.Fprintf(os.Stderr, "Error writing results to file: %v\n", err)
			}
		} else {
			printResults(allResults, count, startAt, searchOpts.Expand, config.NoColor, query)
		}

		// Exit if not interactive
		if !interactive {
			return 0
		}

		// Interactive prompt
		if !handleInteractiveSession(&query, &allResults, &startAt, &searchOpts) {
			return 0
		}
	}
}
