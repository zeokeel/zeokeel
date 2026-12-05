// Port of DSH packages/shell/shell-env/tests/shell-env.spec.ts: built-in
// facts, contributor ownership and validation, collection ordering,
// effect-scoped disposal, and the explicit disposer contract.

package shellenv

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"sync"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/agenttest"
	appboot "github.com/zeokeel/zeokeel/packages/boot/app-boot"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	homepaths "github.com/zeokeel/zeokeel/packages/util/home-paths"
)

func root(t *testing.T) cordis.Context {
	t.Helper()
	ctx := cordis.Root()
	t.Cleanup(func() { _ = ctx.DisposeAll() })
	return ctx
}

func execution(ctx cordis.Context, sessionID string) *tools.ToolExecution {
	exec := &tools.ToolExecution{CallID: "bash-env-call", RootCallID: "bash-env-call", Name: "bash"}
	if sessionID != "" {
		exec.Agent = agenttest.New(ctx, sessionID, session.SessionOrigin(""))
	}
	return exec
}

func collect(t *testing.T, r *ShellEnvRegistry, exec *tools.ToolExecution) map[string]string {
	t.Helper()
	values, err := r.Collect(exec)
	if err != nil {
		t.Fatal(err)
	}
	return values
}

func abs(t *testing.T, path string) string {
	t.Helper()
	out, err := filepath.Abs(path)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func mustRegister(t *testing.T, r *ShellEnvRegistry, owner cordis.Context, c BashEnvContributor) func() {
	t.Helper()
	dispose, err := r.Register(owner, c)
	if err != nil {
		t.Fatal(err)
	}
	return dispose
}

func expectError(t *testing.T, err error, pattern string) {
	t.Helper()
	if err == nil || !regexp.MustCompile(pattern).MatchString(err.Error()) {
		t.Fatalf("error %v does not match %s", err, pattern)
	}
}

func TestCollectsUnconditionalShellFactsAndTheCurrentAgentSessionID(t *testing.T) {
	ctx := root(t)
	registry := NewShellEnvRegistry(ctx, Config{DshHome: "./test-dsh-home"})
	home := abs(t, "./test-dsh-home")
	if got := collect(t, registry, execution(ctx, "")); !reflect.DeepEqual(got, map[string]string{"DSH_HOME": home, "DSH_SHELL": "1"}) {
		t.Fatalf("%v", got)
	}
	if got := collect(t, registry, execution(ctx, "session-a")); !reflect.DeepEqual(got, map[string]string{"DSH_HOME": home, "DSH_SESSION_ID": "session-a", "DSH_SHELL": "1"}) {
		t.Fatalf("%v", got)
	}
}

// DSH "omits the Node executable inside a single-executable application":
// the Go binary is always single-executable, so the key never appears.
func TestOmitsTheNodeExecutable(t *testing.T) {
	ctx := root(t)
	if _, ok := collect(t, NewShellEnvRegistry(ctx, Config{}), execution(ctx, ""))["DSH_NODE_EXECUTABLE"]; ok {
		t.Fatal("DSH_NODE_EXECUTABLE present")
	}
}

func TestCollectsTheLauncherProvidedProfile(t *testing.T) {
	ctx := root(t)
	if _, err := ctx.Provide(appboot.ProfileContextKey, &appboot.ProfileContext{
		Name: "web", Dir: "/profiles/web", PatchPath: "/profiles/web/cordis.patch.yml", InstallAnchor: "/dsh/package.json",
		Cwd: "/work", Home: "/home", StartedBundles: []string{}, OverlayPaths: []string{},
	}); err != nil {
		t.Fatal(err)
	}
	registry := NewShellEnvRegistry(ctx, Config{DshHome: "./test-dsh-home"})
	got := collect(t, registry, execution(ctx, ""))
	for key, want := range map[string]string{"DSH_INSTALL_DIR": filepath.Dir("/dsh/package.json"), "DSH_PROFILE": "web", "DSH_PROFILE_DIR": "/profiles/web"} {
		if got[key] != want {
			t.Fatalf("%s = %q, want %q", key, got[key], want)
		}
	}
	for _, key := range []string{"DSH_PROFILE", "DSH_INSTALL_DIR", "DSH_NODE_EXECUTABLE"} {
		_, err := registry.Register(ctx, BashEnvContributor{
			Name:      key + "-claimer",
			Variables: map[string]BashEnvVariable{key: {Description: "Reserved key."}},
			Resolve:   func(*tools.ToolExecution) map[string]string { return nil },
		})
		expectError(t, err, `reserved key "`+key+`"`)
	}
}

func TestResolvesDshHomeFromTheAmbientOverrideOrTheUserHomeDefault(t *testing.T) {
	ctx := root(t)
	t.Setenv(homepaths.DshHomeEnv, "./ambient-dsh-home")
	if got := collect(t, NewShellEnvRegistry(ctx, Config{}), execution(ctx, ""))["DSH_HOME"]; got != abs(t, "./ambient-dsh-home") {
		t.Fatalf("from environment: %q", got)
	}
	os.Unsetenv(homepaths.DshHomeEnv)
	home, _ := os.UserHomeDir()
	if got := collect(t, NewShellEnvRegistry(ctx, Config{}), execution(ctx, ""))["DSH_HOME"]; got != filepath.Join(home, homepaths.DshHomeDirName) {
		t.Fatalf("from default: %q", got)
	}
}

func TestCollectsDeclaredContributorVariablesAndOmitsUnavailableValues(t *testing.T) {
	ctx := root(t)
	registry := NewShellEnvRegistry(ctx, Config{DshHome: "./test-dsh-home"})
	mustRegister(t, registry, ctx, BashEnvContributor{
		Name:      "optional-session-fact",
		Variables: map[string]BashEnvVariable{"DSH_SESSION_OPTIONAL": {Description: "Optional session-scoped test fact."}},
		Resolve: func(exec *tools.ToolExecution) map[string]string {
			if exec.Agent == nil {
				return map[string]string{}
			}
			return map[string]string{"DSH_SESSION_OPTIONAL": string(exec.Agent.Session().Header().ID)}
		},
	})
	mustRegister(t, registry, ctx, BashEnvContributor{
		Name:      "always-available-fact",
		Variables: map[string]BashEnvVariable{"DSH_ALWAYS_AVAILABLE": {Description: "Always-available test fact."}},
		Resolve:   func(*tools.ToolExecution) map[string]string { return map[string]string{"DSH_ALWAYS_AVAILABLE": "yes"} },
	})
	if _, ok := collect(t, registry, execution(ctx, ""))["DSH_SESSION_OPTIONAL"]; ok {
		t.Fatal("optional present without agent")
	}
	if got := collect(t, registry, execution(ctx, ""))["DSH_ALWAYS_AVAILABLE"]; got != "yes" {
		t.Fatal(got)
	}
	if got := collect(t, registry, execution(ctx, "session-b"))["DSH_SESSION_OPTIONAL"]; got != "session-b" {
		t.Fatal(got)
	}
	want := []BashEnvVariableInfo{
		{Contributor: "always-available-fact", Description: "Always-available test fact.", Key: "DSH_ALWAYS_AVAILABLE"},
		{Contributor: "optional-session-fact", Description: "Optional session-scoped test fact.", Key: "DSH_SESSION_OPTIONAL"},
	}
	if got := registry.List(); !reflect.DeepEqual(got, want) {
		t.Fatalf("%+v", got)
	}
}

func TestCollectedKeysFollowLocaleCompare(t *testing.T) {
	if got := SortedKeys(map[string]string{"DSH_AB": "", "DSH_A_B": "", "DSH_HOME": ""}); !reflect.DeepEqual(got, []string{"DSH_A_B", "DSH_AB", "DSH_HOME"}) {
		t.Fatalf("%v", got)
	}
}

func TestRejectsDuplicateVariableOwnershipAtRegistrationTime(t *testing.T) {
	ctx := root(t)
	registry := NewShellEnvRegistry(ctx, Config{DshHome: "./test-dsh-home"})
	mustRegister(t, registry, ctx, BashEnvContributor{
		Name: "first", Variables: map[string]BashEnvVariable{"DSH_SHARED": {Description: "First owner."}},
		Resolve: func(*tools.ToolExecution) map[string]string { return map[string]string{"DSH_SHARED": "first"} },
	})
	_, err := registry.Register(ctx, BashEnvContributor{
		Name: "second", Variables: map[string]BashEnvVariable{"DSH_SHARED": {Description: "Second owner."}},
		Resolve: func(*tools.ToolExecution) map[string]string { return map[string]string{"DSH_SHARED": "second"} },
	})
	expectError(t, err, `DSH_SHARED.*first.*second|DSH_SHARED.*second.*first`)
}

// Go-only: DSH is single-threaded, so its check-then-insert cannot interleave.
// Two concurrent registrations here must not both pass validation
// (AUDIT-2026-12-03 #13).
func TestConcurrentRegistrationsCannotBothOwnOneKey(t *testing.T) {
	ctx := root(t)
	registry := NewShellEnvRegistry(ctx, Config{DshHome: "./test-dsh-home"})
	const registrations = 16
	var wg sync.WaitGroup
	start := make(chan struct{})
	var mu sync.Mutex
	winner := ""
	for i := 0; i < registrations; i++ {
		name := fmt.Sprintf("racer-%d", i)
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			_, err := registry.Register(ctx, BashEnvContributor{
				Name:      name,
				Variables: map[string]BashEnvVariable{"DSH_CONTENDED": {Description: "Contended fact."}},
				Resolve: func(*tools.ToolExecution) map[string]string {
					return map[string]string{"DSH_CONTENDED": name}
				},
			})
			if err == nil {
				mu.Lock()
				winner = name
				mu.Unlock()
			}
		}()
	}
	close(start)
	wg.Wait()
	if winner == "" {
		t.Fatal("no registration succeeded")
	}
	registry.mu.Lock()
	owners := len(registry.keyOwners)
	contributors := len(registry.contributors)
	registry.mu.Unlock()
	if owners != 1 || contributors != 1 {
		t.Fatalf("%d key owners / %d contributors survived, want exactly one of each", owners, contributors)
	}
	if got := collect(t, registry, execution(ctx, "")); got["DSH_CONTENDED"] != winner {
		t.Fatalf("collect served %q, want the only successful registration %q", got["DSH_CONTENDED"], winner)
	}
}

func TestRejectsDuplicateContributorNamesAndMalformedDeclarations(t *testing.T) {
	ctx := root(t)
	registry := NewShellEnvRegistry(ctx, Config{DshHome: "./test-dsh-home"})
	none := func(*tools.ToolExecution) map[string]string { return nil }
	mustRegister(t, registry, ctx, BashEnvContributor{Name: "declared", Variables: map[string]BashEnvVariable{"DSH_DECLARED": {Description: "Declared fact."}}, Resolve: none})
	for _, tc := range []struct {
		c       BashEnvContributor
		pattern string
	}{
		{BashEnvContributor{Name: "declared", Variables: map[string]BashEnvVariable{"DSH_ANOTHER": {Description: "Another fact."}}, Resolve: none}, "already registered"},
		{BashEnvContributor{Name: " ", Variables: map[string]BashEnvVariable{"DSH_BLANK_NAME": {Description: "Blank owner."}}, Resolve: none}, "name must be non-empty"},
		{BashEnvContributor{Name: "invalid-key", Variables: map[string]BashEnvVariable{"dsh_invalid": {Description: "Invalid key."}}, Resolve: none}, "invalid key"},
		{BashEnvContributor{Name: "reserved-key", Variables: map[string]BashEnvVariable{"DSH_HOME": {Description: "Reserved key."}}, Resolve: none}, "reserved key"},
		{BashEnvContributor{Name: "blank-description", Variables: map[string]BashEnvVariable{"DSH_BLANK_DESCRIPTION": {Description: " "}}, Resolve: none}, "must describe"},
	} {
		_, err := registry.Register(ctx, tc.c)
		expectError(t, err, tc.pattern)
	}
}

func TestRejectsUndeclaredVariablesReturnedByAContributor(t *testing.T) {
	ctx := root(t)
	registry := NewShellEnvRegistry(ctx, Config{DshHome: "./test-dsh-home"})
	mustRegister(t, registry, ctx, BashEnvContributor{
		Name: "drifted-provider", Variables: map[string]BashEnvVariable{"DSH_DECLARED": {Description: "Declared fact."}},
		Resolve: func(*tools.ToolExecution) map[string]string { return map[string]string{"DSH_UNDECLARED": "bad"} },
	})
	_, err := registry.Collect(execution(ctx, ""))
	expectError(t, err, `drifted-provider.*DSH_UNDECLARED`)
	var typed *ShellEnvError
	if !errors.As(err, &typed) || typed.Name != "ShellEnvError" || typed.Code != SHELL_ENV_CONTRIBUTION_INVALID {
		t.Fatalf("%#v", err)
	}
}

type contributingPlugin struct{ registry *ShellEnvRegistry }

func (contributingPlugin) Name() string     { return "temporary" }
func (contributingPlugin) Inject() []string { return []string{ServiceName} }
func (p contributingPlugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	registry, _ := cordis.Get(ctx, Key)
	_, err := registry.Register(ctx, BashEnvContributor{
		Name: "temporary", Variables: map[string]BashEnvVariable{"DSH_TEMPORARY": {Description: "Temporary fact."}},
		Resolve: func(*tools.ToolExecution) map[string]string { return map[string]string{"DSH_TEMPORARY": "present"} },
	})
	return err
}

func TestRemovesAnEffectScopedContributorWhenItsPluginIsDisposed(t *testing.T) {
	ctx := root(t)
	if _, err := ctx.Plugin(&Plugin{}, map[string]any{"dshHome": "./test-dsh-home"}); err != nil {
		t.Fatal(err)
	}
	registry, _ := cordis.Get(ctx, Key)
	fiber, err := ctx.Plugin(contributingPlugin{}, nil)
	if err != nil || fiber.State() != cordis.Active {
		t.Fatalf("%v %v", err, fiber.Error())
	}
	if got := collect(t, registry, execution(ctx, ""))["DSH_TEMPORARY"]; got != "present" {
		t.Fatal(got)
	}
	fiber.Dispose()
	if _, ok := collect(t, registry, execution(ctx, ""))["DSH_TEMPORARY"]; ok {
		t.Fatal("still present")
	}
}

func TestReturnsAnExplicitContributorDisposer(t *testing.T) {
	ctx := root(t)
	registry := NewShellEnvRegistry(ctx, Config{DshHome: "./test-dsh-home"})
	dispose := mustRegister(t, registry, ctx, BashEnvContributor{
		Name: "explicit-disposal", Variables: map[string]BashEnvVariable{"DSH_EXPLICIT_DISPOSAL": {Description: "Explicitly disposed fact."}},
		Resolve: func(*tools.ToolExecution) map[string]string {
			return map[string]string{"DSH_EXPLICIT_DISPOSAL": "present"}
		},
	})
	if got := collect(t, registry, execution(ctx, ""))["DSH_EXPLICIT_DISPOSAL"]; got != "present" {
		t.Fatal(got)
	}
	dispose()
	if _, ok := collect(t, registry, execution(ctx, ""))["DSH_EXPLICIT_DISPOSAL"]; ok {
		t.Fatal("still present")
	}
}

func TestThePluginRegistersTheServiceWithNoContributorsOnLoad(t *testing.T) {
	ctx := root(t)
	fiber, err := ctx.Plugin(&Plugin{}, nil)
	if err != nil || fiber.State() != cordis.Active {
		t.Fatalf("%v %v", err, fiber.Error())
	}
	registry, ok := cordis.Get(ctx, Key)
	if !ok || registry == nil || len(registry.List()) != 0 {
		t.Fatalf("%v %v", ok, registry)
	}
}
