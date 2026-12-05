// Port of the install/update progress announcements of DSH
// packages/boot/plugin-manager/src/index.ts: `installBundle`'s
// `plugin-manager/install-state` / `plugin-manager/install-log` sites and
// `updateBundle`'s `plugin-manager/update-state` site. This build runs no pnpm
// (HANDOFF §7 D6), so an installation announces the attempt it would have asked
// and one failing run, and an update announces `checking` only.

package pluginmanager

import (
	"encoding/json"
	"strings"
	"sync"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"
	"github.com/zeokeel/zeokeel/packages/api/gateway"
)

type capturedEvent struct {
	name    string
	payload any
}

// captureEvents listens for the three progress events on the fixture's root and
// returns the recordings in dispatch order.
func captureEvents(t *testing.T, f *managerFixture) func() []capturedEvent {
	t.Helper()
	var mu sync.Mutex
	var events []capturedEvent
	for _, name := range []string{InstallStateEvent, InstallLogEvent, UpdateStateEvent} {
		event := name
		if _, err := f.root.On(event, func(args []cordis.Value) cordis.EventResult {
			mu.Lock()
			defer mu.Unlock()
			var payload any
			if len(args) > 0 {
				payload = args[0]
			}
			events = append(events, capturedEvent{name: event, payload: payload})
			return cordis.Continue()
		}); err != nil {
			t.Fatal(err)
		}
	}
	return func() []capturedEvent {
		mu.Lock()
		defer mu.Unlock()
		return append([]capturedEvent(nil), events...)
	}
}

// The three event names are DSH's, and each payload marshals to DSH's field
// names in DSH's order.
func TestProgressEventWireShapes(t *testing.T) {
	if InstallLogEvent != "plugin-manager/install-log" || InstallStateEvent != "plugin-manager/install-state" ||
		UpdateStateEvent != "plugin-manager/update-state" {
		t.Fatalf("names %q %q %q", InstallLogEvent, InstallStateEvent, UpdateStateEvent)
	}
	registry := "https://registry.example.com/"
	exit := 0
	chunk := PluginInstallLogChunk{
		RequestID: "r", JobID: "j", Argv: []string{"pnpm", "add", "x"}, Cwd: "/p",
		Stream: StreamStdout, Text: "t", ExitCode: &exit, ExitCodeSet: true,
	}
	encoded, err := json.Marshal(chunk)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := string(encoded),
		`{"requestId":"r","jobId":"j","argv":["pnpm","add","x"],"cwd":"/p","stream":"stdout","text":"t","exitCode":0}`; got != want {
		t.Fatalf("chunk = %s, want %s", got, want)
	}
	// A run that ended without an exit code carries an explicit null, which a
	// chunk mid-run must not.
	ended := PluginInstallLogChunk{JobID: "j", Argv: []string{}, Cwd: "/p", Stream: StreamStderr, Text: "t", ExitCodeSet: true}
	if encoded, err = json.Marshal(ended); err != nil {
		t.Fatal(err)
	}
	if got, want := string(encoded), `{"jobId":"j","argv":[],"cwd":"/p","stream":"stderr","text":"t","exitCode":null}`; got != want {
		t.Fatalf("ended chunk = %s, want %s", got, want)
	}
	middle := PluginInstallLogChunk{JobID: "j", Argv: []string{}, Cwd: "/p", Stream: StreamStdout, Text: "t"}
	if encoded, err = json.Marshal(middle); err != nil {
		t.Fatal(err)
	}
	if got, want := string(encoded), `{"jobId":"j","argv":[],"cwd":"/p","stream":"stdout","text":"t"}`; got != want {
		t.Fatalf("mid-run chunk = %s, want %s", got, want)
	}
	if encoded, err = json.Marshal(PluginInstallProgress{
		RequestID: "r", Phase: InstallPhaseInstalling,
		Attempt: &InstallAttempt{Registry: &registry, Index: 1, Total: 2},
	}); err != nil {
		t.Fatal(err)
	}
	if got, want := string(encoded),
		`{"requestId":"r","phase":"installing","attempt":{"registry":"https://registry.example.com/","index":1,"total":2}}`; got != want {
		t.Fatalf("install state = %s, want %s", got, want)
	}
	if encoded, err = json.Marshal(PluginUpdateProgress{RequestID: "r", Step: UpdateStepChecking}); err != nil {
		t.Fatal(err)
	}
	if got, want := string(encoded), `{"requestId":"r","step":"checking"}`; got != want {
		t.Fatalf("update state = %s, want %s", got, want)
	}
}

// The progress payloads are what the browser receives: the three events are in
// `packages/api/remotes`' forwarding allowlist (`APIRemoteForwardedEvents`), so
// each payload has to be lossless JSON with only DSH's field names.
func TestProgressPayloadsAreForwardable(t *testing.T) {
	registry := "https://registry.example.com/"
	for _, c := range []struct {
		name  string
		value any
		want  []string
	}{
		{"install-log", PluginInstallLogChunk{
			RequestID: "r", JobID: "j", Argv: []string{"pnpm", "add", "x"}, Cwd: "/p",
			Stream: StreamStdout, Text: "t", ExitCodeSet: true,
		}, []string{`"requestId":"r"`, `"jobId":"j"`, `"stream":"stdout"`, `"exitCode":null`}},
		{"install-state", PluginInstallProgress{
			RequestID: "r", Phase: InstallPhaseInstalling,
			Attempt: &InstallAttempt{Registry: &registry, Index: 1, Total: 1},
		}, []string{`"requestId":"r"`, `"phase":"installing"`, `"attempt"`, `"total":1`}},
		{"update-state", PluginUpdateProgress{RequestID: "r", Step: UpdateStepChecking},
			[]string{`"requestId":"r"`, `"step":"checking"`}},
	} {
		if !gateway.IsRemoteJSONGoValue(c.value) {
			t.Errorf("%s is not lossless JSON", c.name)
			continue
		}
		encoded, err := json.Marshal(c.value)
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range c.want {
			if !strings.Contains(string(encoded), want) {
				t.Errorf("%s = %s, want %s", c.name, encoded, want)
			}
		}
	}
}

// A refused installation announces the registry attempt it would have asked and
// then the one failing run carrying the diagnostic, as DSH does when its
// installer cannot run at all; the answer names the registry it asked.
func TestInstallBundleAnnouncesTheAttemptAndItsFailingRun(t *testing.T) {
	f := newManagerFixture(t, fixtureOptions{})
	events := captureEvents(t, f)
	configured, err := f.manager.Registries()
	if err != nil {
		t.Fatal(err)
	}
	result, err := f.manager.InstallBundle("@deepseek-ai/dsh-foo", &InstallBundleOptions{RequestID: "req-1"})
	if err != nil {
		t.Fatal(err)
	}
	captured := events()
	if len(captured) != 2 || captured[0].name != InstallStateEvent || captured[1].name != InstallLogEvent {
		t.Fatalf("events %+v", captured)
	}
	state, ok := captured[0].payload.(PluginInstallProgress)
	if !ok || state.RequestID != "req-1" || state.Phase != InstallPhaseInstalling {
		t.Fatalf("install state %#v", captured[0].payload)
	}
	if state.Attempt == nil || state.Attempt.Index != 1 || state.Attempt.Total != 1 {
		t.Fatalf("attempt %#v", state.Attempt)
	}
	// This fixture configures no registry, and pnpm's own is unknown here, so
	// the plan is DSH's single publisher-defined entry (nil).
	if configured.Registry == nil {
		if state.Attempt.Registry != nil {
			t.Fatalf("attempt registry %v, want null", *state.Attempt.Registry)
		}
	} else if state.Attempt.Registry == nil || *state.Attempt.Registry != *configured.Registry {
		t.Fatalf("attempt registry %v, configured %v", state.Attempt.Registry, configured.Registry)
	}
	chunk, ok := captured[1].payload.(PluginInstallLogChunk)
	if !ok {
		t.Fatalf("install log %#v", captured[1].payload)
	}
	wantArgv := "pnpm add @deepseek-ai/dsh-foo"
	if configured.Registry != nil {
		wantArgv += " --registry=" + *configured.Registry
	}
	if strings.Join(chunk.Argv, " ") != wantArgv || chunk.Cwd != f.profile.Dir || chunk.Stream != StreamStderr ||
		chunk.Text != UnsupportedText || chunk.RequestID != "req-1" {
		t.Fatalf("chunk %+v", chunk)
	}
	if !chunk.ExitCodeSet || chunk.ExitCode != nil {
		t.Fatalf("exit code %v (set %v), want an explicit null", chunk.ExitCode, chunk.ExitCodeSet)
	}
	if len(chunk.JobID) != 36 || strings.Count(chunk.JobID, "-") != 4 {
		t.Fatalf("job id %q", chunk.JobID)
	}
	if result.Application != ApplicationFailed || result.Error == nil || result.Error.Code != CodeOperationError {
		t.Fatalf("result %+v", result)
	}
	if len(result.Registries) != 1 {
		t.Fatalf("registries %v", result.Registries)
	}
	if configured.Registry == nil {
		if result.Registries[0] != nil {
			t.Fatalf("registries %v, want one null entry", result.Registries)
		}
	} else if result.Registries[0] == nil || *result.Registries[0] != *configured.Registry {
		t.Fatalf("registries %v, configured %v", result.Registries, configured.Registry)
	}
}

// DSH rejects an invalid spec before the registry loop, so that refusal
// announces nothing and names no registry.
func TestInstallBundleAnnouncesNothingForAnInvalidSpec(t *testing.T) {
	f := newManagerFixture(t, fixtureOptions{})
	events := captureEvents(t, f)
	for _, spec := range []string{"   ", "-foo"} {
		result, err := f.manager.InstallBundle(spec, &InstallBundleOptions{RequestID: "req-2"})
		if err != nil {
			t.Fatal(err)
		}
		if result.Error == nil || result.Error.Code != CodeInvalidSpec || result.Registries != nil {
			t.Fatalf("%q: %+v", spec, result)
		}
	}
	if captured := events(); len(captured) != 0 {
		t.Fatalf("events %+v", captured)
	}
}

// An installation without a request id still streams its failing run, but
// announces no phase: DSH's phase announcement is silent without one.
func TestInstallBundleWithoutARequestIdStreamsOnlyTheRun(t *testing.T) {
	f := newManagerFixture(t, fixtureOptions{})
	events := captureEvents(t, f)
	if _, err := f.manager.InstallBundle("foo", nil); err != nil {
		t.Fatal(err)
	}
	captured := events()
	if len(captured) != 1 || captured[0].name != InstallLogEvent {
		t.Fatalf("events %+v", captured)
	}
	chunk := captured[0].payload.(PluginInstallLogChunk)
	if chunk.RequestID != "" || chunk.Argv[0] != "pnpm" || chunk.Argv[1] != "add" || chunk.Argv[2] != "foo" {
		t.Fatalf("chunk %+v", chunk)
	}
}

// `updateBundle` announces `checking` before it decides anything, so every
// refusal announces exactly that step and no later one.
func TestUpdateBundleAnnouncesCheckingOnly(t *testing.T) {
	f := newManagerFixture(t, fixtureOptions{})
	events := captureEvents(t, f)
	// Not an updatable target: DSH's `checking` has already been announced.
	result, err := f.manager.UpdateBundle("extra", "2.0.0", &UpdateBundleOptions{RequestID: "up-1"})
	if err != nil {
		t.Fatal(err)
	}
	// An updatable target reaches the product refusal, which still announces
	// `checking` and nothing after it.
	if result.Step != "check" || result.Result.Error == nil || result.Result.Error.Code != CodeOperationError {
		t.Fatalf("result %+v", result)
	}
	captured := events()
	if len(captured) != 1 || captured[0].name != UpdateStateEvent {
		t.Fatalf("events %+v", captured)
	}
	progress := captured[0].payload.(PluginUpdateProgress)
	if progress.RequestID != "up-1" || progress.Step != UpdateStepChecking {
		t.Fatalf("progress %+v", progress)
	}
	// Without a request id DSH announces nothing.
	if _, err := f.manager.UpdateBundle("unlisted", "2.0.0", nil); err != nil {
		t.Fatal(err)
	}
	if captured := events(); len(captured) != 1 {
		t.Fatalf("events %+v", captured)
	}
}
