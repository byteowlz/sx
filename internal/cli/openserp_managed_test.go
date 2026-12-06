//go:build unix

package cli

import (
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func TestManagedOpenserpBatchFallback(t *testing.T) {
	cfg := openserpFallbackConfig(searxngFixture(t, `{"results":[],"unresponsive_engines":[["google","unavailable"]]}`))
	env, record := openserpFixture(t)
	out, stderr, err := runConfiguredCLI(t, cfg, env, "--batch", "--json", "--parallel", "2", "-n", "1", "one", "two")
	if err != nil || strings.Count(out, "https://example.test/") != 2 || strings.Count(out, `"engine": "openserp"`) < 2 {
		t.Fatalf("batch fallback: out=%s stderr=%s err=%v", out, stderr, err)
	}
	assertOpenserpStopped(t, record)
}

func assertOpenserpStopped(t *testing.T, record string) {
	t.Helper()
	data, err := os.ReadFile(record)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Fields(string(data))
	var pid int
	if len(lines) != 1 {
		t.Fatalf("wanted exactly one startup, got %q", lines)
	}
	if _, err := fmt.Sscan(lines[0], &pid); err != nil || pid <= 0 {
		t.Fatalf("invalid PID: %q", lines[0])
	}
	if err := syscall.Kill(pid, 0); err != syscall.ESRCH {
		t.Fatalf("fixture not stopped and reaped: pid=%d err=%v", pid, err)
	}
}

func openserpFallbackConfig(url string) string {
	return fmt.Sprintf("searxng_url = %q\nopenserp_on_demand = true\nfallback_engines = [\"openserp\"]\n", url)
}

func openserpFixture(t *testing.T) ([]string, string) {
	t.Helper()
	dir := t.TempDir()
	record := filepath.Join(dir, "starts")
	// The same test executable runs as a standalone OpenSERP-compatible
	// fixture. exec keeps the fixture in the process owned by sx.
	bin := filepath.Join(dir, "openserp")
	script := "#!/bin/sh\nexec \"$SX_FIXTURE_EXE\" -test.run=^TestOpenserpProcessHelper$\n"
	if err := os.WriteFile(bin, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	// A temporary HOME hides anything installed in the real ~/.local/bin.
	return []string{"PATH=" + dir, "HOME=" + dir, "SX_FIXTURE_EXE=" + os.Args[0], "SX_FIXTURE_RECORD=" + record}, record
}

func searxngFixture(t *testing.T, response string) string {
	t.Helper()
	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, response)
	}))
	t.Cleanup(primary.Close)
	return primary.URL
}

func TestManagedOpenserpDoesNotStartUnnecessarily(t *testing.T) {
	healthy := searxngFixture(t, `{"results":[{"title":"Primary","url":"https://example.test/primary","engine":"google"}]}`)
	external := searxngFixture(t, `{"results":[{"title":"External","url":"https://example.test/external"}]}`)
	for _, tc := range []struct {
		name, want string
		extra      []string
	}{
		{name: "healthy primary", want: "https://example.test/primary"},
		{name: "explicit external", want: "https://example.test/external", extra: []string{"--engine", "openserp", "--openserp-url", external}},
		{name: "safe-search refusal", want: "image safe-search is unavailable", extra: []string{"--engine", "openserp", "--images", "--safe-search", "strict"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env, record := openserpFixture(t)
			args := append([]string{"--json", "-n", "1", "query"}, tc.extra...)
			out, stderr, err := runConfiguredCLI(t, openserpFallbackConfig(healthy), env, args...)
			if tc.name == "safe-search refusal" {
				if err == nil || !strings.Contains(stderr, tc.want) {
					t.Fatalf("out=%s stderr=%s err=%v", out, stderr, err)
				}
			} else if err != nil || !strings.Contains(out, tc.want) {
				t.Fatalf("out=%s stderr=%s err=%v", out, stderr, err)
			}
			if _, err := os.Stat(record); !os.IsNotExist(err) {
				t.Fatalf("unexpected OpenSERP startup: %v", err)
			}
		})
	}
}

func TestManagedOpenserpImageFallback(t *testing.T) {
	cfg := openserpFallbackConfig(searxngFixture(t, `{"results":[],"unresponsive_engines":[["bing images","unavailable"]]}`))
	env, record := openserpFixture(t)
	out, stderr, err := runConfiguredCLI(t, cfg, env, "--images", "--safe-search", "none", "-L", "-n", "1", "red panda")
	if err != nil || out != "https://example.test/panda.jpg\n" {
		t.Fatalf("out=%s stderr=%s err=%v", out, stderr, err)
	}
	assertOpenserpStopped(t, record)
}

func TestManagedOpenserpReportsMissingBinary(t *testing.T) {
	dir := t.TempDir()
	_, stderr, err := runConfiguredCLI(t, "", []string{"PATH=" + dir, "HOME=" + dir},
		"--engine", "openserp", "--openserp-on-demand", "query")
	if err == nil || !strings.Contains(stderr, "run sx setup openserp") {
		t.Fatalf("stderr=%s err=%v", stderr, err)
	}
}

func TestManagedOpenserpCleansUpStartupFailures(t *testing.T) {
	for _, tc := range []struct {
		mode, want string
		code       int
	}{
		{"health-timeout", "deadline exceeded", 1},
		{"interrupt", "", 130},
		{"query-error", "fixture unhealthy query", 1},
		{"exit", "on-demand OpenSERP exited", 1},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			env, record := openserpFixture(t)
			env = append(env, "SX_FIXTURE_MODE="+tc.mode)
			_, stderr, err := runConfiguredCLI(t, "", env, "--engine", "openserp", "--openserp-on-demand", "--timeout", "0.75", "query")
			exit, ok := err.(*exec.ExitError)
			if !ok || exit.ExitCode() != tc.code || !strings.Contains(stderr, tc.want) {
				t.Fatalf("stderr=%s err=%v", stderr, err)
			}
			assertOpenserpStopped(t, record)
		})
	}
}

func TestOpenserpProcessHelper(t *testing.T) {
	if os.Getenv("SX_FIXTURE_EXE") == "" || os.Getenv("SX_CLI_TEST_HELPER") != "1" {
		return
	}
	f, err := os.OpenFile(os.Getenv("SX_FIXTURE_RECORD"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	fmt.Fprintln(f, os.Getpid())
	f.Close()
	mode := os.Getenv("SX_FIXTURE_MODE")
	if mode == "interrupt" {
		if err := syscall.Kill(os.Getppid(), syscall.SIGINT); err != nil {
			t.Fatal(err)
		}
	}
	if mode == "exit" {
		os.Exit(2)
	}
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	fmt.Printf(" │ http://%s │\n", listener.Addr())
	mux := http.NewServeMux()
	mux.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) {
		if mode == "health-timeout" {
			<-r.Context().Done()
		}
	})
	mux.HandleFunc("/mega/search", func(w http.ResponseWriter, r *http.Request) {
		if mode == "query-error" {
			w.WriteHeader(http.StatusBadGateway)
			io.WriteString(w, `{"error":"fixture unhealthy query"}`)
			return
		}
		fmt.Fprintf(w, `{"results":[{"title":"Web result","url":"https://example.test/%s","engine":"google"}]}`, r.URL.Query().Get("text"))
	})
	mux.HandleFunc("/mega/image", func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"results":[{"title":"Red panda","source":{"page_url":"https://example.test/panda"},"image":{"url":"https://example.test/panda.jpg"},"engine":"bing"}]}`)
	})
	t.Fatal(http.Serve(listener, mux))
}
