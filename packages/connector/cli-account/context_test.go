// Port of DSH packages/connector/cli-account/tests/context.spec.ts.

package cliaccount

import (
	"context"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/session"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sp "github.com/zeokeel/zeokeel/packages/session/session-projection"
)

var fixtureCli = CliPathContext{Product: "Fixture", Program: "fixture-cli", Executable: "/opt/fixture/bin/fixture-cli"}

const fixtureRun = "Fixture CLI: run `fixture-cli` by its absolute path \"/opt/fixture/bin/fixture-cli\"; the bare name may resolve to another installation or to none."

var windowsCli = CliPathContext{Product: "Fixture", Program: "fixture-cli", Executable: `C:\Users\O'Brien\.dsh\fixture\fixture-cli.exe`}

const windowsRun = "Fixture CLI: run `fixture-cli` by its absolute path with the call operator, & 'C:\\Users\\O''Brien\\.dsh\\fixture\\fixture-cli.exe'; the bare name may resolve to another installation or to none."

func TestCliPathContextTextPosix(t *testing.T) {
	if got := CliPathContextText(fixtureCli, "darwin"); got != fixtureRun {
		t.Fatal(got)
	}
	scripts := fixtureCli
	scripts.Scripts = true
	want := fixtureRun + "\nScripts in the Fixture skill call `fixture-cli` by name; prefix only the commands that run them with PATH=\"/opt/fixture/bin:$PATH\", and never export PATH or run `fixture-cli` by name yourself."
	if got := CliPathContextText(scripts, "linux"); got != want {
		t.Fatal(got)
	}
}

func TestCliPathContextTextWindows(t *testing.T) {
	if got := CliPathContextText(windowsCli, "win32"); got != windowsRun {
		t.Fatal(got)
	}
	scripts := windowsCli
	scripts.Scripts = true
	want := windowsRun + "\nScripts in the Fixture skill call `fixture-cli` by name; start only the commands that run them with $env:PATH = 'C:\\Users\\O''Brien\\.dsh\\fixture;' + $env:PATH, and never run `fixture-cli` by name yourself."
	if got := CliPathContextText(scripts, "win32"); got != want {
		t.Fatal(got)
	}
}

func TestDirnames(t *testing.T) {
	for in, want := range map[string]string{"/a/b": "/a", "/a": "/", "a": ".", "/a/b/": "/a", "//a": "//"} {
		if got := posixDirname(in); got != want {
			t.Errorf("posix %q = %q, want %q", in, got, want)
		}
	}
	for in, want := range map[string]string{`C:\a\b.exe`: `C:\a`, `C:\a`: `C:\`, `C:a`: `C:`, `\a\b`: `\a`, `a`: "."} {
		if got := win32Dirname(in); got != want {
			t.Errorf("win32 %q = %q, want %q", in, got, want)
		}
	}
}

// requiredContextOnly is a prompt registry with optional runtime context off,
// so only required context renders.
func requiredContextOnly(t *testing.T) (cordis.Context, *systemprompt.SystemPrompt) {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	for _, plugin := range []struct {
		plugin cordis.Plugin
		config cordis.Value
	}{{session.Plugin{}, nil}, {sp.Plugin{}, nil}, {&systemprompt.Plugin{}, map[string]any{"includeRuntimeContext": false}}} {
		if _, err := root.Plugin(plugin.plugin, plugin.config); err != nil {
			t.Fatal(err)
		}
	}
	prompt, err := cordis.Require(root, systemprompt.Key)
	if err != nil {
		t.Fatal(err)
	}
	return root, prompt
}

func rendered(t *testing.T, prompt *systemprompt.SystemPrompt) []llm.ContextSnapshotSection {
	t.Helper()
	assembly, err := prompt.Assemble(context.Background(), &systemprompt.AssembleContext{})
	if err != nil {
		t.Fatal(err)
	}
	sections, err := systemprompt.RenderContextSections(assembly)
	if err != nil {
		t.Fatal(err)
	}
	return sections
}

// registerContext registers the context from its own plugin, so disposing
// that plugin removes it.
func registerContext(t *testing.T, root cordis.Context, prompt *systemprompt.SystemPrompt, cli CliPathContext, ready func() bool) *cordis.Fiber {
	t.Helper()
	fiber, err := root.Inject([]string{systemprompt.ServiceName}, func(inner cordis.Context) error {
		_, err := RegisterCliPathContext(inner, prompt, "fixture:cli", cli, ready)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return fiber
}

func TestRegisterCliPathContextUntilDisposed(t *testing.T) {
	root, prompt := requiredContextOnly(t)
	fiber := registerContext(t, root, prompt, fixtureCli, nil)
	want := []llm.ContextSnapshotSection{{Name: "fixture:cli", Text: CliPathContextText(fixtureCli, hostPlatform())}}
	if got := rendered(t, prompt); !reflect.DeepEqual(got, want) {
		t.Fatalf("%+v", got)
	}
	if err := fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	if got := rendered(t, prompt); len(got) != 0 {
		t.Fatalf("%+v", got)
	}
}

func TestRegisterCliPathContextKeepsPathLiteral(t *testing.T) {
	root, prompt := requiredContextOnly(t)
	cli := fixtureCli
	cli.Executable = "/opt/{{tools}}/fixture-cli"
	registerContext(t, root, prompt, cli, nil)
	if got := rendered(t, prompt); len(got) != 1 || !strings.Contains(got[0].Text, "/opt/{{tools}}/fixture-cli") {
		t.Fatalf("%+v", got)
	}
}

func TestRegisterCliPathContextNothingWhileNotReady(t *testing.T) {
	root, prompt := requiredContextOnly(t)
	var ready atomic.Bool
	cli := fixtureCli
	cli.Scripts = true
	registerContext(t, root, prompt, cli, ready.Load)
	if got := rendered(t, prompt); len(got) != 0 {
		t.Fatalf("%+v", got)
	}
	ready.Store(true)
	want := []llm.ContextSnapshotSection{{Name: "fixture:cli", Text: CliPathContextText(cli, hostPlatform())}}
	if got := rendered(t, prompt); !reflect.DeepEqual(got, want) {
		t.Fatalf("%+v", got)
	}
}
