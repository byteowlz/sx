package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/BurntSushi/toml"
)

type Config struct {
	Schema          string   `toml:"$schema,omitempty"`
	SearxngURL      string   `toml:"searxng_url"`
	SearxngURLs     []string `toml:"searxng_urls,omitempty"`
	SearxngStrategy string   `toml:"searxng_strategy,omitempty"`
	SearxngUsername string   `toml:"searxng_username,omitempty"`
	SearxngPassword string   `toml:"searxng_password,omitempty"`
	ResultCount     int      `toml:"result_count"`
	Categories      []string `toml:"categories,omitempty"`
	SafeSearch      string   `toml:"safe_search"`
	Engines         []string `toml:"engines,omitempty"`
	Expand          bool     `toml:"expand"`
	Language        string   `toml:"language,omitempty"`
	HTTPMethod      string   `toml:"http_method"`
	Timeout         float64  `toml:"timeout"`
	NoVerifySSL     bool     `toml:"no_verify_ssl"`
	NoUserAgent     bool     `toml:"no_user_agent"`
	NoColor         bool     `toml:"no_color"`
	URLHandler      string   `toml:"url_handler,omitempty"`
	Debug           bool     `toml:"debug"`
	DefaultOutput   string   `toml:"default_output,omitempty"`
	HistoryEnabled  bool     `toml:"history_enabled"`
	MaxHistory      int      `toml:"max_history"`

	// Batch mode (parallel queries in one invocation)
	BatchParallelism int `toml:"batch_parallelism"`

	// OpenSERP: self-hosted browser-rendered SERP API (opt-in infrastructure)
	OpenserpURL     string   `toml:"openserp_url,omitempty"`
	OpenserpEngines []string `toml:"openserp_engines,omitempty"`

	// Multi-engine support
	Engine          string       `toml:"engine"`
	FallbackEngines []string     `toml:"fallback_engines,omitempty"`
	EnginesBrave    BraveConfig  `toml:"engines_brave"`
	EnginesTavily   TavilyConfig `toml:"engines_tavily"`
	EnginesExa      ExaConfig    `toml:"engines_exa"`
	EnginesJina     JinaConfig   `toml:"engines_jina"`
}

// BraveConfig holds Brave Search API configuration
type BraveConfig struct {
	APIKey string `toml:"api_key,omitempty"`
}

// TavilyConfig holds Tavily Search API configuration
type TavilyConfig struct {
	APIKey            string `toml:"api_key,omitempty"`
	SearchDepth       string `toml:"search_depth,omitempty"`
	IncludeRawContent bool   `toml:"include_raw_content,omitempty"`
	IncludeAnswer     bool   `toml:"include_answer,omitempty"`
}

// ExaConfig holds Exa backend config for API and MCP modes.
type ExaConfig struct {
	Mode       string `toml:"mode,omitempty"` // auto | api | mcp
	APIKey     string `toml:"api_key,omitempty"`
	MCPURL     string `toml:"mcp_url,omitempty"`
	MCPTool    string `toml:"mcp_tool,omitempty"`
	NumResults int    `toml:"num_results,omitempty"`
}

// JinaConfig holds Jina backend config.
type JinaConfig struct {
	APIKey       string `toml:"api_key,omitempty"`
	AllowKeyless bool   `toml:"allow_keyless"`
	BaseURL      string `toml:"base_url,omitempty"`
}

const (
	defaultSearxngURL      = "https://searxng.example.com"
	defaultSearxngStrategy = "ordered"
	defaultResultCount     = 10
	defaultSafeSearch      = "strict"
	defaultHTTPMethod      = "GET"
	defaultTimeout         = 30.0
	defaultExpand          = false
	defaultNoVerifySSL     = false
	defaultNoUserAgent     = false
	defaultNoColor         = false
	defaultDebug           = false
	defaultDefaultOutput   = ""
	defaultHistoryEnabled  = true
	defaultMaxHistory      = 100
	defaultBatchParallel   = 4
)

var defaultURLHandlers = map[string]string{
	"darwin":  "open",
	"linux":   "xdg-open",
	"windows": "explorer",
}

func getConfigDir() string {
	return appDir(baseConfig)
}

// fallbackConfig returns the loaded config, or the default config when none
// has loaded yet. Renderers and helpers read config through this so they never
// dereference nil (tests run before main, embedders may skip config load).
func fallbackConfig() *Config {
	if config != nil {
		return config
	}
	return getDefaultConfig()
}

func getDefaultConfig() *Config {
	return &Config{
		SearxngURL:       "",
		SearxngStrategy:  defaultSearxngStrategy,
		ResultCount:      defaultResultCount,
		SafeSearch:       defaultSafeSearch,
		Expand:           defaultExpand,
		HTTPMethod:       defaultHTTPMethod,
		Timeout:          defaultTimeout,
		NoVerifySSL:      defaultNoVerifySSL,
		NoUserAgent:      defaultNoUserAgent,
		NoColor:          defaultNoColor,
		Debug:            defaultDebug,
		DefaultOutput:    defaultDefaultOutput,
		HistoryEnabled:   defaultHistoryEnabled,
		MaxHistory:       defaultMaxHistory,
		BatchParallelism: defaultBatchParallel,
		OpenserpEngines:  []string{"google"},
		Engine:           "searxng",
		// Keyless engines: searches keep working with zero configuration.
		// brave-web first: Bing serves decoy results to bot-classified
		// clients, while Brave's HTML results have proven trustworthy.
		// Overridden by any fallback_engines value in the config file.
		FallbackEngines: []string{"brave-web", "bing"},
		EnginesTavily: TavilyConfig{
			SearchDepth: "basic",
		},
		EnginesExa: ExaConfig{
			Mode:       "auto",
			MCPTool:    "exa-web-search",
			NumResults: 10,
		},
		EnginesJina: JinaConfig{
			AllowKeyless: true,
			BaseURL:      "https://s.jina.ai",
		},
	}
}

func loadConfig() (*Config, error) {
	configDir := getConfigDir()
	configFile := filepath.Join(configDir, "config.toml")

	config := getDefaultConfig()

	// If config file exists, load it
	if _, err := os.Stat(configFile); err == nil {
		if _, err := toml.DecodeFile(configFile, config); err != nil {
			return nil, fmt.Errorf("failed to load config: %v", err)
		}
	}

	config.SearxngURLs = deduplicateStrings(config.SearxngURLs)
	if config.SearxngStrategy == "" {
		config.SearxngStrategy = defaultSearxngStrategy
	}
	if config.EnginesExa.Mode == "" {
		config.EnginesExa.Mode = "auto"
	}
	if config.EnginesExa.MCPTool == "" {
		config.EnginesExa.MCPTool = "exa-web-search"
	}
	if config.EnginesExa.NumResults <= 0 {
		config.EnginesExa.NumResults = 10
	}
	if config.EnginesJina.BaseURL == "" {
		config.EnginesJina.BaseURL = "https://s.jina.ai"
	}

	return config, nil
}

func ensureConfig() error {
	configDir := getConfigDir()
	configFile := filepath.Join(configDir, "config.toml")

	// If config file doesn't exist, create it
	if _, err := os.Stat(configFile); os.IsNotExist(err) {
		return createConfigFile(configDir, configFile)
	}

	return nil
}

func deduplicateStrings(values []string) []string {
	seen := make(map[string]struct{}, len(values))
	out := make([]string, 0, len(values))
	for _, value := range values {
		trimmed := strings.TrimSpace(value)
		if trimmed == "" {
			continue
		}
		if _, ok := seen[trimmed]; ok {
			continue
		}
		seen[trimmed] = struct{}{}
		out = append(out, trimmed)
	}
	return out
}

func hasSearxngConfigured(config *Config) bool {
	if strings.TrimSpace(config.SearxngURL) != "" {
		return true
	}
	for _, u := range config.SearxngURLs {
		if strings.TrimSpace(u) != "" {
			return true
		}
	}
	return false
}

func createConfigFile(configDir, configFile string) error {
	// Create config directory if it doesn't exist
	if err := os.MkdirAll(configDir, 0755); err != nil {
		return err
	}

	// Prompt for SearXNG URL
	fmt.Printf("Enter your SearXNG instance URL [%s]: ", defaultSearxngURL)
	var searxngURL string
	fmt.Scanln(&searxngURL)
	if strings.TrimSpace(searxngURL) == "" {
		searxngURL = defaultSearxngURL
	}

	// Create default config
	config := &Config{
		SearxngURL:      searxngURL,
		SearxngStrategy: defaultSearxngStrategy,
		ResultCount:     defaultResultCount,
		SafeSearch:      defaultSafeSearch,
		Expand:          defaultExpand,
		HTTPMethod:      defaultHTTPMethod,
		Timeout:         defaultTimeout,
		NoVerifySSL:     defaultNoVerifySSL,
		NoUserAgent:     defaultNoUserAgent,
		NoColor:         defaultNoColor,
		Debug:           defaultDebug,
	}

	// Write config to file
	file, err := os.Create(configFile)
	if err != nil {
		return err
	}
	defer file.Close()

	// Write schema reference and header
	_, err = file.WriteString(`#:schema https://raw.githubusercontent.com/byteowlz/schemas/refs/heads/main/sx/sx.config.schema.json

# sx configuration file
`)
	if err != nil {
		return err
	}

	encoder := toml.NewEncoder(file)
	if err := encoder.Encode(config); err != nil {
		return err
	}

	fmt.Printf("Created config file: %s\n", configFile)
	return nil
}
