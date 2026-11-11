package cli

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestSchemaCopyHelperDoesNotPublish(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Bash compatibility helper is for Unix development hosts")
	}
	bin := t.TempDir()
	stubs := map[string]string{
		"just": "#!/usr/bin/env bash\nprintf '%s\\n' \"$@\"\n",
		"git":  "#!/usr/bin/env bash\necho 'unexpected git mutation' >&2\nexit 99\n",
	}
	for name, script := range stubs {
		if err := os.WriteFile(filepath.Join(bin, name), []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.Command("bash", "../../scripts/copy_config_schema.sh")
	cmd.Env = append(os.Environ(), "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("schema helper: %v: %s", err, output)
	}
	text := string(output)
	if !strings.HasSuffix(text, "update-schema\n") || !strings.Contains(text, "--justfile\n") || !strings.Contains(text, "--working-directory\n") {
		t.Fatalf("helper no longer delegates to the copy-only recipe: %s", text)
	}
}
