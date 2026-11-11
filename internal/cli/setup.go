package cli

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
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"

	"github.com/spf13/cobra"
)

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
		client := &http.Client{Timeout: setupHTTPTimeout}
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
