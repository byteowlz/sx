package cli

import (
	"fmt"
	"os"
	"strings"

	"github.com/byteowlz/sx/backends"
	"github.com/spf13/cobra"
)

var (
	config     *Config
	searchOpts SearchOptions
	backendMgr *backends.Manager
)

// Run executes the command-line application. Only the root executable calls it;
// command handlers and implementation details remain internal to this package.
func Run(version string) {
	var err error
	config, err = loadConfig()
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error loading config: %v\n", err)
		os.Exit(1)
	}

	var rootCmd = &cobra.Command{
		Use:     "sx [query...]",
		Short:   "SearXNG from the command line",
		Long:    "sx is a command-line interface for SearXNG search instances, inspired by ddgr and googler.",
		Version: version,
		Run: func(cmd *cobra.Command, args []string) {
			if status := runSearchCommand(cmd, args); status != 0 {
				os.Exit(status)
			}
		},
		Args:                  cobra.ArbitraryArgs,
		DisableFlagsInUseLine: true,
	}

	// Add flags
	rootCmd.Flags().StringVar(&config.SearxngURL, "searxng-url", config.SearxngURL, "Primary SearXNG instance URL")
	rootCmd.Flags().StringVar(&config.OpenserpURL, "openserp-url", config.OpenserpURL, "use an existing OpenSERP instance instead of on-demand startup")
	rootCmd.Flags().BoolVar(&config.OpenserpOnDemand, "openserp-on-demand", config.OpenserpOnDemand, "start a local OpenSERP only when selected by the search (Unix)")
	rootCmd.Flags().StringSliceVar(&config.OpenserpEngines, "openserp-engines", config.OpenserpEngines, "OpenSERP engines to query (default google)")
	rootCmd.Flags().StringSliceVar(&config.SearxngURLs, "searxng-urls", config.SearxngURLs, "Additional SearXNG instance URLs for failover")
	rootCmd.Flags().StringVar(&config.SearxngStrategy, "searxng-strategy", config.SearxngStrategy, "SearXNG instance strategy (ordered, parallel-fastest)")
	rootCmd.Flags().StringSliceVar(&searchOpts.Categories, "categories", nil, fmt.Sprintf("list of categories to search in: %s", strings.Join(searxngCategories, ", ")))
	rootCmd.Flags().BoolVar(&searchOpts.JSON, "json", false, "output search results in JSON format")
	rootCmd.Flags().BoolVarP(&searchOpts.Clean, "clean", "c", false, "omit empty and null values in JSON output")
	rootCmd.Flags().StringSliceVarP(&searchOpts.SearxngEngines, "engines", "e", nil, "list of SearXNG engines to use for search")
	rootCmd.Flags().StringVar(&searchOpts.ExplicitEngine, "engine", "", fmt.Sprintf("search backend to use (%s)", validEngineNames()))
	rootCmd.Flags().BoolVarP(&searchOpts.Expand, "expand", "x", config.Expand, "show complete URL in search results (URLs are shown by default)")
	rootCmd.Flags().BoolVarP(&searchOpts.First, "first", "j", false, "open the first result in web browser and exit")
	rootCmd.Flags().StringVar(&config.HTTPMethod, "http-method", config.HTTPMethod, "HTTP method to use for search requests (GET or POST)")
	rootCmd.Flags().Float64Var(&config.Timeout, "timeout", config.Timeout, "HTTP request timeout in seconds")
	rootCmd.Flags().StringVarP(&searchOpts.Language, "language", "l", "", "search results in a specific language")
	rootCmd.Flags().BoolVar(&searchOpts.Lucky, "lucky", false, "opens a random result in web browser and exit")
	rootCmd.Flags().BoolVar(&config.NoVerifySSL, "no-verify-ssl", config.NoVerifySSL, "do not verify SSL certificates")
	rootCmd.Flags().BoolVar(&config.NoColor, "nocolor", config.NoColor, "disable colored output")
	rootCmd.Flags().BoolVar(&config.NoUserAgent, "noua", config.NoUserAgent, "disable user agent")
	rootCmd.Flags().IntVarP(&config.ResultCount, "num", "n", config.ResultCount, "show N results per page")
	rootCmd.Flags().StringVar(&searchOpts.SafeSearch, "safe-search", config.SafeSearch, "filter results for safe search (none, moderate, strict)")
	rootCmd.Flags().StringVarP(&searchOpts.Site, "site", "w", "", "search sites using site: operator")
	rootCmd.Flags().StringVarP(&searchOpts.TimeRange, "time-range", "r", "", "search results within a specific time range (day, week, month, year)")
	rootCmd.Flags().BoolVar(&searchOpts.Unsafe, "unsafe", false, "allow unsafe search results")
	rootCmd.Flags().BoolVar(&config.Debug, "debug", config.Debug, "show debug output")
	rootCmd.Flags().BoolVarP(&searchOpts.HTMLOnly, "html", "H", false, "fetch and output raw HTML with anti-bot detection")
	rootCmd.Flags().BoolVarP(&searchOpts.LinksOnly, "links-only", "L", false, "output only URLs, one per line")
	rootCmd.Flags().BoolVarP(&searchOpts.TextOnly, "text", "T", false, "fetch pages and convert to clean markdown (uses readability)")
	rootCmd.Flags().StringVarP(&searchOpts.OutputFile, "output", "o", "", "save output to file")
	rootCmd.Flags().BoolVar(&searchOpts.Top, "top", false, "show only the top result")

	// Batch mode: N queries run concurrently in one invocation.
	rootCmd.Flags().StringVar(&searchOpts.QueriesFile, "queries", "", "batch input file with one query per line, JSON array, or {\"queries\":[...]}; \"-\" reads stdin")
	rootCmd.Flags().BoolVar(&searchOpts.Batch, "batch", false, "treat positional args or stdin lines as one query each (parallel)")
	rootCmd.Flags().IntVar(&config.BatchParallelism, "parallel", config.BatchParallelism, "number of queries to run concurrently in batch mode")

	// Interactive mode (non-interactive is now the default)
	rootCmd.Flags().BoolVarP(&searchOpts.Interactive, "interactive", "i", false, "enter interactive mode after displaying results")
	// Keep -p/--np as hidden deprecated alias for backward compatibility
	rootCmd.Flags().BoolVarP(&searchOpts.NoPrompt, "np", "p", false, "just search and exit, do not prompt (deprecated: now the default)")
	rootCmd.Flags().MarkDeprecated("np", "non-interactive is now the default; use -i/--interactive for interactive mode")
	rootCmd.Flags().MarkShorthandDeprecated("np", "non-interactive is now the default; use -i/--interactive for interactive mode")

	// Category shortcuts
	var files, music, news, social, videos, images bool
	rootCmd.Flags().BoolVarP(&images, "images", "I", false, "search images (SearXNG or OpenSERP); -L emits image asset URLs")
	rootCmd.Flags().BoolVarP(&files, "files", "F", false, "show results from files section")
	rootCmd.Flags().BoolVarP(&music, "music", "M", false, "show results from music section")
	rootCmd.Flags().BoolVarP(&news, "news", "N", false, "show results from news section")
	rootCmd.Flags().BoolVarP(&social, "social", "S", false, "show results from social media section")
	rootCmd.Flags().BoolVarP(&videos, "videos", "V", false, "show results from videos section")
	for _, flag := range []string{"categories", "files", "music", "news", "social", "videos"} {
		rootCmd.MarkFlagsMutuallyExclusive("images", flag)
	}

	// History subcommand
	historyCmd := &cobra.Command{
		Use:   "history",
		Short: "Show search history",
		Run: func(cmd *cobra.Command, args []string) {
			limit, _ := cmd.Flags().GetInt("limit")
			if err := printHistory(limit); err != nil {
				fmt.Fprintf(os.Stderr, "Error: %v\n", err)
				os.Exit(1)
			}
		},
	}
	historyCmd.Flags().IntP("limit", "n", 20, "number of history entries to show")

	historyClearCmd := &cobra.Command{
		Use:   "clear",
		Short: "Clear search history",
		Run: func(cmd *cobra.Command, args []string) {
			if err := clearHistory(); err != nil {
				fmt.Fprintf(os.Stderr, "Error: %v\n", err)
				os.Exit(1)
			}
		},
	}
	historyCmd.AddCommand(historyClearCmd)

	// Completion subcommand
	completionCmd := &cobra.Command{
		Use:   "completion [bash|zsh|fish|powershell]",
		Short: "Generate shell completion scripts",
		Long: `Generate shell completion scripts for sx.

To load completions:

Bash:
  $ source <(sx completion bash)
  # To load completions for each session, execute once:
  # Linux:
  $ sx completion bash > /etc/bash_completion.d/sx
  # macOS:
  $ sx completion bash > $(brew --prefix)/etc/bash_completion.d/sx

Zsh:
  $ source <(sx completion zsh)
  # To load completions for each session, execute once:
  $ sx completion zsh > "${fpath[1]}/_sx"

Fish:
  $ sx completion fish | source
  # To load completions for each session, execute once:
  $ sx completion fish > ~/.config/fish/completions/sx.fish

PowerShell:
  PS> sx completion powershell | Out-String | Invoke-Expression
`,
		DisableFlagsInUseLine: true,
		ValidArgs:             []string{"bash", "zsh", "fish", "powershell"},
		Args:                  cobra.MatchAll(cobra.ExactArgs(1), cobra.OnlyValidArgs),
		Run: func(cmd *cobra.Command, args []string) {
			switch args[0] {
			case "bash":
				rootCmd.GenBashCompletion(os.Stdout)
			case "zsh":
				rootCmd.GenZshCompletion(os.Stdout)
			case "fish":
				rootCmd.GenFishCompletion(os.Stdout, true)
			case "powershell":
				rootCmd.GenPowerShellCompletionWithDesc(os.Stdout)
			}
		},
	}

	rootCmd.AddCommand(historyCmd)
	rootCmd.AddCommand(completionCmd)
	rootCmd.AddCommand(newSetupCmd())

	if err := rootCmd.Execute(); err != nil {
		os.Exit(1)
	}
}
