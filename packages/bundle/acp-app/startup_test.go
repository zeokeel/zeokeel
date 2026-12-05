// The ACP profile's command line: help starts no transport, and a successful
// parse publishes the readiness service the bridge waits for.

package acpapp

import (
	"bytes"
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/boot/cmdline"
)

type startupHarness struct {
	exit []int
}

func (h *startupHarness) appExit(code int) { h.exit = append(h.exit, code) }

type readySignal struct{}

func (readySignal) OnReady(listener func()) func() { listener(); return func() {} }

type appStdin struct{}

func (appStdin) ReadableEnded() bool { return true }

func (appStdin) OnceEnd(listener func()) func() { listener(); return func() {} }

func mountStartup(t *testing.T, args []string) (cordis.Context, *startupHarness) {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	harness := &startupHarness{}
	if err := cmdline.ProvideCmdline(root, cmdline.CmdlineHost{
		Args: args, Exit: harness.appExit, Ready: readySignal{},
	}); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	restore := cmdline.SetInternals(cmdline.Streams{Stdin: appStdin{}, Stdout: &stdout, Stderr: &stderr})
	t.Cleanup(restore)
	if _, err := root.Plugin(&Plugin{}, nil); err != nil {
		t.Fatal(err)
	}
	return root, harness
}

func TestStartupPublishesReadiness(t *testing.T) {
	root, _ := mountStartup(t, nil)
	startup, ok := cordis.Get(root, ACPAppStartupKey)
	if !ok || startup == nil || !startup.Accepted {
		t.Fatal("acpAppStartup was not published")
	}
}

func TestStartupHelpExitsWithoutPublishing(t *testing.T) {
	root, harness := mountStartup(t, []string{"--help"})
	if _, ok := cordis.Get(root, ACPAppStartupKey); ok {
		t.Fatal("help published readiness")
	}
	if len(harness.exit) != 1 || harness.exit[0] != 0 {
		t.Fatalf("exit = %v", harness.exit)
	}
	if !strings.Contains(ACPHelp(), "Serve automation clients over Agent Client Protocol stdio.") {
		t.Fatalf("help = %q", ACPHelp())
	}
}

func TestStartupRejectsUnknownOptions(t *testing.T) {
	root, harness := mountStartup(t, []string{"--nope"})
	if _, ok := cordis.Get(root, ACPAppStartupKey); ok {
		t.Fatal("unknown option published readiness")
	}
	if len(harness.exit) != 1 || harness.exit[0] != 1 {
		t.Fatalf("exit = %v", harness.exit)
	}
}
