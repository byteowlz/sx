package cli

import (
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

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
	out, err := exec.Command(path, "--version").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// findBrowser locates a usable Chrome/Chromium the way OpenSERP's auto-detect
// does: PATH first, then the macOS app bundle.
func findBrowser() (string, bool) {
	candidates := []string{"google-chrome", "chromium", "chromium-browser", "chrome"}
	for _, c := range candidates {
		if p, err := exec.LookPath(c); err == nil {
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
