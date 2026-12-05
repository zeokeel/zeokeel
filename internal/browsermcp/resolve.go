// Go-only: how the two providers find a browser MCP server without Node
// module resolution. DSH resolves the pinned npm entry with
// `import.meta.resolve` and runs it with `process.execPath`; Go has no
// in-memory module resolver, so the launch decision is layered:
//
//  1. `ZEOKEEL_BROWSER_MCP_COMMAND` (+ `ZEOKEEL_BROWSER_MCP_ENTRY`) — an
//     explicit launcher and script provided by the user;
//  2. `node` on PATH plus a locally installed pinned package entry;
//  3. the built-in Go server: this executable's `__browser-mcp` subcommand.

package browsermcp

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

// Provider kinds and the pinned entry each one runs under Node.
const (
	// KindChromeDevTools is the `chrome-devtools-mcp` provider.
	KindChromeDevTools = "chrome-devtools-mcp"
	// KindPlaywright is the `@playwright/mcp` provider.
	KindPlaywright = "playwright-mcp"
)

// PinnedEntry is the npm-installed script DSH resolves for each provider.
var PinnedEntry = map[string]string{
	KindChromeDevTools: filepath.Join("chrome-devtools-mcp", "build", "src", "bin", "chrome-devtools-mcp.js"),
	KindPlaywright:     filepath.Join("@playwright", "mcp", "cli.js"),
}

// Environment variables of the launch decision.
const (
	// EnvCommand overrides the launcher (`process.execPath` in DSH).
	EnvCommand = "ZEOKEEL_BROWSER_MCP_COMMAND"
	// EnvEntry overrides the MCP server script (`import.meta.resolve(…)`).
	EnvEntry = "ZEOKEEL_BROWSER_MCP_ENTRY"
	// EnvModules adds one `node_modules` root to the entry search.
	EnvModules = "ZEOKEEL_BROWSER_MCP_MODULES"
	// EnvNode overrides the Node executable name/Path.
	EnvNode = "ZEOKEEL_BROWSER_MCP_NODE"
)

// Backend names reported in diagnostics.
const (
	// BackendConfigured is an explicitly configured launcher.
	BackendConfigured = "configured"
	// BackendNode is Node plus a resolved pinned entry.
	BackendNode = "node"
	// BackendBuiltin is the built-in Go server.
	BackendBuiltin = "builtin"
)

// Launcher is one resolved MCP server invocation.
type Launcher struct {
	// Command is the executable.
	Command string
	// Args are passed without a shell, including the upstream flags.
	Args []string
	// Env is the child environment override (nil keeps the parent's).
	Env map[string]string
	// Backend is one of the Backend* names.
	Backend string
	// Detail explains the decision (diagnostics only).
	Detail string
}

// WebSocketEndpoint matches DSH's `/^wss?:/u` endpoint test (a `wss://` or
// `ws://` debugging endpoint rather than an HTTP one).
func WebSocketEndpoint(endpoint string) bool {
	lower := strings.ToLower(endpoint)
	return strings.HasPrefix(lower, "ws://") || strings.HasPrefix(lower, "wss://")
}

// Argv renders the launcher for logs.
func (l *Launcher) Argv() string {
	return strings.TrimSpace(l.Command + " " + strings.Join(l.Args, " "))
}

// Resolve chooses how to start one provider's MCP server. flags are the
// upstream arguments DSH passes (mode, endpoint, headless, executable path).
func Resolve(kind string, dialect Dialect, flags []string, env map[string]string) (*Launcher, error) {
	lookup := func(name string) string {
		if env != nil {
			if value, ok := env[name]; ok {
				return value
			}
		}
		return os.Getenv(name)
	}
	if command := lookup(EnvCommand); command != "" {
		args := []string{}
		if entry := lookup(EnvEntry); entry != "" {
			args = append(args, entry)
		}
		args = append(args, flags...)
		return &Launcher{Command: command, Args: args, Backend: BackendConfigured,
			Detail: fmt.Sprintf("%s is set", EnvCommand)}, nil
	}
	entry := ""
	if explicit := lookup(EnvEntry); explicit != "" {
		entry = explicit
	} else {
		resolved, err := findPinnedEntry(kind, lookup(EnvModules))
		if err == nil {
			entry = resolved
		}
	}
	if entry != "" {
		node := lookup(EnvNode)
		if node == "" {
			node = "node"
		}
		path, err := exec.LookPath(node)
		if err != nil {
			return nil, actionableError(kind, fmt.Sprintf(
				"the pinned MCP server %s is installed, but no Node executable (%q) is on PATH", entry, node))
		}
		absolute, absErr := filepath.Abs(entry)
		if absErr != nil {
			absolute = entry
		}
		args := append([]string{absolute}, flags...)
		return &Launcher{Command: path, Args: args, Backend: BackendNode,
			Detail: "the pinned npm entry runs under Node"}, nil
	}
	executable, err := os.Executable()
	if err != nil {
		return nil, actionableError(kind, "this executable's path cannot be resolved ("+err.Error()+")")
	}
	builtinFlags := append([]string{"--dialect", string(dialect)}, flags...)
	return &Launcher{
		Command: executable,
		Args:    append([]string{Subcommand}, builtinFlags...),
		Backend: BackendBuiltin,
		Detail:  "the built-in Go browser server",
	}, nil
}

// actionableError is DSH's shape for a missing browser backend: name the
// provider, the missing piece, and the exact next step.
func actionableError(kind, detail string) error {
	return fmt.Errorf("%s: no browser MCP server to start: %s. Install %s next to ZeoKeel (`npm install %s`), "+
		"set %s to an MCP browser server command, or set %s and %s to run your own",
		kind, detail, kindDisplay(kind), kindDisplay(kind), EnvCommand, EnvCommand, EnvEntry)
}

// kindDisplay maps a provider kind to its npm package name.
func kindDisplay(kind string) string {
	switch kind {
	case KindChromeDevTools:
		return "chrome-devtools-mcp@1.9.0"
	case KindPlaywright:
		return "@playwright/mcp"
	}
	return kind
}

// findPinnedEntry searches the known `node_modules` roots for one entry.
func findPinnedEntry(kind, extraModules string) (string, error) {
	relative, ok := PinnedEntry[kind]
	if !ok {
		return "", fmt.Errorf("unknown browser MCP provider %q", kind)
	}
	cwd, _ := os.Getwd()
	executable, _ := os.Executable()
	home, _ := os.UserHomeDir()
	roots := []string{}
	if extraModules != "" {
		roots = append(roots, extraModules)
	}
	if cwd != "" {
		roots = append(roots, filepath.Join(cwd, "node_modules"))
	}
	if executable != "" {
		roots = append(roots, filepath.Join(filepath.Dir(executable), "node_modules"))
	}
	if home != "" {
		roots = append(roots,
			filepath.Join(home, ".zeokeel", "browser-mcp", "node_modules"),
			filepath.Join(home, ".npm-global", "lib", "node_modules"),
		)
	}
	if runtime.GOOS != "windows" {
		roots = append(roots, "/usr/local/lib/node_modules", "/usr/lib/node_modules")
	}
	for _, root := range roots {
		candidate := filepath.Join(root, relative)
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
			return candidate, nil
		}
	}
	return "", fmt.Errorf("%s is not installed", kindDisplay(kind))
}
