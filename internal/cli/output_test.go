package cli

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestJSONFileAndStdoutHaveSameEnvelope(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"results":[{"title":"Fixture","url":"https://example.com/page","content":"Fixture text","engine":"fixture","category":"general"}]}`)
	}))
	defer server.Close()
	for _, clean := range []bool{false, true} {
		args := []string{"fixture", "--engine", "searxng", "--searxng-url", server.URL, "--json", "-n", "1"}
		if clean {
			args = append(args, "--clean")
		}
		stdout, stderr, err := runCLI(t, args...)
		if err != nil {
			t.Fatalf("stdout: %s / %v", stderr, err)
		}
		path := filepath.Join(t.TempDir(), "result.json")
		fileArgs := append(append([]string{}, args...), "-o", path)
		fileStdout, stderr, err := runCLI(t, fileArgs...)
		if err != nil {
			t.Fatalf("file: %s / %v", stderr, err)
		}
		if fileStdout != "" {
			t.Fatalf("file output leaked to stdout: %q", fileStdout)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if strings.TrimSpace(stdout) != string(data) {
			t.Fatalf("JSON envelopes diverged (clean=%v):\nstdout=%s\nfile=%s", clean, stdout, data)
		}
	}
}
