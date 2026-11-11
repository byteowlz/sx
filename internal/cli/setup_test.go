package cli

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// fakeOpenserpTGZ builds a real gzipped tarball whose "binary" is a shell
// script answering --version, so the full install path can be exercised.
func fakeOpenserpTGZ(t *testing.T, version string) ([]byte, string) {
	t.Helper()
	payload := "#!/bin/sh\necho " + version + "\n"

	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	if err := tw.WriteHeader(&tar.Header{Name: "pkg/openserp", Typeflag: tar.TypeReg, Mode: 0o755, Size: int64(len(payload))}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write([]byte(payload)); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(buf.Bytes())
	return buf.Bytes(), hex.EncodeToString(sum[:])
}

// fakeGitHub serves the release API and the asset download. digestBad makes
// the reported digest wrong to test tamper rejection.
func fakeGitHub(t *testing.T, tag, version string, digestBad bool) *httptest.Server {
	t.Helper()
	tgz, digest := fakeOpenserpTGZ(t, version)
	if digestBad {
		digest = strings.Repeat("0", 64)
	}
	assetName := fmt.Sprintf("%s-%s-%s-%s.tgz", openserpBinName, runtime.GOOS, runtime.GOARCH, strings.TrimPrefix(tag, "v"))

	mux := http.NewServeMux()
	mux.HandleFunc("/repos/karust/openserp/releases/latest", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(githubRelease{
			TagName: tag,
			Assets: []githubAsset{{
				Name:               assetName,
				Digest:             "sha256:" + digest,
				BrowserDownloadURL: "http://" + r.Host + "/asset",
			}},
		})
	})
	mux.HandleFunc("/asset", func(w http.ResponseWriter, r *http.Request) {
		w.Write(tgz)
	})

	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	return server
}

// setupTestEnv isolates PATH/config/home and points the installer at the fake
// API. Returns the bin dir the installer was told to use.
func setupTestEnv(t *testing.T, server *httptest.Server) string {
	t.Helper()
	prevAPIBase := githubAPIBase
	prevConfig := config
	t.Cleanup(func() {
		githubAPIBase = prevAPIBase
		config = prevConfig
	})
	githubAPIBase = server.URL

	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	// Empty PATH: nothing found, nothing shadows; findBrowser must miss.
	t.Setenv("PATH", dir)

	cfg := fallbackConfig()
	cfg.OpenserpURL = ""
	config = cfg

	return filepath.Join(dir, "bin")
}

func TestSetupInstallsAndReportsReady(t *testing.T) {
	server := fakeGitHub(t, "v0.8.15", "0.8.15", false)
	binDir := setupTestEnv(t, server)

	report := setupOpenserp(setupOptions{BinDir: binDir})

	if !report.Binary.Installed {
		t.Fatalf("binary should be installed: %+v", report)
	}
	if report.Binary.Path != filepath.Join(binDir, openserpBinName) {
		t.Errorf("binary path = %q", report.Binary.Path)
	}
	if report.Binary.Version != "0.8.15" {
		t.Errorf("binary version = %q, want 0.8.15 (reported by the installed script)", report.Binary.Version)
	}
	if report.Binary.Requested != "v0.8.15" {
		t.Errorf("requested = %q, want resolved tag v0.8.15", report.Binary.Requested)
	}
	// Browser detection is host-dependent (macOS app bundle exists regardless
	// of PATH); assert the invariant instead of absence: readiness is exactly
	// binary && browser, and a found browser path must exist and be runnable.
	if browserPath, found := findBrowser(); found || report.Browser.Found {
		_ = browserPath
		// This host has a Chrome somewhere findBrowser can see.
		if !report.Browser.Found {
			t.Errorf("browser exists on host but report missed it: %+v", report.Browser)
		}
		if report.Ready != (report.Binary.Installed && report.Browser.Found) {
			t.Errorf("ready = %v, want binary&&browser = %v && %v",
				report.Ready, report.Binary.Installed, report.Browser.Found)
		}
		if report.Browser.Found && !isExec(report.Browser.Path) {
			t.Errorf("reported browser path not executable: %q", report.Browser.Path)
		}
	} else {
		// Genuinely browserless host: readiness must fail with the reason.
		if report.Ready {
			t.Error("ready must be false without a browser")
		}
		found := false
		for _, s := range report.NextSteps {
			if strings.Contains(s, "Chrome") || strings.Contains(s, "Chromium") {
				found = true
			}
		}
		if !found {
			t.Errorf("next steps must call out the missing browser: %v", report.NextSteps)
		}
	}
	// The binary is executable on disk.
	if info, err := os.Stat(filepath.Join(binDir, openserpBinName)); err != nil || info.Mode()&0o111 == 0 {
		t.Errorf("installed binary not executable: %v", err)
	}
}

func TestSetupDigestMismatchRejectsInstall(t *testing.T) {
	server := fakeGitHub(t, "v0.8.15", "0.8.15", true) // wrong digest
	binDir := setupTestEnv(t, server)

	report := setupOpenserp(setupOptions{BinDir: binDir})

	if report.Binary.Installed {
		t.Error("tampered asset must not be installed")
	}
	installFailed := false
	for _, s := range report.NextSteps {
		if strings.Contains(s, "sha256 mismatch") {
			installFailed = true
		}
	}
	if !installFailed {
		t.Errorf("next steps must report the digest mismatch: %v", report.NextSteps)
	}
	if _, err := os.Stat(filepath.Join(binDir, openserpBinName)); err == nil {
		t.Error("no binary may exist after a rejected install")
	}
}

func TestSetupAlreadyInstalledSkipsDownload(t *testing.T) {
	server := fakeGitHub(t, "v0.8.15", "0.8.15", false)
	binDir := setupTestEnv(t, server)

	// First run installs.
	if r := setupOpenserp(setupOptions{BinDir: binDir}); !r.Binary.Installed {
		t.Fatal("first run should install")
	}

	// Count asset downloads by re-wrapping the handler state: fakeGitHub does
	// not expose a counter, so instead assert the second run kept the binary
	// and did not change its mtime.
	dst := filepath.Join(binDir, openserpBinName)
	before, err := os.Stat(dst)
	if err != nil {
		t.Fatal(err)
	}

	report := setupOpenserp(setupOptions{BinDir: binDir})
	if !report.Binary.Installed || report.Binary.Version != "0.8.15" {
		t.Errorf("second run should keep the install: %+v", report)
	}
	after, err := os.Stat(dst)
	if err != nil {
		t.Fatal(err)
	}
	if !after.ModTime().Equal(before.ModTime()) {
		t.Error("second run rewrote the binary; idempotent installs must skip the download")
	}
}

func TestSetupCheckOnlyNeverInstalls(t *testing.T) {
	server := fakeGitHub(t, "v0.8.15", "0.8.15", false)
	binDir := setupTestEnv(t, server)

	report := setupOpenserp(setupOptions{CheckOnly: true, BinDir: binDir})

	if report.Binary.Installed {
		t.Error("--check must not install")
	}
	if _, err := os.Stat(filepath.Join(binDir, openserpBinName)); err == nil {
		t.Error("--check must not write the binary")
	}
	suggests := false
	for _, s := range report.NextSteps {
		if strings.Contains(s, "sx setup openserp") {
			suggests = true
		}
	}
	if !suggests {
		t.Errorf("--check should suggest the install command: %v", report.NextSteps)
	}
}

func TestSetupJSONShapeNoNulls(t *testing.T) {
	server := fakeGitHub(t, "v0.8.15", "0.8.15", false)
	binDir := setupTestEnv(t, server)

	report := setupOpenserp(setupOptions{CheckOnly: true, BinDir: binDir, ServerURL: "http://127.0.0.1:9"})
	data, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	s := string(data)
	if strings.Contains(s, "null") {
		t.Errorf("report must never serialize null fields: %s", s)
	}
	for _, key := range []string{`"engine"`, `"binary"`, `"browser"`, `"server"`, `"next_steps"`, `"ready"`} {
		if !strings.Contains(s, key) {
			t.Errorf("report missing %s: %s", key, s)
		}
	}
}

func TestWriteOpenserpConfig(t *testing.T) {
	server := fakeGitHub(t, "v0.8.15", "0.8.15", false)
	binDir := setupTestEnv(t, server)
	_ = binDir
	configDir, err := os.Getenv("XDG_CONFIG_HOME"), error(nil)
	_ = configDir

	// No config file yet: --write-config creates one with the key.
	if note := writeOpenserpConfig("http://127.0.0.1:7000"); note == "" {
		t.Error("expected a note when creating config")
	}
	path := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "sx", "config.toml")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `openserp_url = "http://127.0.0.1:7000"`) {
		t.Errorf("config missing key: %s", data)
	}

	// Existing key: never duplicates (in-memory config was updated by the
	// first write, so this is a no-op, not an "already mentions" note).
	if note := writeOpenserpConfig("http://127.0.0.1:7000"); note != "" {
		t.Errorf("second write should be a no-op, got %q", note)
	}

	// The realistic trap: a config ending in a [table] section. The key must
	// land BEFORE the table header, never inside it (observed live: appending
	// put openserp_url inside [engines_tavily] and sx read it as
	// engines_tavily.openserp_url).
	cfgPath := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "sx", "config.toml")
	tableConfig := "# sx configuration file\n\nengine = \"searxng\"\n\n[engines_tavily]\napi_key = \"x\"\n"
	if err := os.WriteFile(cfgPath, []byte(tableConfig), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := fallbackConfig()
	cfg.OpenserpURL = ""
	config = cfg
	if note := writeOpenserpConfig("http://127.0.0.1:7020"); note == "" {
		t.Error("expected a note when inserting into an existing config")
	}
	data3, _ := os.ReadFile(cfgPath)
	text := string(data3)
	keyIdx := strings.Index(text, "openserp_url")
	tableIdx := strings.Index(text, "[engines_tavily]")
	if keyIdx < 0 || tableIdx < 0 || keyIdx > tableIdx {
		t.Fatalf("openserp_url must precede the first table header:\n%s", text)
	}
	if strings.Contains(text[strings.Index(text, "[engines_tavily]"):], "openserp_url") {
		t.Errorf("key leaked into the table section:\n%s", text)
	}
	data2, _ := os.ReadFile(path)
	if got := strings.Count(string(data2), `openserp_url = "`); got != 1 {
		t.Errorf("openserp_url appears %d times, want 1", got)
	}
}

func TestExtractBinaryFromTGZ(t *testing.T) {
	tgz, _ := fakeOpenserpTGZ(t, "0.1")
	got, err := extractBinaryFromTGZ(tgz, openserpBinName)
	if err != nil {
		t.Fatalf("extract: %v", err)
	}
	if !strings.Contains(string(got), "echo 0.1") {
		t.Errorf("extracted payload unexpected: %q", got)
	}

	if _, err := extractBinaryFromTGZ(tgz, "nope"); err == nil {
		t.Error("missing binary should error")
	}
}
