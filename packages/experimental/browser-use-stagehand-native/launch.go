// Port of DSH packages/experimental/browser-use-stagehand-native/src/launch.ts:
// own Chromium before CDP or native initialization can wait or fail.
//
// The process is owned here and the CDP connection is owned by the worker
// instance, so a canceled or failed operation can close the connection while
// the browser, its tabs, and its profile survive for a reconnect. Chromium is
// started by `internal/browsermcp` (the Go browser base) with a scrubbed child
// environment and an OS-allocated debugging port.

package browserusestagehandnative

import (
	"context"

	"github.com/zeokeel/zeokeel/internal/browsermcp"
	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
)

// OwnedChromium is the Chromium process and profile owned independently of the
// Stagehand worker (DSH `OwnedChromium`).
type OwnedChromium struct {
	// Endpoint is the CDP endpoint reported by this exact process.
	Endpoint string
	// Close kills the owned process and removes its profile.
	Close func(context.Context) error
}

// browserProcess is one launched browser process (DSH's Puppeteer Browser).
type browserProcess interface {
	// Endpoint is the CDP endpoint reported by this exact process.
	Endpoint() string
	// Stop kills the process and removes its profile.
	Stop()
}

// launchProcess starts one Chromium and returns its process handle. It is the
// package seam for the browser launcher, mirroring DSH's
// `@puppeteer/browsers` mock.
var launchProcess = func(c context.Context, options browsermcp.LaunchOptions) (browserProcess, error) {
	process, err := browsermcp.LaunchProcess(c, options)
	if err != nil {
		return nil, err
	}
	return process, nil
}

// scrubbedEnvironment is the child environment for an owned browser: the
// parent's minus credential-shaped and harness-identity names, plus the
// resolved proxy settings (DSH `scrubbedParentEnv()`).
var scrubbedEnvironment = subprocess.ScrubbedParentEnv

// launchChromium launches Chromium with a scrubbed environment and an
// OS-allocated debugging port (DSH `launchChromium`).
func launchChromium(c context.Context, config NativeBrowserConfig) (*OwnedChromium, error) {
	if err := waitError(c); err != nil {
		return nil, err
	}
	process, err := launchProcess(c, browsermcp.LaunchOptions{
		Headless:       config.Headless,
		ExecutablePath: config.ExecutablePath,
		Isolated:       true,
		StartupTimeout: config.OperationTimeout(),
		Env:            scrubbedEnvironment(),
	})
	if err != nil {
		if cause := context.Cause(c); cause != nil {
			return nil, cause
		}
		return nil, err
	}
	if cause := context.Cause(c); cause != nil {
		process.Stop()
		return nil, cause
	}
	return &OwnedChromium{
		Endpoint: process.Endpoint(),
		Close: func(context.Context) error {
			process.Stop()
			return nil
		},
	}, nil
}
