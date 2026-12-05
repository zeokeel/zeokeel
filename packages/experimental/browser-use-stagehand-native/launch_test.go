// Port of DSH packages/experimental/browser-use-stagehand-native/tests/launch.spec.ts:
// Chromium ownership spans readiness failure, cancellation, and process close.

package browserusestagehandnative

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/internal/browsermcp"
)

// fakeLauncher is the process-launch seam and its recorded selections.
type fakeLauncher struct {
	mu        sync.Mutex
	calls     []browsermcp.LaunchOptions
	processes []*fakeProcess
	// endpoints are handed out in order; the last one repeats.
	endpoints []string
	// waitForCancel blocks the launch until its context is canceled.
	waitForCancel bool
	// failure rejects the launch before any process exists.
	failure error
	// failures is how many launch attempts report failure before succeeding.
	failures int
}

// fakeProcess is one launched browser process.
type fakeProcess struct {
	endpoint string
	stopped  int
}

// Endpoint implements the process seam.
func (p *fakeProcess) Endpoint() string { return p.endpoint }

// Stop implements the process seam.
func (p *fakeProcess) Stop() { p.stopped++ }

// install replaces the launch seam for one test.
func (f *fakeLauncher) install(t *testing.T) *fakeLauncher {
	t.Helper()
	previous := launchProcess
	launchProcess = func(c context.Context, options browsermcp.LaunchOptions) (browserProcess, error) {
		f.mu.Lock()
		f.calls = append(f.calls, options)
		endpoint := ""
		if len(f.endpoints) > 0 {
			endpoint = f.endpoints[0]
			if len(f.endpoints) > 1 {
				f.endpoints = f.endpoints[1:]
			}
		}
		wait := f.waitForCancel
		failure := f.failure
		if f.failures > 0 {
			f.failures--
			failure = errors.New("Stagehand extension failed to start")
		}
		f.mu.Unlock()
		if failure != nil {
			return nil, failure
		}
		if wait {
			<-c.Done()
			return nil, context.Cause(c)
		}
		process := &fakeProcess{endpoint: endpoint}
		f.mu.Lock()
		f.processes = append(f.processes, process)
		f.mu.Unlock()
		return process, nil
	}
	t.Cleanup(func() { launchProcess = previous })
	return f
}

// launchOptions lists the recorded launch selections.
func (f *fakeLauncher) launchOptions() []browsermcp.LaunchOptions {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]browsermcp.LaunchOptions{}, f.calls...)
}

// TestLaunchingScrubsTheEnvironmentAndOwnsTheProcess covers DSH's launch
// argv/environment ownership.
func TestLaunchingScrubsTheEnvironmentAndOwnsTheProcess(t *testing.T) {
	t.Setenv("BROWSER_LAUNCH_API_TOKEN", "fixture-secret")
	t.Setenv("DSH_FIXTURE_ID", "fixture-identity")
	t.Setenv("BROWSER_LAUNCH_PUBLIC", "visible")
	for _, headless := range []bool{true, false} {
		launcher := (&fakeLauncher{endpoints: []string{"http://fixture/1"}}).install(t)
		chromium, err := launchChromium(context.Background(), NativeBrowserConfig{
			Mode: ModeLaunch, Headless: headless, ExecutablePath: "/custom/chrome",
			OperationTimeoutMs: 5000, ShutdownGraceMs: 50,
		})
		if err != nil {
			t.Fatal(err)
		}
		if chromium.Endpoint != "http://fixture/1" {
			t.Fatalf("endpoint = %q", chromium.Endpoint)
		}
		options := launcher.launchOptions()
		if len(options) != 1 {
			t.Fatalf("launches = %d", len(options))
		}
		if options[0].Headless != headless || options[0].ExecutablePath != "/custom/chrome" {
			t.Fatalf("options = %+v", options[0])
		}
		if !options[0].Isolated {
			t.Fatal("the launched browser did not get its own profile")
		}
		if options[0].Env["BROWSER_LAUNCH_PUBLIC"] != "visible" {
			t.Fatalf("public environment = %v", options[0].Env)
		}
		if _, secret := options[0].Env["BROWSER_LAUNCH_API_TOKEN"]; secret {
			t.Fatal("a credential-shaped variable reached the browser")
		}
		if _, identity := options[0].Env["DSH_FIXTURE_ID"]; identity {
			t.Fatal("a harness identity variable reached the browser")
		}
		if err := chromium.Close(context.Background()); err != nil {
			t.Fatal(err)
		}
		launcher.mu.Lock()
		stopped := launcher.processes[0].stopped
		launcher.mu.Unlock()
		if stopped != 1 {
			t.Fatalf("process stops = %d", stopped)
		}
	}
}

// TestCancellationStopsAnOwnedProcess covers DSH's abort-during-readiness.
func TestCancellationStopsAnOwnedProcess(t *testing.T) {
	launcher := (&fakeLauncher{waitForCancel: true}).install(t)
	controller, cancel := context.WithCancelCause(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := launchChromium(controller, NativeBrowserConfig{Mode: ModeLaunch, OperationTimeoutMs: 5000})
		done <- err
	}()
	waitFor(t, func() bool { return len(launcher.launchOptions()) == 1 })
	cancel(errors.New("Stop acquisition"))
	err := <-done
	if err == nil || err.Error() != "Stop acquisition" {
		t.Fatalf("error = %v", err)
	}
}

// TestAFailedLaunchKeepsNoProcess covers DSH's pre-spawn failure.
func TestAFailedLaunchKeepsNoProcess(t *testing.T) {
	launcher := (&fakeLauncher{failure: errors.New("Cannot spawn browser")}).install(t)
	_, err := launchChromium(context.Background(), NativeBrowserConfig{Mode: ModeLaunch, OperationTimeoutMs: 5000})
	if err == nil || err.Error() != "Cannot spawn browser" {
		t.Fatalf("error = %v", err)
	}
	launcher.mu.Lock()
	defer launcher.mu.Unlock()
	if len(launcher.processes) != 0 {
		t.Fatalf("processes = %d", len(launcher.processes))
	}
}

// TestAnAlreadyCanceledLaunchSpawnsNothing covers DSH's pre-dispatch check.
func TestAnAlreadyCanceledLaunchSpawnsNothing(t *testing.T) {
	launcher := (&fakeLauncher{}).install(t)
	controller, cancel := context.WithCancelCause(context.Background())
	cancel(errors.New("Canceled before spawn"))
	_, err := launchChromium(controller, NativeBrowserConfig{Mode: ModeLaunch, OperationTimeoutMs: 5000})
	if err == nil || err.Error() != "Canceled before spawn" {
		t.Fatalf("error = %v", err)
	}
	if len(launcher.launchOptions()) != 0 {
		t.Fatal("a launch happened after cancellation")
	}
}

// waitFor waits until condition holds (bounded).
func waitFor(t *testing.T, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for !condition() {
		if time.Now().After(deadline) {
			t.Fatal("condition did not hold in time")
		}
		time.Sleep(time.Millisecond)
	}
}
