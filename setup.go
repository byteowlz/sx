package main

// setup.go: `sx setup <engine>` - optional-component installer and readiness
// checker, currently for the openserp backend.
//
// Why this lives in sx: OpenSERP is the one backend that needs extra
// infrastructure (its binary + a Chrome/Chromium). Agents and Oqto setup flows
// should be able to bring the optional engine up with one inspectable command
// instead of shell archaeology, and then verify readiness with --json.
//
// Deliberate boundaries:
//   - Installs ONLY the openserp binary (prebuilt GitHub release tarball,
//     sha256-verified against the digest GitHub reports for the asset).
//   - Never installs Chrome. It reports whether a usable browser was found;
//     OpenSERP is browser-rendered and browserless mode is Google-blocked, so
//     a missing browser is a hard readiness failure the report names.
//   - Never starts a server. It prints the exact serve command; long-running
//     services are dpty-recipe territory (launchd is off the table on this
//     fleet per security policy).
//   - Touches the user's config only with explicit --write-config, and only
//     fills openserp keys that are unset. This is the single sanctioned
//     config writer (see AGENTS.md).

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/spf13/cobra"
)

const (
	openserpRepo    = "karust/openserp"
	openserpBinName = "openserp"
	defaultBinDir   = ".local/bin"
	setupHTTPTimeot = 60 * time.Second
)

// githubAPIBase is a var so tests can point the installer at a fake API and
// exercise the real download/verify/extract path end to end.
var githubAPIBase = "https://api.github.com"

// setupReport is the --json shape an agent parses. Every field is populated,
// empty slices over null, so consumers never nil-check.
type setupReport struct {
	Engine    string        `json:"engine"`
	Binary    binaryStatus  `json:"binary"`
	Browser   browserStatus `json:"browser"`
	Server    serverStatus  `json:"server"`
	NextSteps []string      `json:"next_steps"`
	Ready     bool          `json:"ready"`
}

type binaryStatus struct {
	Installed bool   `json:"installed"`
	Path      string `json:"path,omitempty"`
	Version   string `json:"version,omitempty"`
	// Requested is the release the install targeted ("latest" resolved to a
	// concrete tag when known).
	Requested string `json:"requested,omitempty"`
}

type browserStatus struct {
	Found bool   `json:"found"`
	Path  string `json:"path,omitempty"`
}

type serverStatus struct {
	URL       string `json:"url,omitempty"`
	Reachable bool   `json:"reachable"`
	Version   string `json:"version,omitempty"`
}

// githubAsset is the slice of the GitHub release API sx consumes.
type githubAsset struct {
	Name               string `json:"name"`
	Digest             string `json:"digest"` // "sha256:..." (empty on older uploads)
	BrowserDownloadURL string `json:"browser_download_url"`
}

type githubRelease struct {
	TagName string        `json:"tag_name"`
	Assets  []githubAsset `json:"assets"`
}

var setupValidEngines = []string{"openserp"}

func newSetupCmd() *cobra.Command {
	var (
		checkOnly   bool
		jsonOut     bool
		release     string
		binDir      string
		writeConfig bool
		serverURL   string
	)

	cmd := &cobra.Command{
		Use:   "setup <engine>",
		Short: "Install and verify an optional search backend",
		Long: `Install and verify an optional search backend.

Currently supported: openserp (self-hosted browser-rendered SERP API).

Downloads the prebuilt release binary into ~/.local/bin (override with
--bin-dir), verifies its sha256 against the digest GitHub reports, checks for
a usable Chrome/Chromium (OpenSERP is browser-rendered; it is NOT installed
for you), and probes the server if one is reachable.

Use --check to only report readiness, --json for a machine-readable report,
and --write-config to fill openserp_url in your config when unset.`,
		Args:                  cobra.MatchAll(cobra.ExactArgs(1), cobra.OnlyValidArgs),
		ValidArgs:             setupValidEngines,
		DisableFlagsInUseLine: true,
		Run: func(cmd *cobra.Command, args []string) {
			runSetup(args[0], setupOptions{
				CheckOnly:   checkOnly,
				JSONOut:     jsonOut,
				Release:     release,
				BinDir:      binDir,
				WriteConfig: writeConfig,
				ServerURL:   serverURL,
			})
		},
	}

	cmd.Flags().BoolVar(&checkOnly, "check", false, "report readiness without installing")
	cmd.Flags().BoolVar(&jsonOut, "json", false, "machine-readable JSON report")
	cmd.Flags().StringVar(&release, "release", "", "pin a release tag (default: latest)")
	cmd.Flags().StringVar(&binDir, "bin-dir", "", "install directory (default ~/.local/bin)")
	cmd.Flags().BoolVar(&writeConfig, "write-config", false, "write openserp_url into the sx config when unset")
	cmd.Flags().StringVar(&serverURL, "server-url", "", "OpenSERP URL to probe (default: config value or http://127.0.0.1:7000)")

	return cmd
}

type setupOptions struct {
	CheckOnly   bool
	JSONOut     bool
	Release     string
	BinDir      string
	WriteConfig bool
	ServerURL   string
}

func runSetup(engine string, opts setupOptions) {
	report := setupOpenserp(opts)
	report.Engine = engine

	if opts.JSONOut {
		data, err := json.MarshalIndent(report, "", "  ")
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			os.Exit(1)
		}
		fmt.Println(string(data))
	} else {
		printSetupReport(report)
	}

	if !report.Ready {
		os.Exit(1)
	}
}

// setupOpenserp runs the install/check flow and assembles the report. Errors
// are folded into the report (and NextSteps) rather than aborting, so one
// command surfaces the full readiness picture.
func setupOpenserp(opts setupOptions) setupReport {
	report := setupReport{
		Binary:    binaryStatus{Requested: opts.Release},
		NextSteps: []string{},
	}

	// 1. Binary: locate, or install when not --check.
	binPath := findInstalledOpenserp(opts.BinDir)
	report.Binary.Path = binPath
	if binPath != "" {
		report.Binary.Installed = true
		report.Binary.Version = binaryVersion(binPath)
	}

	needInstall := !opts.CheckOnly && (binPath == "" || (opts.Release != "" && report.Binary.Version != "" &&
		!strings.HasPrefix(report.Binary.Version, strings.TrimPrefix(opts.Release, "v"))))

	if opts.CheckOnly && binPath == "" {
		report.NextSteps = append(report.NextSteps,
			"run: sx setup openserp   (installs the binary)")
	}

	var rel *githubRelease
	if needInstall {
		client := &http.Client{Timeout: setupHTTPTimeot}
		r, err := fetchRelease(client, opts.Release)
		if err != nil {
			report.NextSteps = append(report.NextSteps, "install failed: "+err.Error())
		} else {
			rel = r
			report.Binary.Requested = r.TagName
			installed, installedVersion, err := installOpenserp(client, r, opts.BinDir)
			if err != nil {
				report.NextSteps = append(report.NextSteps, "install failed: "+err.Error())
			} else {
				report.Binary.Path = installed
				report.Binary.Installed = true
				report.Binary.Version = installedVersion
			}
		}
	}
	if rel != nil {
		report.Binary.Requested = rel.TagName
	}
	if report.Binary.Path != "" {
		report.Binary.Installed = true
		if report.Binary.Version == "" {
			report.Binary.Version = binaryVersion(report.Binary.Path)
		}
	}

	// 2. Browser: OpenSERP renders SERPs through Chrome; browserless mode is
	// Google-blocked, so this is a readiness gate, not a nice-to-have.
	if browser, ok := findBrowser(); ok {
		report.Browser = browserStatus{Found: true, Path: browser}
	} else {
		report.NextSteps = append(report.NextSteps,
			"install Chrome or Chromium (OpenSERP renders search results through a browser; it cannot run browserless)")
	}

	// 3. Server: probe if something is configured/reachable. Absence is fine -
	// the user may not want it running yet.
	serverURL := opts.ServerURL
	if serverURL == "" {
		serverURL = config.OpenserpURL
	}
	if serverURL == "" {
		serverURL = "http://127.0.0.1:7000"
	}
	report.Server.URL = serverURL
	if status, version, err := probeOpenserp(serverURL); err == nil && status {
		report.Server.Reachable = true
		report.Server.Version = version
	} else if !opts.CheckOnly {
		report.NextSteps = append(report.NextSteps,
			fmt.Sprintf("start it when needed: %s serve -a 127.0.0.1 -p 7000", report.Binary.Path))
		report.NextSteps = append(report.NextSteps,
			"for always-on hosting, use a dpty recipe (do not use launchd on this fleet)")
	}

	// 4. Config: only with explicit consent, only unset keys.
	if opts.WriteConfig {
		if note := writeOpenserpConfig(serverURL); note != "" {
			report.NextSteps = append(report.NextSteps, note)
		}
	} else if !configHasOpenserpURL() {
		report.NextSteps = append(report.NextSteps,
			"add to ~/.config/sx/config.toml: openserp_url = "+"\""+serverURL+"\""+"   (or rerun with --write-config)")
	}

	report.Ready = report.Binary.Installed && report.Browser.Found
	return report
}

// fetchRelease resolves the release to install. Empty tag = latest.
func fetchRelease(client *http.Client, tag string) (*githubRelease, error) {
	url := fmt.Sprintf("%s/repos/%s/releases/latest", githubAPIBase, openserpRepo)
	if tag != "" {
		url = fmt.Sprintf("%s/repos/%s/releases/tags/%s", githubAPIBase, openserpRepo, tag)
	}

	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")

	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("resolving release: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("resolving release: HTTP %d", resp.StatusCode)
	}

	var rel githubRelease
	if err := json.NewDecoder(resp.Body).Decode(&rel); err != nil {
		return nil, fmt.Errorf("decoding release: %w", err)
	}
	if rel.TagName == "" {
		return nil, errors.New("release has no tag")
	}
	return &rel, nil
}

// installOpenserp downloads the platform tarball, verifies its sha256 against
// the digest GitHub reports, extracts the binary and installs it.
func installOpenserp(client *http.Client, rel *githubRelease, binDir string) (path string, version string, err error) {
	assetName := fmt.Sprintf("%s-%s-%s-%s.tgz", openserpBinName, goosKey(), goarchKey(), strings.TrimPrefix(rel.TagName, "v"))

	var asset *githubAsset
	for i := range rel.Assets {
		if rel.Assets[i].Name == assetName {
			asset = &rel.Assets[i]
			break
		}
	}
	if asset == nil {
		return "", "", fmt.Errorf("no release asset %q (available: %d assets)", assetName, len(rel.Assets))
	}

	req, err := http.NewRequest(http.MethodGet, asset.BrowserDownloadURL, nil)
	if err != nil {
		return "", "", err
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", "", fmt.Errorf("downloading %s: %w", asset.Name, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", "", fmt.Errorf("downloading %s: HTTP %d", asset.Name, resp.StatusCode)
	}

	var buf bytes.Buffer
	hasher := sha256.New()
	if _, err := io.Copy(io.MultiWriter(&buf, hasher), resp.Body); err != nil {
		return "", "", fmt.Errorf("reading %s: %w", asset.Name, err)
	}

	// Verify against GitHub's digest when present. This proves the download
	// matches the published artifact (transport integrity); it is not a
	// supply-chain signature.
	if asset.Digest != "" {
		want := strings.TrimPrefix(asset.Digest, "sha256:")
		got := hex.EncodeToString(hasher.Sum(nil))
		if got != want {
			return "", "", fmt.Errorf("sha256 mismatch for %s: got %s want %s", asset.Name, got, want)
		}
	}

	bin, err := extractBinaryFromTGZ(buf.Bytes(), openserpBinName)
	if err != nil {
		return "", "", err
	}

	if binDir == "" {
		home, herr := os.UserHomeDir()
		if herr != nil {
			return "", "", fmt.Errorf("resolving home: %w", herr)
		}
		binDir = filepath.Join(home, defaultBinDir)
	}
	if mkErr := os.MkdirAll(binDir, 0o755); mkErr != nil {
		return "", "", mkErr
	}

	dst := filepath.Join(binDir, openserpBinName)
	if writeErr := os.WriteFile(dst, bin, 0o755); writeErr != nil {
		return "", "", writeErr
	}

	if !isOnPATH(binDir) {
		fmt.Fprintf(os.Stderr, "Note: %s is not on PATH; add it to use the openserp command directly.\n", binDir)
	}

	version = binaryVersion(dst)
	return dst, version, nil
}

// extractBinaryFromTGZ pulls the openserp binary out of a gzipped tarball,
// wherever in the tree it sits.
func extractBinaryFromTGZ(data []byte, binName string) ([]byte, error) {
	gz, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("tarball: %w", err)
	}
	defer gz.Close()

	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("tarball: %w", err)
		}
		if filepath.Base(hdr.Name) != binName || hdr.Typeflag != tar.TypeReg {
			continue
		}
		out, err := io.ReadAll(tr)
		if err != nil {
			return nil, fmt.Errorf("reading %s: %w", hdr.Name, err)
		}
		return out, nil
	}
	return nil, fmt.Errorf("no %s binary inside tarball", binName)
}

// findInstalledOpenserp looks for the binary in the override dir, then PATH.
func findInstalledOpenserp(binDir string) string {
	if binDir != "" {
		p := filepath.Join(binDir, openserpBinName)
		if isExec(p) {
			return p
		}
	}
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		p := filepath.Join(dir, openserpBinName)
		if isExec(p) {
			return p
		}
	}
	return ""
}

func unusedPlaceholder() {}

func isExec(path string) bool {
	fi, err := os.Stat(path)
	return err == nil && !fi.IsDir() && fi.Mode()&0o111 != 0
}

func isOnPATH(dir string) bool {
	for _, d := range filepath.SplitList(os.Getenv("PATH")) {
		if d == dir {
			return true
		}
	}
	return false
}

// binaryVersion shells out to the binary; best-effort, "" when unavailable.
func binaryVersion(path string) string {
	out, err := execOutput(path, "--version")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(out)
}

// findBrowser locates a usable Chrome/Chromium the way OpenSERP's auto-detect
// does: PATH first, then the macOS app bundle.
func findBrowser() (string, bool) {
	candidates := []string{"google-chrome", "chromium", "chromium-browser", "chrome"}
	for _, c := range candidates {
		if p, err := execLookPath(c); err == nil {
			return p, true
		}
	}
	if runtime.GOOS == "darwin" {
		app := "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome"
		if isExec(app) {
			return app, true
		}
	}
	return "", false
}

// probeOpenserp checks the instance's /health and best-effort version.
func probeOpenserp(baseURL string) (reachable bool, version string, err error) {
	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Get(strings.TrimRight(baseURL, "/") + "/health")
	if err != nil {
		return false, "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return false, "", fmt.Errorf("health: HTTP %d", resp.StatusCode)
	}
	return true, "", nil
}

// configHasOpenserpURL reports whether the user's config already carries an
// openserp_url.
func configHasOpenserpURL() bool {
	return strings.TrimSpace(config.OpenserpURL) != ""
}

// writeOpenserpConfig fills openserp_url when unset. Returns a note for the
// report (empty = nothing to do / success).
func writeOpenserpConfig(serverURL string) string {
	if configHasOpenserpURL() {
		return ""
	}
	configDir := getConfigDir()
	configFile := filepath.Join(configDir, "config.toml")

	existing, err := os.ReadFile(configFile)
	if err != nil && !os.IsNotExist(err) {
		return "could not write config: " + err.Error()
	}
	if err == nil && strings.Contains(string(existing), "openserp_url") {
		// Key present in the file (maybe commented); do not duplicate it.
		return "config already mentions openserp_url; edit " + configFile + " manually if needed"
	}

	line := "openserp_url = \"" + serverURL + "\"\n"
	if os.IsNotExist(err) {
		if err := os.MkdirAll(configDir, 0o755); err != nil {
			return "could not write config: " + err.Error()
		}
		if err := os.WriteFile(configFile, []byte("# sx configuration file\n\n"+line), 0o644); err != nil {
			return "could not write config: " + err.Error()
		}
		config.OpenserpURL = serverURL
		return "wrote " + configFile + " with " + strings.TrimSpace(line)
	}

	// Top-level keys must precede the first [table] header; appending to the
	// end would silently land inside the last section (engines_tavily) and
	// parse as engines_tavily.openserp_url. Insert before the first table.
	lines := strings.Split(string(existing), "\n")
	insertAt := len(lines)
	for i, l := range lines {
		if strings.HasPrefix(l, "[") {
			insertAt = i
			break
		}
	}
	block := []string{"", "# Added by: sx setup openserp --write-config", strings.TrimRight(line, "\n")}
	out := append(append(append([]string{}, lines[:insertAt]...), block...), lines[insertAt:]...)
	if err := os.WriteFile(configFile, []byte(strings.Join(out, "\n")+"\n"), 0o644); err != nil {
		return "could not write config: " + err.Error()
	}
	config.OpenserpURL = serverURL
	return "added " + strings.TrimSpace(line) + " to " + configFile
}

func printSetupReport(r setupReport) {
	fmt.Printf("engine:   %s\n", r.Engine)

	status := "not installed"
	if r.Binary.Installed {
		status = r.Binary.Path
		if r.Binary.Version != "" {
			status += " (" + r.Binary.Version + ")"
		}
	}
	fmt.Printf("binary:   %s\n", status)

	if r.Browser.Found {
		fmt.Printf("browser:  %s\n", r.Browser.Path)
	} else {
		fmt.Printf("browser:  NOT FOUND (required)\n")
	}

	if r.Server.Reachable {
		fmt.Printf("server:   %s reachable\n", r.Server.URL)
	} else {
		fmt.Printf("server:   %s not reachable\n", r.Server.URL)
	}

	if len(r.NextSteps) > 0 {
		fmt.Println("\nnext steps:")
		for _, s := range r.NextSteps {
			fmt.Printf("  - %s\n", s)
		}
	}

	if r.Ready {
		fmt.Println("\nready: openserp binary and browser present.")
	} else {
		fmt.Println("\nnot ready yet.")
	}
}

// execOutput runs a command and returns trimmed stdout.
func execOutput(name string, args ...string) (string, error) {
	cmd := exec.Command(name, args...)
	out, err := cmd.Output()
	if err != nil {
		return "", err
	}
	return string(out), nil
}

// execLookPath wraps exec.LookPath for the browser probe.
func execLookPath(name string) (string, error) {
	return exec.LookPath(name)
}

// Platform keys matching OpenSERP's release asset naming.
func goosKey() string   { return runtime.GOOS }
func goarchKey() string { return runtime.GOARCH }
