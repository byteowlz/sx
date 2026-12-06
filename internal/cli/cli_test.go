package cli

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Subprocesses exercise the real main/Cobra path with isolated config/state,
// including exits and stdout framing, without shelling out to live services.
func TestCLIHelper(t *testing.T) {
	if os.Getenv("SX_CLI_TEST_HELPER") != "1" {
		return
	}
	var args []string
	if err := json.Unmarshal([]byte(os.Getenv("SX_CLI_TEST_ARGS")), &args); err != nil {
		t.Fatal(err)
	}
	os.Args = append([]string{"sx"}, args...)
	Run("dev")
}

func runCLI(t *testing.T, args ...string) (string, string, error) {
	t.Helper()
	return runConfiguredCLI(t, "fallback_engines = []\n", nil, args...)
}

func runConfiguredCLI(t *testing.T, cfgText string, env []string, args ...string) (string, string, error) {
	t.Helper()
	dir := t.TempDir()
	cfg := filepath.Join(dir, "sx")
	if err := os.MkdirAll(cfg, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfg, "config.toml"), []byte("history_enabled = false\n"+cfgText), 0o600); err != nil {
		t.Fatal(err)
	}
	encoded, _ := json.Marshal(args)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestCLIHelper$")
	cmd.Env = append(os.Environ(), "SX_CLI_TEST_HELPER=1", "SX_CLI_TEST_ARGS="+string(encoded), "XDG_CONFIG_HOME="+dir, "XDG_STATE_HOME="+dir)
	cmd.Env = append(cmd.Env, env...)
	var stdout, stderr strings.Builder
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	// The Go test subprocess prints PASS after main returns. Strip only that
	// harness trailer; production main itself writes the payload before it.
	return strings.TrimSuffix(stdout.String(), "PASS\n"), stderr.String(), err
}

func TestCommandSurface(t *testing.T) {
	cases := []struct {
		args []string
		want string
	}{
		{[]string{"--help"}, "--images"},
		{[]string{"setup", "--help"}, "--check"},
		{[]string{"completion", "fish"}, "complete -c sx"},
		{[]string{"--version"}, "sx version dev"},
	}
	for _, test := range cases {
		stdout, stderr, err := runCLI(t, test.args...)
		if err != nil || !strings.Contains(stdout, test.want) {
			t.Fatalf("%v: stdout=%q stderr=%q error=%v", test.args, stdout, stderr, err)
		}
	}
}
