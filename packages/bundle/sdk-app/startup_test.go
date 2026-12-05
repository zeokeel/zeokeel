// The SDK profile's command line: help starts no transport, and a successful
// parse publishes the readiness service the JSON-RPC server waits for.

package sdkapp

import (
	"bytes"
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/boot/cmdline"
)

// startupHarness provides the launcher facts an app row needs.
type startupHarness struct {
	stdin *strings.Reader
	exit  []int
	ready bool
}

func (h *startupHarness) appExit(code int) { h.exit = append(h.exit, code) }

func (h *startupHarness) onReady(listener func()) func() {
	h.ready = true
	listener()
	return func() {}
}

type readySignal struct{ harness *startupHarness }

func (r readySignal) OnReady(listener func()) func() { return r.harness.onReady(listener) }

type appStdin struct{ reader *strings.Reader }

func (s appStdin) ReadableEnded() bool { return true }

func (s appStdin) OnceEnd(listener func()) func() { listener(); return func() {} }

// mountStartup mounts the plugin over a controlled cmdline.
func mountStartup(t *testing.T, args []string, profile string) (cordis.Context, *startupHarness) {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	harness := &startupHarness{stdin: strings.NewReader("")}
	if err := cmdline.ProvideCmdline(root, cmdline.CmdlineHost{
		Args:  args,
		Exit:  harness.appExit,
		Ready: readySignal{harness: harness},
	}); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	restore := cmdline.SetInternals(cmdline.Streams{Stdin: appStdin{reader: harness.stdin}, Stdout: &stdout, Stderr: &stderr})
	t.Cleanup(restore)
	config := map[string]any{}
	if profile != "" {
		config["profile"] = profile
	}
	if _, err := root.Plugin(&Plugin{}, config); err != nil {
		t.Fatal(err)
	}
	return root, harness
}

func TestStartupPublishesReadiness(t *testing.T) {
	root, _ := mountStartup(t, nil, "sdk")
	startup, ok := cordis.Get(root, SDKAppStartupKey)
	if !ok || startup == nil || !startup.Accepted {
		t.Fatal("sdkAppStartup was not published")
	}
}

func TestStartupHelpExitsWithoutPublishing(t *testing.T) {
	for _, flag := range []string{"-h", "--help"} {
		root, harness := mountStartup(t, []string{flag}, "custom-sdk")
		if _, ok := cordis.Get(root, SDKAppStartupKey); ok {
			t.Fatalf("%s published readiness", flag)
		}
		if len(harness.exit) != 1 || harness.exit[0] != 0 {
			t.Fatalf("%s exit = %v", flag, harness.exit)
		}
	}
}

func TestStartupRejectsUnknownOptions(t *testing.T) {
	root, harness := mountStartup(t, []string{"--nope"}, "")
	if _, ok := cordis.Get(root, SDKAppStartupKey); ok {
		t.Fatal("unknown option published readiness")
	}
	if len(harness.exit) != 1 || harness.exit[0] != 1 {
		t.Fatalf("exit = %v", harness.exit)
	}
}

func TestHelpRendersTheSelectedProfile(t *testing.T) {
	help := SDKHelp("sdk-minimal")
	if !strings.Contains(help, "dsh --profile sdk-minimal") ||
		!strings.Contains(help, "Serve DeepSeek Harness SDK clients over stdio JSON-RPC.") {
		t.Fatalf("help = %q", help)
	}
}
