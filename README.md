# sx

Multi-engine web search from the command line

`sx` is a CLI tool for searching the web from your terminal. It supports
multiple search backends -- [SearXNG](https://github.com/searxng/searxng)
(self-hosted), keyless Brave Search and Bing (built-in HTML scrapers, no
account needed), [Exa](https://exa.ai/), [Jina](https://jina.ai/),
[Brave Search API](https://api.search.brave.com/) and
[Tavily](https://tavily.com/) -- with automatic fallback when the primary
engine is unreachable or returns no results. Searches work out of the box
with zero configuration and no API keys.

This is a Go port of the original Python [searxngr](https://github.com/scross01/searxngr) project, extended with multi-engine support.

## Key Features

- **Multiple search backends** - SearXNG, Exa, Jina, Brave Search, Tavily with automatic fallback
- **Keyless fallback engines** - built-in `brave-web` and `bing` scrapers keep searches working with no API keys and no SearXNG instance
- **Multi-instance SearXNG failover** - ordered or parallel-fastest strategy
- **OpenSERP backend** - opt-in keyless fallback, with on-demand startup or an existing server
- **Terminal-based interface** with colorized output
- **Non-interactive by default** for scripting; `-i` for interactive mode
- **Search engine selection** (bing, duckduckgo, google, etc. via SearXNG)
- Support for **search categories** (general, news, images, videos, science, etc.)
- **Safe search filtering** (none, moderate, strict)
- **Time-range filtering** (day, week, month, year)
- **JSON output** for scripting
- **Batch mode** - bounded parallel queries with results emitted in input order
- **Built-in content extraction** - fetch and convert results to clean markdown
- **Anti-bot detection** - rotating user agents, realistic headers, random delays
- **Query history** - searchable history with `sx history`
- **Shell completions** - bash, zsh, fish, powershell
- **Cross-platform** (macOS, Linux, Windows)

## Installation

```shell
go install github.com/byteowlz/sx@latest
```

The root Go module uses `v1.x` tags; GitHub binary releases use `v2.x` tags.

Or build from source:

```shell
git clone https://github.com/byteowlz/sx.git
cd sx
go build -o sx .
```

## Configuration

Config is stored at `$XDG_CONFIG_HOME/sx/config.toml` (typically `~/.config/sx/config.toml`).
Created automatically on first run.

### Example config.toml

```toml
# sx configuration file

# Primary search engine (searxng, bing, brave-web, brave, tavily, exa, jina)
engine = "searxng"

# Fallback engines tried in order if primary fails or returns no results.
# Default: ["brave-web", "bing"] (keyless, no configuration needed)
fallback_engines = ["brave-web", "bing", "tavily", "exa", "jina"]

# SearXNG instance settings
searxng_url = "https://searxng.example.com"
searxng_urls = ["https://searxng-backup-1.example.com", "https://searxng-backup-2.example.com"]
searxng_strategy = "ordered" # ordered or parallel-fastest

# OpenSERP (optional, opt-in): self-hosted SERP API for --engine openserp
openserp_url = "http://127.0.0.1:7000"
openserp_engines = ["google"]
# searxng_username = ""
# searxng_password = ""

# General settings
result_count = 10
safe_search = "strict"
http_method = "GET"
timeout = 30.0
expand = false
no_verify_ssl = false
no_user_agent = false
no_color = false
debug = false

# Output defaults
# default_output = ""       # "interactive" to default to interactive mode
history_enabled = true
max_history = 100

# Brave Search API (https://api.search.brave.com/)
# Free tier: 2,000 requests/month
[engines_brave]
api_key = ""  # or set BRAVE_API_KEY env var

# Tavily Search API (https://tavily.com/)
# Free tier: 1,000 credits/month
[engines_tavily]
api_key = ""                  # or set TAVILY_API_KEY env var
search_depth = "basic"        # basic (1 credit) or advanced (2 credits)
include_raw_content = false   # return full page content with results
include_answer = false        # return a direct answer

# Exa Search (API + MCP)
[engines_exa]
mode = "auto"                # auto, api, mcp
api_key = ""                 # or set EXA_API_KEY env var
mcp_url = ""                 # optional MCP HTTP endpoint
mcp_tool = "exa-web-search"  # MCP tool name
num_results = 10

# Jina Search
[engines_jina]
api_key = ""                 # or set JINA_API_KEY env var
allow_keyless = true
base_url = "https://s.jina.ai"
```

### API Keys via Environment Variables

```shell
export BRAVE_API_KEY="your-brave-key"
export TAVILY_API_KEY="tvly-your-tavily-key"
export EXA_API_KEY="your-exa-key"
export JINA_API_KEY="your-jina-key"
```

## Usage

### Basic Search

```shell
sx "why is the sky blue"
sx "golang tutorials" -n 5
```

### Select Search Engine

```shell
# Use a specific backend
sx "query" --engine exa
sx "query" --engine openserp   # self-hosted OpenSERP (Google via browser rendering)
sx "query" --engine jina
sx "query" --engine brave
sx "query" --engine tavily

# Default: uses primary engine with automatic fallback
sx "query"
```

### Image Search

```shell
sx "red panda wildlife" --images -n 10 --json --clean
sx "red panda wildlife" --images -e "bing images" -L
sx --batch "forest landscape" "mountain lake" --images --json
sx "red panda wildlife" --images --engine openserp \
  --openserp-engines bing,duckduckgo --safe-search none --json
```

`--images` (`-I`) and `--categories images` use image-capable backends only:
SearXNG and OpenSERP. Web-only fallbacks are skipped; an explicitly selected
unsupported backend fails rather than returning web results.

For Oqto/agent consumers, `url` is the source page, `img_src` is the image
asset URL, and `thumbnail_src`, `width`, `height`, and `resolution` are
included when supplied. Providers may return proxy assets or omit dimensions.
`-L` emits `img_src`, not source pages or the separate thumbnail field. Searches
do not download images, verify availability, or establish reuse rights.

SearXNG forwards safe-search policy. OpenSERP's image API has no safe-search
control, so `strict`/`moderate` fail explicitly; using it requires
`--safe-search none`. CAPTCHA/rate-limit errors remain failures. Image queries
cannot mix categories or use `--text`/`--html`.

### Output Links for Piping

```shell
# Get URLs only (one per line)
sx "golang testing" -L -n 5

# Pipe to other tools
sx "rust tutorials" -L -n 3 | xargs open
```

### Fetch and Convert Pages to Markdown

```shell
# Top result as markdown
sx "golang channels tutorial" --text --top

# Multiple results saved to file
sx "rust ownership" --text -n 3 -o results.md
```

### Pipelines with scrpr

`sx` pairs with [scrpr](https://github.com/byteowlz/scrpr) for content extraction:

```shell
# Search + extract content
sx "query" -L -n 5 | scrpr --format markdown

# Save to directory
sx "query" -L -n 5 | scrpr --format markdown -o articles/

# Use Jina Reader for JS-heavy sites
sx "query" -L -n 5 | scrpr -B jina --format markdown

# With rate limiting
sx "query" -L -n 10 | scrpr --delay 0.5 --continue-on-error
```

### Setup an Optional Backend (OpenSERP)

`sx setup openserp` installs the OpenSERP binary (prebuilt GitHub release,
sha256-verified against the published digest) into `~/.local/bin`, checks for a
usable Chrome/Chromium (required; never installed for you), probes the server,
and prints exactly what is missing. `--check` reports without installing,
`--json` emits a machine-readable readiness report for agents, and
`--write-config` fills `openserp_url` in your config when unset.

```shell
sx setup openserp              # install + readiness report
sx setup openserp --check --json
sx setup openserp --write-config --release v0.8.15
```

To keep SearXNG primary and start OpenSERP only as a fallback, set these
top-level keys in `$XDG_CONFIG_HOME/sx/config.toml` (or `~/.config/sx/config.toml`):

```toml
engine = "searxng"
fallback_engines = ["openserp", "brave-web", "bing"]
openserp_on_demand = true
```

`sx` starts OpenSERP only if a search reaches it, for example when SearXNG
fails or returns no first-page results. All queries in one invocation share a
loopback server; `sx` stops it on exit or Ctrl-C. No daemon or API key is needed.
On-demand mode requires Unix, Chrome/Chromium, and a compatible OpenSERP binary
(tested with v0.8.15). Startup waits at most five seconds, or less if `--timeout`
is lower. Google is the default; set `openserp_engines` to choose others.
Results depend on upstream availability.

```shell
sx --engine openserp --openserp-on-demand --json -n 3 "Go net/http documentation"
```

For an existing service, leave `openserp_on_demand = false` and set `openserp_url`,
or pass `--openserp-url` to override on-demand mode for one invocation. Setup
only installs and checks dependencies; it never starts a server or enables the fallback.

### Batch Mode (Parallel Queries)

Agents need several searches at once. Batch mode runs them concurrently in one
invocation and emits results in input order, so output stays deterministic:

```shell
# One query per line in a file
sx --queries queries.txt -n 5 --json

# JSON input: {"queries":[...]} or a bare array, strings or {"query":"..."} objects
echo '{"queries":["rust tokio internals","postgres 18 release notes"]}' | sx --queries - --json

# Positional args as separate queries
sx --batch "rust tokio internals" "postgres 18 release notes" -n 3 -L

# Tune concurrency (default 4, config batch_parallelism)
sx --queries queries.txt --parallel 8 --json
```

JSON output for a batch is one envelope:

```json
{"queries":[{"query":"...","engine":"searxng","results":[...]}, ...]}
```

`--output` writes that whole envelope. A failing query carries
`stage:"failed"` and its backend error in `error`, while an empty-but-successful
query carries no error-only `results:[]`, so a consumer can tell backend
refusal from a genuinely result-less query. Duplicate queries within one batch
call the backend once and share the result.

Batch mode cannot be combined with `--text`, `--html`, or `--interactive`.

### Other Options

```shell
# Categories
sx "query" -N              # news
sx "query" -V              # videos
sx "query" -S              # social media
sx "query" -F              # files

# Filtering
sx "query" -r week         # time range: day, week, month, year
sx "query" -w example.com  # site-specific search
sx "query" --safe-search none

# Output formats
sx "query" --json          # JSON output
sx "query" --json -c       # Clean JSON (no null fields)
sx "query" -H              # Raw HTML with anti-bot headers

# Interactive mode
sx "query" -i

# History
sx history
sx history clear
sx history -n 50

# Shell completions
sx completion bash
sx completion zsh
```

### All Flags

```
Flags:
      --categories strings   search categories (general, news, videos, images, music, etc.)
      --clean                omit empty/null values in JSON output
      --debug                show debug output
  -e, --engines strings      SearXNG engines to use
      --engine string        search backend (searxng, brave, tavily, exa, jina)
  -x, --expand               show full URLs in results (URLs are shown by default)
  -F, --files                files category shortcut
  -j, --first                open first result in browser
  -h, --help                 help for sx
  -H, --html                 fetch raw HTML with anti-bot headers
      --http-method string   GET or POST for SearXNG (default "GET")
  -I, --images               image search (SearXNG/OpenSERP); -L emits image assets
  -i, --interactive          enter interactive mode after results
      --json                 JSON output
  -l, --language string      search language
  -L, --links-only           output URLs only, one per line
      --lucky                open random result in browser
  -M, --music                music category shortcut
  -N, --news                 news category shortcut
      --no-verify-ssl        skip SSL verification
      --nocolor              disable colors
      --openserp-engines strings   OpenSERP engines (default google)
      --openserp-on-demand       Start local OpenSERP only when selected (Unix)
      --openserp-url string       Use an existing server instead of on-demand startup
      --noua                 disable user agent
      --batch                treat args or stdin lines as one query each (parallel)
  -n, --num int              results per query (default 10; 0 = all)
      --parallel int         queries run concurrently in batch mode (default 4)
      --queries string       batch input file; JSON {"queries":[...]}, JSON array, one per line, or "-" for stdin
  -o, --output string        save output to file
      --safe-search string      none, moderate, strict (default "strict")
      --searxng-strategy string SearXNG instance strategy (ordered, parallel-fastest)
      --searxng-url string      Primary SearXNG instance URL
      --searxng-urls strings    Additional SearXNG instance URLs for failover
  -w, --site string             search within a specific site
  -S, --social               social media category shortcut
  -T, --text                 fetch pages and convert to markdown
  -r, --time-range string    day, week, month, year
      --timeout float        request timeout in seconds (default 30)
      --top                  show only top result
      --unsafe               disable safe search
  -v, --version              version
  -V, --videos               videos category shortcut
```

## Search Backend Comparison

| Backend | Auth | Free Tier | Best For |
|---------|------|-----------|----------|
| **SearXNG** | None (self-hosted) | Unlimited | Privacy, full control |
| **openserp** | OpenSERP + Chrome, no API key | Upstream-dependent | Opt-in on-demand or existing service |
| **brave-web** | None (HTML scraper) | Best-effort | Keyless fallback, works out of the box |
| **bing** | None (HTML scraper) | Best-effort | Keyless fallback; rejects Bing's bot-decoy result pages |
| **Exa** | API key or MCP | Varies by plan/MCP setup | Research-focused search, MCP workflows |
| **Jina** | API key (keyless access was discontinued upstream) | -- | LLM-oriented content |
| **Brave** | API key | 2,000 req/month | Official API, quick setup |
| **Tavily** | API key | 1,000 credits/month | LLM workflows, rich content |

## Troubleshooting

**Error: all backends failed**
Check your primary engine URL and API keys. Use `--debug` for details.

**Error: no results, upstream engines unresponsive**
Your SearXNG instance is reachable, but its upstream engines are rate limiting or
blocking it (e.g. `Suspended: too many requests`, `Suspended: CAPTCHA`). sx treats
this as a failure and tries the next `searxng_urls` instance and then your
`fallback_engines`. To reduce it, enable more upstream engines in SearXNG's
`settings.yml` or add additional SearXNG instances to `searxng_urls`.

**Error: HTTP 429 Too Many Requests**
SearXNG rate limiting. Update server limiter settings or use a fallback engine.

**Error: failed to parse JSON response**
Enable JSON format in SearXNG's `settings.yml`:
```yaml
search:
  formats:
    - html
    - json
```

## Development

```shell
just verify                     # formatting, vet, tests, race tests, build
just test-images                # offline image-search contracts
just build-release vX.Y.Z        # local build with a version string
```

- `main.go`: executable entrypoint; `go install github.com/byteowlz/sx@latest` stays valid.
- `internal/cli/`: commands, search execution, rendering/output, extraction,
  configuration/history, and optional-backend setup. Tests live beside their implementation.
- `backends/`: public backend adapters and fallback routing.
- `examples/`: config example and JSON schema.

Releases use `byt.release.toml` and the shared tag-triggered workflow.
`just release-dry vX.Y.Z` previews it; `just release vX.Y.Z` publishes and
requires explicit authorization. `just update-schema` (also available through
`scripts/copy_config_schema.sh`) only copies the schema; it never commits or
pushes another repository.

## Dependencies

- [cobra](https://github.com/spf13/cobra) - CLI framework
- [toml](https://github.com/BurntSushi/toml) - Configuration
- [color](https://github.com/fatih/color) - Terminal colors
- [go-readability](https://github.com/go-shiori/go-readability) - Content extraction
- [html-to-markdown](https://github.com/JohannesKaufmann/html-to-markdown) - HTML to Markdown
