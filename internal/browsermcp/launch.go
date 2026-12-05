// Go-only: Chromium discovery, launch, and attachment for the built-in
// browser MCP server. DSH never does this itself — the pinned
// `chrome-devtools-mcp` server launches Chromium — so this file is the
// replacement for that part of the Node package.

package browsermcp

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// LaunchOptions are one browser's launch selection.
type LaunchOptions struct {
	// Headless runs without a visible window (`--headless`).
	Headless bool
	// ExecutablePath is the configured Chromium; empty searches the usual
	// installation names.
	ExecutablePath string
	// Isolated uses a fresh disposable profile (`--user-data-dir`), as the
	// upstream `--isolated` flag does.
	Isolated bool
	// StartupTimeout bounds the wait for the debugging port.
	StartupTimeout time.Duration
	// Env is the complete child environment; nil inherits the parent's. A
	// caller that must not leak ambient credentials passes
	// `subprocess.ScrubbedParentEnv()`.
	Env map[string]string
}

// DefaultStartupTimeout bounds one browser launch.
const DefaultStartupTimeout = 30 * time.Second

// BrowserCandidateNames are the executables searched on PATH, in order.
var BrowserCandidateNames = []string{
	"chromium", "chromium-browser", "google-chrome", "google-chrome-stable",
	"chrome", "chrome.exe", "msedge", "microsoft-edge",
}

// ResolveExecutable finds the Chromium executable to launch.
func ResolveExecutable(configured string) (string, error) {
	if configured != "" {
		path, err := exec.LookPath(configured)
		if err != nil {
			return "", fmt.Errorf("the browser executable %q cannot be found", configured)
		}
		return filepath.Abs(path)
	}
	if env := os.Getenv("ZEOKEEL_CHROMIUM"); env != "" {
		path, err := exec.LookPath(env)
		if err != nil {
			return "", fmt.Errorf("the browser executable %q named by ZEOKEEL_CHROMIUM cannot be found", env)
		}
		return filepath.Abs(path)
	}
	for _, name := range BrowserCandidateNames {
		if path, err := exec.LookPath(name); err == nil {
			return filepath.Abs(path)
		}
	}
	for _, candidate := range macCandidates() {
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
			return candidate, nil
		}
	}
	return "", fmt.Errorf("no Chromium browser was found: set executablePath or ZEOKEEL_CHROMIUM, or install Chrome/Chromium (%s)",
		strings.Join(BrowserCandidateNames, ", "))
}

// macCandidates are the conventional macOS application paths.
func macCandidates() []string {
	if runtime.GOOS != "darwin" {
		return nil
	}
	return []string{
		"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
		"/Applications/Chromium.app/Contents/MacOS/Chromium",
		"/Applications/Microsoft Edge.app/Contents/MacOS/Microsoft Edge",
	}
}

// launched is one Chromium process this server owns.
type launched struct {
	command *exec.Cmd
	profile string

	stopOnce sync.Once
}

// Launch starts one Chromium with a private debugging port and connects to
// it. The process is killed and its profile removed by Stop.
func Launch(ctx context.Context, options LaunchOptions) (*Conn, *launched, error) {
	state, port, err := spawn(ctx, options)
	if err != nil {
		return nil, nil, err
	}
	timeout := options.StartupTimeout
	if timeout <= 0 {
		timeout = DefaultStartupTimeout
	}
	conn, err := dialWithRetry(ctx, "http://127.0.0.1:"+strconv.Itoa(port), timeout)
	if err != nil {
		state.Stop()
		return nil, nil, err
	}
	return conn, state, nil
}

// Process is a launched browser process owned independently of any CDP
// connection: a provider that keeps the browser alive across driver
// reconnects stops it here and attaches later with Attach.
type Process struct {
	state    *launched
	endpoint string
}

// Endpoint is the HTTP debugging endpoint of this exact process.
func (p *Process) Endpoint() string {
	if p == nil {
		return ""
	}
	return p.endpoint
}

// Stop kills the process and removes its disposable profile (idempotent).
func (p *Process) Stop() {
	if p == nil {
		return
	}
	p.state.Stop()
}

// LaunchProcess starts one browser with a private profile and returns its
// process handle and HTTP debugging endpoint without holding a CDP connection.
func LaunchProcess(ctx context.Context, options LaunchOptions) (*Process, error) {
	state, port, err := spawn(ctx, options)
	if err != nil {
		return nil, err
	}
	return &Process{state: state, endpoint: "http://127.0.0.1:" + strconv.Itoa(port)}, nil
}

// spawn starts one browser process and waits for its debugging port.
func spawn(ctx context.Context, options LaunchOptions) (*launched, int, error) {
	executable, err := ResolveExecutable(options.ExecutablePath)
	if err != nil {
		return nil, 0, err
	}
	profile, err := os.MkdirTemp("", "zeokeel-browser-")
	if err != nil {
		return nil, 0, err
	}
	state := &launched{profile: profile}
	args := []string{
		"--remote-debugging-port=0",
		"--remote-allow-origins=*",
		"--user-data-dir=" + profile,
		"--no-first-run",
		"--no-default-browser-check",
		"--disable-background-networking",
		"--disable-sync",
		"--disable-extensions",
		"--disable-features=Translate,MediaRouter",
		"--metrics-recording-only",
	}
	if options.Headless {
		args = append(args, "--headless=new", "--hide-scrollbars", "--mute-audio")
	}
	args = append(args, "about:blank")
	command := exec.Command(executable, args...)
	command.Stdout = nil
	command.Stderr = nil
	if options.Env != nil {
		command.Env = environmentSlice(options.Env)
	}
	if err := command.Start(); err != nil {
		_ = os.RemoveAll(profile)
		return nil, 0, fmt.Errorf("the browser %s cannot be started: %s", executable, err)
	}
	state.command = command
	timeout := options.StartupTimeout
	if timeout <= 0 {
		timeout = DefaultStartupTimeout
	}
	port, err := waitForDevToolsPort(ctx, profile, timeout)
	if err != nil {
		state.Stop()
		return nil, 0, err
	}
	return state, port, nil
}

// environmentSlice renders one complete child environment.
func environmentSlice(env map[string]string) []string {
	entries := make([]string, 0, len(env))
	for name, value := range env {
		entries = append(entries, name+"="+value)
	}
	sort.Strings(entries)
	return entries
}

// dialWithRetry connects once the browser answers, bounded by timeout.
func dialWithRetry(ctx context.Context, endpoint string, timeout time.Duration) (*Conn, error) {
	deadline := time.Now().Add(timeout)
	var last error
	for time.Now().Before(deadline) {
		conn, err := Dial(ctx, endpoint)
		if err == nil {
			return conn, nil
		}
		last = err
		select {
		case <-ctx.Done():
			return nil, context.Cause(ctx)
		case <-time.After(50 * time.Millisecond):
		}
	}
	if last == nil {
		last = errors.New("the browser did not open its debugging port")
	}
	return nil, last
}

// waitForDevToolsPort reads `<profile>/DevToolsActivePort` until the browser
// writes it.
func waitForDevToolsPort(ctx context.Context, profile string, timeout time.Duration) (int, error) {
	path := filepath.Join(profile, "DevToolsActivePort")
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		raw, err := os.ReadFile(path)
		if err == nil {
			lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
			if len(lines) > 0 {
				if port, parseErr := strconv.Atoi(strings.TrimSpace(lines[0])); parseErr == nil && port > 0 {
					return port, nil
				}
			}
		}
		select {
		case <-ctx.Done():
			return 0, context.Cause(ctx)
		case <-time.After(50 * time.Millisecond):
		}
	}
	return 0, fmt.Errorf("the browser did not open its debugging port within %s", timeout)
}

// Stop kills the browser and removes its disposable profile.
func (l *launched) Stop() {
	if l == nil {
		return
	}
	l.stopOnce.Do(func() {
		if l.command != nil && l.command.Process != nil {
			_ = l.command.Process.Kill()
			_, _ = l.command.Process.Wait()
		}
		if l.profile != "" {
			_ = os.RemoveAll(l.profile)
		}
	})
}
