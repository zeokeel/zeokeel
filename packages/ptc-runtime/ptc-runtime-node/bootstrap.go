// Go-only: DSH's published child bootstrap, embedded verbatim, and the
// user's Node that runs it (PORTING.md §7).
//
// lib/process.js is byte-identical to
// @deepseek-ai/dsh-ptc-runtime-node@0.2.3-alpha.3/lib/process.js from npm
// (a self-contained bundle of src/process-entry.ts with acorn, acorn-walk and
// birpc; lib/LICENSE is the package's MIT notice). bootstrap_test.go pins it
// against frontend/node_modules when that is installed. The file is written
// once to a content-addressed directory beside a `{"type":"module"}`
// package.json, mirroring the published package layout, because Node needs a
// readable path inside the confined execution world.

package ptcruntimenode

import (
	"bytes"
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"errors"
	"fmt"
	"github.com/zeokeel/zeokeel/packages/util/fsmode"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

//go:embed lib/process.js
var processScript []byte

// BootstrapScript returns DSH's published `lib/process.js`.
func BootstrapScript() []byte { return processScript }

var bootstrapState struct {
	mu   sync.Mutex
	path string
}

// bootstrapRoot is the directory holding materialized bootstraps (a test seam).
var bootstrapRoot = func() string {
	if dir, err := os.UserCacheDir(); err == nil && dir != "" {
		return filepath.Join(dir, "zeokeel", "ptc-runtime-node")
	}
	// Not the temp directory: confined processes may see a private one.
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		return filepath.Join(home, ".cache", "zeokeel", "ptc-runtime-node")
	}
	return filepath.Join(os.TempDir(), "zeokeel-ptc-runtime-node")
}

// HostBootstrapPath materializes the embedded bootstrap and returns its
// absolute host path. Existing files are reused only when their bytes match.
func HostBootstrapPath() (string, error) {
	bootstrapState.mu.Lock()
	defer bootstrapState.mu.Unlock()
	if bootstrapState.path != "" {
		if current, err := os.ReadFile(bootstrapState.path); err == nil && bytes.Equal(current, processScript) {
			return bootstrapState.path, nil
		}
	}
	sum := sha256.Sum256(processScript)
	dir := filepath.Join(bootstrapRoot(), PackageVersion+"-"+hex.EncodeToString(sum[:6]))
	path := filepath.Join(dir, "process.js")
	if current, err := os.ReadFile(path); err == nil && bytes.Equal(current, processScript) {
		bootstrapState.path = path
		return path, nil
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", fmt.Errorf("PTC runtime bootstrap could not be installed: %w", err)
	}
	if err := writeAtomically(filepath.Join(dir, "package.json"), []byte("{\"type\":\"module\"}\n")); err != nil {
		return "", fmt.Errorf("PTC runtime bootstrap could not be installed: %w", err)
	}
	if err := writeAtomically(path, processScript); err != nil {
		return "", fmt.Errorf("PTC runtime bootstrap could not be installed: %w", err)
	}
	bootstrapState.path = path
	return path, nil
}

func writeAtomically(path string, data []byte) error {
	file, err := os.CreateTemp(filepath.Dir(path), ".tmp-"+filepath.Base(path)+"-*")
	if err != nil {
		return err
	}
	name := file.Name()
	if _, err := file.Write(data); err != nil {
		_ = file.Close()
		_ = os.Remove(name)
		return err
	}
	if err := file.Close(); err != nil {
		_ = os.Remove(name)
		return err
	}
	// A POSIX-mode call: the file is already complete, and on Windows this only
	// clears the read-only attribute, so its outcome must not discard the write.
	if err := fsmode.Restrict(name, 0o644); err != nil {
		_ = os.Remove(name)
		return err
	}
	if err := os.Rename(name, path); err != nil {
		_ = os.Remove(name)
		return err
	}
	return nil
}

// NodeVersionRequirement is DSH's `engines.node` range (apps/cli and the
// workspace root package.json of v0.2.3-alpha.3).
const NodeVersionRequirement = "^24.22.3 || >=26.13.1"

// nodeVersionSupported reports whether a `node --version` result satisfies
// NodeVersionRequirement (a test seam).
var nodeVersionSupported = SatisfiesNodeRequirement

var nodeVersionPattern = regexp.MustCompile(`^v?(\d+)\.(\d+)\.(\d+)`)

// SatisfiesNodeRequirement reports whether version (`v24.22.3`) satisfies
// NodeVersionRequirement.
func SatisfiesNodeRequirement(version string) bool {
	match := nodeVersionPattern.FindStringSubmatch(strings.TrimSpace(version))
	if match == nil {
		return false
	}
	major, _ := strconv.Atoi(match[1])
	minor, _ := strconv.Atoi(match[2])
	patch, _ := strconv.Atoi(match[3])
	atLeast := func(a, b, c int) bool {
		if major != a {
			return major > a
		}
		if minor != b {
			return minor > b
		}
		return patch >= c
	}
	return (major == 24 && atLeast(24, 22, 3)) || atLeast(26, 13, 1)
}

// ErrNodeUnavailable classifies host Node lookup failures.
var ErrNodeUnavailable = errors.New("ptc-runtime-node: the Node.js runtime is unavailable")

var nodeVersions sync.Map // path → version string

// LocateNode finds the user's `node` on the host PATH and checks it against
// NodeVersionRequirement. Failures wrap ErrNodeUnavailable.
func LocateNode() (string, error) {
	path, err := exec.LookPath("node")
	if err != nil {
		return "", fmt.Errorf("%w: node was not found on PATH (requires Node.js %s)", ErrNodeUnavailable, NodeVersionRequirement)
	}
	if abs, err := filepath.Abs(path); err == nil {
		path = abs
	}
	version, ok := nodeVersions.Load(path)
	if !ok {
		probe, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		command := exec.CommandContext(probe, path, "--version")
		command.Env = startupEnvironment()
		out, err := command.Output()
		if err != nil {
			return "", fmt.Errorf("%w: %s --version failed: %v", ErrNodeUnavailable, path, err)
		}
		version = strings.TrimSpace(string(out))
		nodeVersions.Store(path, version)
	}
	if !nodeVersionSupported(version.(string)) {
		return "", fmt.Errorf("%w: Node.js %s at %s does not satisfy the required version %s", ErrNodeUnavailable, version, path, NodeVersionRequirement)
	}
	return path, nil
}

// startupEnvironment keeps only the native startup variables a host-side
// Node helper needs.
func startupEnvironment() []string {
	var env []string
	for _, entry := range os.Environ() {
		key, _, ok := strings.Cut(entry, "=")
		if ok && STARTUP_ENVIRONMENT_NAMES[strings.ToUpper(key)] {
			env = append(env, entry)
		}
	}
	return env
}
