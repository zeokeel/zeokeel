// Port of DSH packages/boot/plugin-manager/src/types.ts: the Events interface
// entries `plugin-manager/install-log`, `plugin-manager/install-state` and
// `plugin-manager/update-state`, with their payload types, and the announce
// sites of src/index.ts.
//
// DSH's install and update flow is a pnpm run: `installBundle` announces
// `installing` once per registry attempt around the run, streams the run's
// output as `install-log` chunks, and announces `applying` once the bundle is
// about to load; `updateBundle` announces `checking` first and then each step it
// reaches. This build runs no package manager (HANDOFF §7 D6), so the one
// install path it has — the product-decision refusal — announces what DSH
// announces when its installer cannot run at all: the attempt that would have
// been asked, and one failing run carrying the diagnostic. `updateBundle`
// announces `checking` exactly as DSH does before its own refusal, and no later
// step, because nothing is removed or installed.
//
// See PARITY.md → Deviations 10 for the observable consequence per event.

package pluginmanager

import (
	"crypto/rand"
	"encoding/json"
	"fmt"
)

// Event names (DSH `declare module '@deepseek-ai/cordis' { interface Events }`).
const (
	// InstallLogEvent carries one chunk of an installation run's output.
	InstallLogEvent = "plugin-manager/install-log"
	// InstallStateEvent carries the Host phase an installation moved to.
	InstallStateEvent = "plugin-manager/install-state"
	// UpdateStateEvent carries the step an update moved to.
	UpdateStateEvent = "plugin-manager/update-state"
)

// The Host phases of one installation (DSH PluginInstallProgress['phase']).
const (
	// InstallPhaseInstalling is announced once per registry the installation asks.
	InstallPhaseInstalling = "installing"
	// InstallPhaseCancelling is announced once when cancellation is accepted.
	InstallPhaseCancelling = "cancelling"
	// InstallPhaseApplying is announced once before the installed bundle loads.
	InstallPhaseApplying = "applying"
)

// The steps of one update (DSH PluginUpdateStep).
const (
	UpdateStepChecking   = "checking"
	UpdateStepRemoving   = "removing"
	UpdateStepInstalling = "installing"
	UpdateStepRestoring  = "restoring"
)

// The streams an install-log chunk can come from.
const (
	StreamStdout = "stdout"
	StreamStderr = "stderr"
)

// PluginInstallProgress is the `plugin-manager/install-state` payload: the
// request id and the phase it entered, with the registry attempt while
// installing.
type PluginInstallProgress struct {
	// RequestID is the installation the phase belongs to.
	RequestID string `json:"requestId"`
	// Phase is one of the InstallPhase constants.
	Phase string `json:"phase"`
	// Attempt is present with `installing`: the registry this attempt asks, its
	// one-based position, and how many the installation may ask.
	Attempt *InstallAttempt `json:"attempt,omitempty"`
}

// InstallAttempt is the registry an installing phase asks (DSH
// PluginInstallProgress['attempt']).
type InstallAttempt struct {
	// Registry is the registry asked; nil is a publisher-defined default
	// registry (DSH `Registry` is `string | null`).
	Registry *string `json:"registry"`
	// Index is the one-based position of this attempt.
	Index int `json:"index"`
	// Total is how many registries the installation may ask.
	Total int `json:"total"`
}

// PluginUpdateProgress is the `plugin-manager/update-state` payload.
type PluginUpdateProgress struct {
	// RequestID is the update the step belongs to.
	RequestID string `json:"requestId"`
	// Step is one of the UpdateStep constants.
	Step string `json:"step"`
}

// PluginInstallLogChunk is the `plugin-manager/install-log` payload: one chunk
// of a run's output and the run it belongs to.
type PluginInstallLogChunk struct {
	// RequestID is the installation the run belongs to; absent when its caller
	// supplied no request id.
	RequestID string `json:"requestId,omitempty"`
	// JobID identifies the run the chunk belongs to.
	JobID string `json:"jobId"`
	// Argv is the command line the run executes.
	Argv []string `json:"argv"`
	// Cwd is the directory the run executes in: the profile directory.
	Cwd string `json:"cwd"`
	// Stream is the stream the chunk came from (`stdout` or `stderr`).
	Stream string `json:"stream"`
	// Text is the chunk's text.
	Text string `json:"text"`
	// ExitCode is present on the chunk that ends a run: its exit code, or nil
	// when the run ended without one. ExitCodeSet distinguishes that trailing
	// `null` from a chunk mid-run, which carries no `exitCode` key at all.
	ExitCode    *int
	ExitCodeSet bool
}

// MarshalJSON writes DSH's field order and the optional `exitCode` key.
func (c PluginInstallLogChunk) MarshalJSON() ([]byte, error) {
	if c.ExitCodeSet {
		// The chunk that ends a run carries its exit code, `null` when the run
		// ended without one; a chunk mid-run carries no such key at all.
		return json.Marshal(struct {
			RequestID string   `json:"requestId,omitempty"`
			JobID     string   `json:"jobId"`
			Argv      []string `json:"argv"`
			Cwd       string   `json:"cwd"`
			Stream    string   `json:"stream"`
			Text      string   `json:"text"`
			ExitCode  *int     `json:"exitCode"`
		}{c.RequestID, c.JobID, c.Argv, c.Cwd, c.Stream, c.Text, c.ExitCode})
	}
	return json.Marshal(struct {
		RequestID string   `json:"requestId,omitempty"`
		JobID     string   `json:"jobId"`
		Argv      []string `json:"argv"`
		Cwd       string   `json:"cwd"`
		Stream    string   `json:"stream"`
		Text      string   `json:"text"`
	}{c.RequestID, c.JobID, c.Argv, c.Cwd, c.Stream, c.Text})
}

// emitInstallState announces one Host phase of an installation. DSH's announce
// is silent without a request id, because the progress names one.
func (m *PluginManager) emitInstallState(progress PluginInstallProgress) {
	if progress.RequestID == "" {
		return
	}
	m.ctx.Emit(InstallStateEvent, progress)
}

// emitInstallLog announces one chunk of an installation run. DSH emits chunks
// even when the caller supplied no request id.
func (m *PluginManager) emitInstallLog(chunk PluginInstallLogChunk) {
	m.ctx.Emit(InstallLogEvent, chunk)
}

// emitUpdateState announces one step of an update; like the install phase, a
// progress without a request id is not announced.
func (m *PluginManager) emitUpdateState(progress PluginUpdateProgress) {
	if progress.RequestID == "" {
		return
	}
	m.ctx.Emit(UpdateStateEvent, progress)
}

// installRunArgs is DSH's `['pnpm', 'add', spec, …saveExact, …registryArguments]`:
// the command line the refused installation names.
func installRunArgs(spec string, options *InstallBundleOptions, registry *string) []string {
	argv := []string{"pnpm", "add", spec}
	if options != nil && options.SaveExact {
		argv = append(argv, "--save-exact")
	}
	if registry != nil {
		argv = append(argv, "--registry="+*registry)
	}
	return argv
}

// newJobID is crypto.randomUUID: the run id an install-log chunk names.
func newJobID() string {
	var bytes [16]byte
	_, _ = rand.Read(bytes[:])
	bytes[6] = bytes[6]&0x0f | 0x40
	bytes[8] = bytes[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", bytes[0:4], bytes[4:6], bytes[6:8], bytes[8:10], bytes[10:16])
}
