# sx

Multi-engine web search CLI (SearXNG, keyless Brave/Bing scrapers, Exa, Jina,
Brave API, Tavily) with automatic fallback, batch mode, and agent-friendly
JSON output.

## Layout

- `main.go`: thin executable entrypoint; retains `main.version` for ldflags.
- `internal/cli/command.go`: Cobra registration; `search_command.go` executes searches.
- `internal/cli/render.go` / `output.go`: shared result rendering and serialization;
  `batch_output.go` adds the batch envelope/listing. No stdout or global color swapping.
- `internal/cli/extract.go`: fetching HTML and extracting Markdown.
- `internal/cli/setup*.go`: setup orchestration, installer, probes and config writes.
- `internal/cli/openserp_managed.go`: optional per-invocation process lifecycle.
  Start only when selected, use a loopback ephemeral port reported by the child,
  and never start or stop an external service.
- Other `internal/cli/` files own options, batch execution, configuration and history.
  Tests sit beside their implementation and exercise production output, not copied renderers.
- `backends/`: existing public search backend package; keep its import path stable.
- `examples/`: configuration example and schema.

## Commands

Use `just`:

- `just check` - go vet
- `just test` / `just test-race` - fixture tests and concurrency checks
- `just verify` - formatting, vet, both test modes and build
- `just fmt-check` - gofmt gate; must pass before commit
- `just build` / `just install`
- `just update-schema` - copy examples/config.schema.json to the byteowlz/schemas repo, commit there separately

Releases go through the shared byt pipeline (ADR-0021), configured by
`byt.release.toml`; GoReleaser is not used. `just release-dry TAG` previews;
`just release TAG` publishes and needs explicit authorization. Root
`main.version` remains injectable via ldflags; `just build-release VERSION`
stamps local builds. Schema copy helpers never commit or push a sibling repo.

Tag binary releases as `v2.x.y` (triggers the shared workflow) and tag the
same commit with an appropriate `v1.x.y` for Go installs. This preserves
the existing root module and `backends` import paths without downgrading
binary and package versions. The Go tag does not trigger artifact publishing.

## Conventions agents must keep

- One page policy lives in `runQueryPages` (search.go); single search and batch
  mode both go through it. CLI implementation paths below are relative to
  `internal/cli/`. `-n N` is exact (truncate overrun), `-n 0` means all.
- Batch mode: results are emitted in input order, duplicates coalesce into one
  backend call, `stage:"failed"` marks backend refusal vs empty results, and a
  wholly failed batch exits 1. One engine selection per invocation (no
  per-query engines). `--text`, `--html`, `--interactive` are single-query only.
- History writes (append + trim) hold the cross-process flock
  (lock_unix.go/lock_nounix.go); never write `$XDG_STATE_HOME/sx/history`
  without it. Trim rewrites via `.tmp` + rename.
- Image queries use the optional `backends.ImageSearchBackend` contract. Never
  fall back to a web-only search for `images`. Keep `url` (source page),
  `img_src` (upstream image asset), `thumbnail_src`, and optional dimensions
  separate. OpenSERP image safe-search is unsupported: reject strict/moderate,
  never silently downgrade. Image search does not imply image reuse rights.
- Backends implement `backends.SearchBackend`; register in
  `initBackendManager` (search.go). Empty page + unresponsive engines must
  surface as `ErrCodeDegraded`, never as silent success.
- The ONLY code path that writes the user's `~/.config/sx/config.toml` is
  `sx setup openserp --write-config`, and it may only fill unset openserp keys,
  inserting before the first `[table]` header (top-level TOML keys after a
  table header parse into that table - observed live). Defaults live in
  config.go and mirror examples/config.toml + examples/config.schema.json
  (keep all three in sync when touching config).
