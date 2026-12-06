package cli

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

const openserpStartupLimit = 5 * time.Second

// One instance and one startup result (including failures) per invocation.
type managedOpenserp struct {
	ctx     context.Context
	timeout time.Duration
	debug   bool

	startOnce sync.Once
	stopOnce  sync.Once
	url       string
	err       error
	dir       string
	child     *exec.Cmd
	exited    chan struct{}
	waitErr   error
	output    *os.File
}

// Limit the signal handler to managed searches; the child is in its own
// process group and cannot rely on the terminal to forward Ctrl-C.
func withManagedOpenserp(cfg *Config, run func(*managedOpenserp) int) (status int) {
	ctx, cancel := context.WithCancel(context.Background())
	timeout := time.Duration(cfg.Timeout * float64(time.Second))
	if timeout <= 0 || timeout > openserpStartupLimit {
		timeout = openserpStartupLimit
	}
	m := &managedOpenserp{ctx: ctx, timeout: timeout, debug: cfg.Debug}
	cleanup := func() {
		cancel()
		m.close()
	}

	signals := make(chan os.Signal, 1)
	finished := make(chan struct{})
	var interrupted atomic.Int32
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM)
	defer func() {
		cleanup()
		signal.Stop(signals)
		close(finished)
		if code := interrupted.Load(); code != 0 {
			status = int(code)
		}
	}()
	go func() {
		select {
		case sig := <-signals:
			code := 128 + int(sig.(syscall.Signal))
			interrupted.Store(int32(code))
			cleanup()
			os.Exit(code)
		case <-finished:
		}
	}()
	return run(m)
}

func (m *managedOpenserp) endpoint() (string, error) {
	m.startOnce.Do(func() {
		m.url, m.err = m.start()
		if m.err != nil {
			m.stop()
		}
	})
	if err := m.ctx.Err(); err != nil {
		return "", err
	}
	if m.err == nil {
		select {
		case <-m.exited:
			return "", m.earlyExit()
		default:
		}
	}
	return m.url, m.err
}

// The caller cancels ctx first so a signal can interrupt pending startup.
func (m *managedOpenserp) close() {
	m.startOnce.Do(func() {})
	m.stop()
}

func (m *managedOpenserp) start() (string, error) {
	if !managedOpenserpSupported {
		return "", fmt.Errorf("on-demand startup requires Unix; use --openserp-url with an existing server")
	}
	binary, err := managedOpenserpBinary()
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(m.ctx, m.timeout)
	defer cancel()
	if err := m.launch(binary); err != nil {
		return "", err
	}

	endpoints := make(chan string, 1)
	go readOpenserpEndpoint(m.output, endpoints)
	select {
	case endpoint := <-endpoints:
		if err := checkManagedOpenserpHealth(ctx, endpoint); err != nil {
			return "", fmt.Errorf("on-demand /health check: %w (use --debug for server logs)", err)
		}
		return endpoint, nil
	case <-m.exited:
		return "", m.earlyExit()
	case <-ctx.Done():
		return "", fmt.Errorf("on-demand startup waiting for a loopback listener: %w (requires OpenSERP v0.8.15-compatible startup; use --debug for server logs)", ctx.Err())
	}
}

func managedOpenserpBinary() (string, error) {
	if path, err := exec.LookPath(openserpBinName); err == nil {
		return filepath.Abs(path)
	}
	if home, err := os.UserHomeDir(); err == nil {
		if path := filepath.Join(home, defaultBinDir, openserpBinName); isExec(path) {
			return filepath.Abs(path)
		}
	}
	return "", fmt.Errorf("OpenSERP binary not found; run sx setup openserp and install Chrome/Chromium, or use --openserp-url")
}

func (m *managedOpenserp) launch(binary string) error {
	dir, err := os.MkdirTemp("", "sx-openserp-")
	if err != nil {
		return err
	}
	m.dir = dir
	// Separate the short-lived server from any external service configuration.
	configPath := filepath.Join(dir, "config.json")
	if err := os.WriteFile(configPath, []byte("{}\n"), 0o600); err != nil {
		return err
	}
	out, writer, err := os.Pipe()
	if err != nil {
		return err
	}
	defer writer.Close()
	m.output = out

	cmd := exec.Command(binary, "serve", "--config", configPath, "--host", "127.0.0.1",
		"--port", "0", "--leakless", "--log_level", "warn")
	cmd.Dir, cmd.Stdout = dir, writer
	for _, entry := range cmd.Environ() {
		if !strings.HasPrefix(entry, "OPENSERP_") && !strings.HasPrefix(entry, "TMPDIR=") {
			cmd.Env = append(cmd.Env, entry)
		}
	}
	cmd.Env = append(cmd.Env, "TMPDIR="+dir) // Include browser profiles in cleanup.
	if m.debug {
		cmd.Stderr = os.Stderr
	}
	isolateOpenserpProcess(cmd)
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start OpenSERP: %w", err)
	}
	m.child, m.exited = cmd, make(chan struct{})
	go func() {
		m.waitErr = cmd.Wait()
		close(m.exited)
	}()
	return nil
}

func (m *managedOpenserp) earlyExit() error {
	if m.waitErr != nil {
		return fmt.Errorf("on-demand OpenSERP exited: %w (use --debug for server logs)", m.waitErr)
	}
	return fmt.Errorf("on-demand OpenSERP exited (use --debug for server logs)")
}

func (m *managedOpenserp) stop() {
	m.stopOnce.Do(func() {
		if m.child != nil {
			stopOpenserpProcess(m.child.Process, m.exited)
		}
		if m.output != nil {
			m.output.Close()
		}
		if m.dir != "" {
			os.RemoveAll(m.dir)
		}
	})
}

// OpenSERP v0.8.15's Fiber banner reports the actual port after binding :0.
// Learn it from this child's stdout, not from a guessed port or some other
// server on a shared address. Discard all other output and keep draining.
func readOpenserpEndpoint(out io.Reader, endpoints chan<- string) {
	const prefix = "http://127.0.0.1:"
	scanner := bufio.NewScanner(out)
	for scanner.Scan() {
		line := strings.TrimSpace(strings.Trim(strings.TrimSpace(scanner.Text()), "│"))
		port, ok := strings.CutPrefix(line, prefix)
		if !ok {
			continue
		}
		if n, err := strconv.ParseUint(port, 10, 16); err == nil && n != 0 {
			endpoints <- prefix + strconv.FormatUint(n, 10)
			break
		}
	}
	io.Copy(io.Discard, out)
}

func checkManagedOpenserpHealth(ctx context.Context, endpoint string) error {
	transport := &http.Transport{}
	defer transport.CloseIdleConnections()
	client := &http.Client{
		Transport:     transport,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint+"/health", nil)
	if err != nil {
		return err
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return nil
}
