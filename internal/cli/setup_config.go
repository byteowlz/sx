package cli

import (
	"os"
	"path/filepath"
	"strings"
)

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
