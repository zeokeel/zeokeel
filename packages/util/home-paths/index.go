// Port of DSH packages/util/home-paths/src/index.ts.
//
// Shared filesystem path helpers for harness user data.

package homepaths

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// DshHomeDirName is the directory name for the default harness home under the
// OS home. PRODUCT DEVIATION (PARITY.md): DSH uses ".dsh".
const DshHomeDirName = ".zeokeel"

// DefaultDshHomeDisplay is the stable user-facing display form for the default
// harness home.
const DefaultDshHomeDisplay = "~/" + DshHomeDirName

// DshHomeEnv is the environment variable that overrides the default harness
// home. PRODUCT DEVIATION (PARITY.md): DSH reads DSH_HOME.
const DshHomeEnv = "ZEOKEEL_HOME"

// AgentsHomeDirName is the directory name for the default shared agent
// configuration root under the OS home.
const AgentsHomeDirName = ".agents"

// DefaultAgentsHomeDisplay is the stable user-facing display form for the
// default shared agent configuration root.
const DefaultAgentsHomeDisplay = "~/" + AgentsHomeDirName

// AgentsHomeEnv is the environment variable that overrides the default shared
// agent configuration root.
const AgentsHomeEnv = "DSH_AGENTS_HOME"

// Env reads one environment variable; the boolean reports presence.
// A nil Env reads the process environment.
type Env func(name string) (string, bool)

func lookup(env Env, name string) (string, bool) {
	if env == nil {
		return os.LookupEnv(name)
	}
	return env(name)
}

// MapEnv adapts a map to Env (a test convenience mirroring DSH's env records).
func MapEnv(values map[string]string) Env {
	return func(name string) (string, bool) {
		value, ok := values[name]
		return value, ok
	}
}

func homedir() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return home
}

func resolvePath(path string) string {
	abs, err := filepath.Abs(path)
	if err != nil {
		return filepath.Clean(path)
	}
	return abs
}

// CanonicalizeWatchPath gives a native filesystem watcher one canonical
// spelling of a path, even when its final components do not exist yet. The
// deepest existing ancestor is resolved through symlink evaluation; when a
// suffix is missing, that ancestor is also proved to be an enumerable
// directory before the suffix is restored.
func CanonicalizeWatchPath(path string) (string, error) {
	current := resolvePath(path)
	var missing []string
	for {
		canonical, err := filepath.EvalSymlinks(current)
		if err == nil {
			if len(missing) > 0 {
				// The resolved ancestor must be an enumerable directory.
				directory, openErr := os.Open(canonical)
				if openErr != nil {
					return "", openErr
				}
				_, readErr := directory.ReadDir(1)
				_ = directory.Close()
				if readErr != nil && !errors.Is(readErr, io.EOF) {
					return "", readErr
				}
			}
			parts := []string{canonical}
			for i := len(missing) - 1; i >= 0; i-- {
				parts = append(parts, missing[i])
			}
			return filepath.Join(parts...), nil
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return "", err
		}
		parent := filepath.Dir(current)
		if parent == current {
			return "", err
		}
		missing = append(missing, filepath.Base(current))
		current = parent
	}
}

// DefaultDshHome resolves the default harness home.
func DefaultDshHome() string {
	return filepath.Join(homedir(), DshHomeDirName)
}

// DefaultAgentsHome resolves the default shared agent configuration root.
func DefaultAgentsHome() string {
	return filepath.Join(homedir(), AgentsHomeDirName)
}

// ExpandHomePath expands supported tilde prefixes (`~`, `~/`, `~\`) against
// the operating-system home; any other value is returned unchanged.
func ExpandHomePath(path string) string {
	if path == "~" {
		return homedir()
	}
	if strings.HasPrefix(path, "~/") || strings.HasPrefix(path, `~\`) {
		return filepath.Join(homedir(), path[2:])
	}
	return path
}

// resolveRoot resolves one user-data root from an explicit path, an
// environment override, and a default. An empty configured value means "not
// configured" (Go has no undefined).
func resolveRoot(configured string, env Env, envName string, fallback func() string) string {
	selected := configured
	if selected == "" {
		if fromEnv, ok := lookup(env, envName); ok && strings.TrimSpace(fromEnv) != "" {
			selected = fromEnv
		} else {
			selected = fallback()
		}
	}
	return resolvePath(ExpandHomePath(selected))
}

func rootDisplay(resolvedRoot, defaultRoot, defaultLabel, envName string) string {
	if resolvedRoot == resolvePath(defaultRoot) {
		return defaultLabel
	}
	return "$" + envName
}

// ResolveDshHome resolves the single-root harness home.
//
// Precedence, highest first: an explicit configured path, $ZEOKEEL_HOME, then
// ~/.zeokeel. An empty or whitespace-only $ZEOKEEL_HOME is treated as unset.
func ResolveDshHome(configured string, env Env) string {
	return resolveRoot(configured, env, DshHomeEnv, DefaultDshHome)
}

// ResolveAgentsHome resolves the shared agent configuration root.
//
// Precedence, highest first: an explicit configured path, $DSH_AGENTS_HOME,
// then ~/.agents. An empty or whitespace-only $DSH_AGENTS_HOME is treated as
// unset.
func ResolveAgentsHome(configured string, env Env) string {
	return resolveRoot(configured, env, AgentsHomeEnv, DefaultAgentsHome)
}

// DshHomePath joins path segments onto the resolved harness home. It
// addresses the existing top-level entries (sessions/, storages/, profiles/,
// .credentials.yaml, ...); a new path uses DshPath with its category.
func DshHomePath(segments ...string) string {
	return filepath.Join(append([]string{ResolveDshHome("", nil)}, segments...)...)
}

// DshHomePathIn is DshHomePath under an explicit harness home, for a host that
// already resolved the home it boots (DSH's `dshHomePath` service is the
// home-paths function itself, which resolves $DSH_HOME at every call).
func DshHomePathIn(dshHome string, segments ...string) string {
	return filepath.Join(append([]string{dshHome}, segments...)...)
}

// DshCachePath joins path segments onto the resolved home's `cache`
// directory without creating it.
func DshCachePath(segments ...string) string {
	return DshPath(CategoryCache, segments...)
}

// DshCachePathIn is DshCachePath with an explicit home override (DSH's
// `dshCachePath({ dshHome }, ...segments)` overload); an empty home uses the
// default resolution.
func DshCachePathIn(dshHome string, segments ...string) string {
	return DshPathIn(DshPathLocation{Category: CategoryCache, DshHome: dshHome}, segments...)
}

// DshHomeCategory is a category directory under the harness home, named after
// the XDG Base Directory kinds:
//
//   - config: files a person writes or edits to configure the harness.
//   - data: durable records whose loss loses user work, sign-ins, or
//     installed software.
//   - state: records that persist across runs but whose loss only resets
//     history or derived indexes.
//   - cache: content that can be rebuilt or downloaded again.
//   - backup: backup archives the harness writes.
type DshHomeCategory string

// The DSH home categories.
const (
	CategoryConfig DshHomeCategory = "config"
	CategoryData   DshHomeCategory = "data"
	CategoryState  DshHomeCategory = "state"
	CategoryCache  DshHomeCategory = "cache"
	CategoryBackup DshHomeCategory = "backup"
)

// DshPathLocation is a category directory under an explicitly configured
// harness home.
type DshPathLocation struct {
	// Category directory to join under.
	Category DshHomeCategory
	// DshHome is the explicit harness-home override; empty uses
	// $ZEOKEEL_HOME, then ~/.zeokeel.
	DshHome string
}

// DshPath joins path segments onto one category directory of the harness
// home without creating it. An owner passes its own directory name, normally
// its package name without the `@deepseek-ai/dsh-` prefix, as the first
// segment.
func DshPath(category DshHomeCategory, segments ...string) string {
	return DshPathIn(DshPathLocation{Category: category}, segments...)
}

// DshPathIn is DshPath with an explicit home override.
func DshPathIn(location DshPathLocation, segments ...string) string {
	parts := append([]string{ResolveDshHome(location.DshHome, nil), string(location.Category)}, segments...)
	return filepath.Join(parts...)
}

// DshHomeDisplay describes a resolved harness home symbolically: `~/.zeokeel`
// for the default home, otherwise `$ZEOKEEL_HOME`.
func DshHomeDisplay(resolvedHome string) string {
	return rootDisplay(resolvedHome, DefaultDshHome(), DefaultDshHomeDisplay, DshHomeEnv)
}

// AgentsHomeDisplay describes a resolved shared agent configuration root
// symbolically: `~/.agents` for the default root, otherwise
// `$DSH_AGENTS_HOME`.
func AgentsHomeDisplay(resolvedHome string) string {
	return rootDisplay(resolvedHome, DefaultAgentsHome(), DefaultAgentsHomeDisplay, AgentsHomeEnv)
}
