// Port of DSH packages/util/launch-environment/src/index.ts.
//
// Immutable launch-time environment snapshot that records which layer
// supplied each value. Harness consumers resolve through it instead of a
// flattened process environment; launchers may still materialize accepted
// values for config expressions and third-party libraries.

package launchenvironment

import (
	"os"
	"runtime"
	"slices"
	"strings"

	cordis "github.com/zeokeel/zeokeel-kernel"
)

// LaunchEnvironmentSource says which layer supplied a value, from most to
// least trusted: the environment this process inherited, the invoking
// directory's `.env`, the Harness home's `.env`.
type LaunchEnvironmentSource string

// Launch environment layers.
const (
	SourceProcess    LaunchEnvironmentSource = "process"
	SourceProjectEnv LaunchEnvironmentSource = "project-env"
	SourceUserEnv    LaunchEnvironmentSource = "user-env"
)

// sourceOrder is the layer order, most trusted first.
var sourceOrder = []LaunchEnvironmentSource{SourceProcess, SourceProjectEnv, SourceUserEnv}

// LaunchEnvironmentEntry is one resolved variable and the layer it came from.
type LaunchEnvironmentEntry struct {
	// Value is the value as the layer supplied it; may be empty, which each
	// owner judges for itself.
	Value string `json:"value"`
	// Source is the layer that supplied it.
	Source LaunchEnvironmentSource `json:"source"`
	// Path is the absolute path of the file that supplied it; empty (DSH:
	// absent) for `process`.
	Path string `json:"path,omitempty"`
}

// LaunchEnvironmentSnapshot is the frozen environment of one launch.
// Construct it through CreateLaunchEnvironmentSnapshot; nothing mutates it
// afterwards, so a later chdir, workspace switch, or resumed session observes
// the same values a consumer resolved at boot.
type LaunchEnvironmentSnapshot interface {
	// Get resolves one name across every layer, most trusted first; false
	// when no layer supplies it.
	Get(name string) (LaunchEnvironmentEntry, bool)
	// GetFrom resolves one name only from sources, retaining canonical trust
	// order; omitted layers are unreachable.
	GetFrom(name string, sources []LaunchEnvironmentSource) (LaunchEnvironmentEntry, bool)
}

// goos is the platform seam for lookupKey.
var goos = runtime.GOOS

// lookupKey is the map key one variable name resolves under. Windows treats
// environment names case-insensitively; every other platform does not.
func lookupKey(name string) string {
	if goos == "windows" {
		return strings.ToUpper(name)
	}
	return name
}

// LaunchEnvironmentLayerInput is one layer's raw contents, as
// CreateLaunchEnvironmentSnapshot receives them.
type LaunchEnvironmentLayerInput struct {
	Source LaunchEnvironmentSource
	// Path is the absolute path of the file behind this layer; empty for
	// `process`.
	Path   string
	Values map[string]string
}

type snapshotLayer struct {
	path   string
	values map[string]string
}

type snapshot struct {
	bySource map[LaunchEnvironmentSource]snapshotLayer
}

// CreateLaunchEnvironmentSnapshot builds the snapshot from each layer's
// contents. Layers may come in any order; the result searches them by
// canonical trust order. Every layer is copied so later mutations cannot
// change the snapshot, and names fold on Windows so case variants cannot
// split precedence; POSIX remains exact.
func CreateLaunchEnvironmentSnapshot(layers []LaunchEnvironmentLayerInput) LaunchEnvironmentSnapshot {
	s := &snapshot{bySource: map[LaunchEnvironmentSource]snapshotLayer{}}
	for _, layer := range layers {
		values := make(map[string]string, len(layer.Values))
		for name, value := range layer.Values {
			values[lookupKey(name)] = value
		}
		s.bySource[layer.Source] = snapshotLayer{path: layer.Path, values: values}
	}
	return s
}

func (s *snapshot) Get(name string) (LaunchEnvironmentEntry, bool) {
	return s.GetFrom(name, sourceOrder)
}

func (s *snapshot) GetFrom(name string, sources []LaunchEnvironmentSource) (LaunchEnvironmentEntry, bool) {
	key := lookupKey(name)
	for _, source := range sourceOrder {
		if !slices.Contains(sources, source) {
			continue
		}
		layer, ok := s.bySource[source]
		if !ok {
			continue
		}
		value, ok := layer.values[key]
		if !ok {
			continue
		}
		return LaunchEnvironmentEntry{Value: value, Source: source, Path: layer.path}, true
	}
	return LaunchEnvironmentEntry{}, false
}

// DshLaunchEnvironmentKey is the context slot the launcher fills with this
// run's snapshot before any config entry mounts (DSH
// DSH_LAUNCH_ENVIRONMENT_KEY).
const DshLaunchEnvironmentKey = "launchEnvironment"

// LaunchEnvironmentKey resolves the launcher-owned snapshot; absent in
// compositions the product CLI did not boot.
var LaunchEnvironmentKey = cordis.NewServiceKey[LaunchEnvironmentSnapshot](DshLaunchEnvironmentKey)

// ProcessEnvironment returns the inherited process environment as a map
// (DSH `process.env`).
func ProcessEnvironment() map[string]string {
	environ := os.Environ()
	values := make(map[string]string, len(environ))
	for _, entry := range environ {
		// Windows per-drive entries start with '=' ("=C:=C:\\"); the name
		// ends at the first '=' after the first character.
		if index := strings.Index(entry[min(1, len(entry)):], "="); index >= 0 {
			cut := index + min(1, len(entry))
			values[entry[:cut]] = entry[cut+1:]
		}
	}
	return values
}

// LaunchEnvironmentOf returns the launcher's snapshot, or the inherited
// environment (snapshotted now) as the sole layer when the host provided none.
func LaunchEnvironmentOf(ctx cordis.Context) LaunchEnvironmentSnapshot {
	if snapshot, ok := ctx.Get(LaunchEnvironmentKey); ok && snapshot != nil {
		return snapshot
	}
	return CreateLaunchEnvironmentSnapshot([]LaunchEnvironmentLayerInput{{Source: SourceProcess, Values: ProcessEnvironment()}})
}

// LaunchedThroughSsh detects SSH from non-empty SSH_CONNECTION or SSH_TTY
// inherited at launch. Project and user `.env` values never establish an SSH
// session.
func LaunchedThroughSsh(environment LaunchEnvironmentSnapshot) bool {
	for _, name := range []string{"SSH_CONNECTION", "SSH_TTY"} {
		if entry, ok := environment.GetFrom(name, []LaunchEnvironmentSource{SourceProcess}); ok && entry.Value != "" {
			return true
		}
	}
	return false
}
