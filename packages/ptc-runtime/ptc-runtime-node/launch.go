// Port of DSH packages/ptc-runtime/ptc-runtime-node/src/launch.ts.
//
// Select source or built bootstrap assets in the mounted execution world.
// ZeoKeel has only the built path: DSH's published `lib/process.js`,
// embedded verbatim (bootstrap.go) and materialized on the host before it is
// mapped into the execution world.

package ptcruntimenode

import (
	"errors"
	"fmt"
	"path/filepath"
	"strconv"

	"github.com/zeokeel/zeokeel/packages/fs/fs"
)

// Launch kinds (DSH `LaunchConfig.kind`).
const (
	LaunchNodeScript = "node-script"
	LaunchEmbedded   = "embedded"
)

// LaunchConfig is the deployment-owned worker invocation in the subprocess
// execution world (DSH `LaunchConfig`).
type LaunchConfig struct {
	// Kind is `node-script` (a separately installed Node executable and
	// JavaScript bootstrap) or `embedded` (the private PTC worker embedded
	// in a packaged executable).
	Kind string `json:"kind"`
	// Executable is the executable name or path resolved by the subprocess provider.
	Executable string `json:"executable"`
	// BootstrapPath is the absolute preinstalled bootstrap (node-script
	// only); nil maps this package's bootstrap into the execution world.
	BootstrapPath *string `json:"bootstrapPath,omitempty"`
}

// ResolveLaunch resolves the local carrier default or validates an explicit
// execution-world invocation. defaultExecutable is the local carrier's Node
// (DSH `process.execPath`; ZeoKeel: the user's `node` found on PATH).
func ResolveLaunch(config *LaunchConfig, defaultExecutable string) (LaunchConfig, error) {
	var launch LaunchConfig
	if config != nil {
		launch = *config
	} else {
		launch = LaunchConfig{Kind: LaunchNodeScript, Executable: defaultExecutable}
	}
	if launch.Executable == "" {
		return LaunchConfig{}, errors.New("ptc-runtime-node: launch.executable must be non-empty")
	}
	if launch.Kind == LaunchNodeScript && launch.BootstrapPath != nil && !filepath.IsAbs(*launch.BootstrapPath) && !isPosixAbs(*launch.BootstrapPath) {
		return LaunchConfig{}, errors.New("ptc-runtime-node: launch.bootstrapPath must be absolute")
	}
	return launch, nil
}

func isPosixAbs(path string) bool { return len(path) > 0 && path[0] == '/' }

// PathMapper is DSH `Pick<FileSystem, 'processPathFromHostPath'>`.
type PathMapper interface {
	ProcessPathFromHostPath(hostPath string) (string, bool)
}

var _ PathMapper = fs.FileSystem(nil)

// BootstrapArgs selects explicit arguments without inheriting host loader or
// inspector flags; they follow the resolved Node executable. hostBootstrap
// supplies the materialized host path of the embedded bootstrap.
func BootstrapArgs(files PathMapper, config LaunchConfig, maxMessageBytes float64, hostBootstrap func() (string, error)) ([]string, error) {
	limit := strconv.FormatFloat(maxMessageBytes, 'f', -1, 64)
	switch config.Kind {
	case LaunchEmbedded:
		return []string{limit}, nil
	case LaunchNodeScript:
		if config.BootstrapPath != nil {
			return []string{"--experimental-vm-modules", *config.BootstrapPath, limit}, nil
		}
		path, err := hostBootstrap()
		if err != nil {
			return nil, err
		}
		mapped, ok := files.ProcessPathFromHostPath(path)
		if !ok {
			return nil, fmt.Errorf("PTC runtime bootstrap is unavailable in the subprocess execution world: %s", path)
		}
		return []string{"--experimental-vm-modules", mapped, limit}, nil
	default:
		panic(fmt.Sprintf("unexpected launch kind: %s", config.Kind))
	}
}
