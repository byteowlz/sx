package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Subprocesses exercise the real main/Cobra path with isolated config/state,
// including exits and stdout framing, without shelling out to live services.
func TestImageCLIHelper(t *testing.T) {
	if os.Getenv("SX_IMAGE_CLI_HELPER") != "1" {
		return
	}
	var args []string
	if err := json.Unmarshal([]byte(os.Getenv("SX_IMAGE_CLI_ARGS")), &args); err != nil {
		t.Fatal(err)
	}
	os.Args = append([]string{"sx"}, args...)
	Run("dev")
}

func runImageCLI(t *testing.T, args ...string) (string, string, error) {
	t.Helper()
	dir := t.TempDir()
	cfg := filepath.Join(dir, "sx")
	if err := os.MkdirAll(cfg, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfg, "config.toml"), []byte("history_enabled = false\nfallback_engines = []\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	encoded, _ := json.Marshal(args)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestImageCLIHelper$")
	cmd.Env = append(os.Environ(), "SX_IMAGE_CLI_HELPER=1", "SX_IMAGE_CLI_ARGS="+string(encoded), "XDG_CONFIG_HOME="+dir, "XDG_STATE_HOME="+dir)
	var stdout, stderr strings.Builder
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	// The Go test subprocess prints PASS after main returns. Strip only that
	// harness trailer; production main itself writes the payload before it.
	return strings.TrimSuffix(stdout.String(), "PASS\n"), stderr.String(), err
}

func TestImageCLIOutputsAndBatch(t *testing.T) {
	fixture := `{"results":[{"title":"Fixture image","url":"https://example.com/page","img_src":"https://img.example.com/full.jpg","thumbnail_src":"https://img.example.com/thumb.jpg","width":1200,"height":800}]}`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("categories") != "images" {
			t.Errorf("CLI did not request images: %s", r.URL.RawQuery)
		}
		fmt.Fprint(w, fixture)
	}))
	defer server.Close()

	for _, batch := range []bool{false, true} {
		for _, clean := range []bool{false, true} {
			args := []string{"--images", "--engine", "searxng", "--searxng-url", server.URL, "--json", "-n", "1", "landscape"}
			if batch {
				args = append(args, "--batch", "mountains")
			}
			if clean {
				args = append(args, "--clean")
			}
			stdout, stderr, err := runImageCLI(t, args...)
			if err != nil {
				t.Fatalf("CLI error %v: %s", err, stderr)
			}
			var entry struct {
				Query   string         `json:"query"`
				Results []SearchResult `json:"results"`
				Queries []struct {
					Query   string         `json:"query"`
					Results []SearchResult `json:"results"`
				} `json:"queries"`
			}
			if err := json.Unmarshal([]byte(stdout), &entry); err != nil {
				t.Fatalf("invalid JSON (batch=%v clean=%v): %s: %v", batch, clean, stdout, err)
			}
			results := entry.Results
			if batch {
				if len(entry.Queries) != 2 || entry.Queries[0].Query != "landscape" || entry.Queries[1].Query != "mountains" {
					t.Fatalf("batch order/count: %s", stdout)
				}
				results = entry.Queries[1].Results
			}
			if len(results) != 1 || results[0].Width != 1200 || results[0].Height != 800 || results[0].ThumbnailSrc == "" || results[0].ImgSrc == results[0].URL || results[0].Category != "images" {
				t.Fatalf("image metadata lost (batch=%v clean=%v): %s", batch, clean, stdout)
			}
		}
	}

	for _, batch := range []bool{false, true} {
		args := []string{"--images", "--engine", "searxng", "--searxng-url", server.URL, "-L", "-n", "1", "landscape"}
		want := "https://img.example.com/full.jpg\n"
		if batch {
			args = append(args, "--batch", "mountains")
			want += want
		}
		stdout, stderr, err := runImageCLI(t, args...)
		if err != nil || stdout != want {
			t.Fatalf("image links must be originals (batch=%v): %q, %s, %v", batch, stdout, stderr, err)
		}
	}
}

func TestImageCLIRejectsUnsupportedModes(t *testing.T) {
	for _, args := range [][]string{
		{"--images", "--engine", "bing", "landscape"},
		{"--images", "--text", "landscape"},
		{"--images", "--news", "landscape"},
		{"--categories", "images,general", "landscape"},
		{"--images", "--engine", "openserp", "--openserp-url", "http://127.0.0.1:9", "--safe-search", "strict", "landscape"},
	} {
		stdout, stderr, err := runImageCLI(t, args...)
		if err == nil || strings.TrimSpace(stdout) != "" || stderr == "" {
			t.Fatalf("unsupported mode must fail without fake results: %v: stdout=%q stderr=%q error=%v", args, stdout, stderr, err)
		}
	}
}

func TestImageOptionsAndResultLinks(t *testing.T) {
	if err := validateImageOptions(SearchOptions{Categories: []string{"images"}, HTMLOnly: true}); err == nil {
		t.Error("image+HTML must fail")
	}
	if err := validateImageOptions(SearchOptions{Categories: []string{"general"}, TextOnly: true}); err != nil {
		t.Fatal(err)
	}
	if got := resultLink(SearchResult{Category: "images", ImgSrc: "original", URL: "page"}); got != "original" {
		t.Fatalf("image link = %q", got)
	}
	if got := resultLink(SearchResult{Category: "general", ImgSrc: "preview", URL: "page"}); got != "page" {
		t.Fatalf("web link changed = %q", got)
	}
}
