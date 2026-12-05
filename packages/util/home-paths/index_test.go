// Port of DSH packages/util/home-paths/tests/home-paths.spec.ts.

package homepaths

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func home(t *testing.T) string {
	t.Helper()
	h, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func abs(t *testing.T, p string) string {
	t.Helper()
	a, err := filepath.Abs(p)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func eq(t *testing.T, got, want string) {
	t.Helper()
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestOwnsTheSharedDefaultDshHomeDirectoryName(t *testing.T) {
	eq(t, DshHomeDirName, ".zeokeel")
	eq(t, DefaultDshHomeDisplay, "~/.zeokeel")
	eq(t, DefaultDshHome(), filepath.Join(home(t), ".zeokeel"))
}

func TestExpandsTildePathsWithoutChangingNonTildePaths(t *testing.T) {
	h := home(t)
	eq(t, ExpandHomePath("~"), h)
	eq(t, ExpandHomePath("~/.dsh"), filepath.Join(h, ".dsh"))
	eq(t, ExpandHomePath(`~\.dsh`), filepath.Join(h, ".dsh"))
	eq(t, ExpandHomePath("/tmp/.dsh"), "/tmp/.dsh")
	eq(t, ExpandHomePath("~other/.dsh"), "~other/.dsh")
}

func TestResolvesExplicitPathBeforeHomeEnvAndTheDefault(t *testing.T) {
	envHome := filepath.Join(home(t), "env-dsh")
	env := MapEnv(map[string]string{DshHomeEnv: "~/env-dsh"})
	eq(t, ResolveDshHome("/tmp/explicit-dsh", env), abs(t, "/tmp/explicit-dsh"))
	eq(t, ResolveDshHome("", env), envHome)
	eq(t, ResolveDshHome("", MapEnv(nil)), DefaultDshHome())
}

func TestTreatsAnEmptyOrWhitespaceOnlyHomeEnvAsUnset(t *testing.T) {
	eq(t, ResolveDshHome("", MapEnv(map[string]string{DshHomeEnv: ""})), DefaultDshHome())
	eq(t, ResolveDshHome("", MapEnv(map[string]string{DshHomeEnv: "   "})), DefaultDshHome())
}

func TestJoinsChildSegmentsOntoTheResolvedHome(t *testing.T) {
	t.Setenv(DshHomeEnv, "~/env-dsh")
	eq(t, DshHomePath(), filepath.Join(home(t), "env-dsh"))
	eq(t, DshHomePath("storages", "cache"), filepath.Join(home(t), "env-dsh", "storages", "cache"))
}

func TestLabelsAResolvedHomeByWhetherItIsTheDefaultRoot(t *testing.T) {
	eq(t, DshHomeDisplay(abs(t, DefaultDshHome())), "~/.zeokeel")
	eq(t, DshHomeDisplay("/some/other/root"), "$ZEOKEEL_HOME")
}

func TestOwnsTheSharedDefaultAgentsHomeDirectoryName(t *testing.T) {
	eq(t, AgentsHomeDirName, ".agents")
	eq(t, DefaultAgentsHomeDisplay, "~/.agents")
	eq(t, DefaultAgentsHome(), filepath.Join(home(t), ".agents"))
}

func TestResolvesAnExplicitAgentsHomeBeforeEnvAndTheDefault(t *testing.T) {
	envHome := filepath.Join(home(t), "env-agents")
	env := MapEnv(map[string]string{"DSH_AGENTS_HOME": "~/env-agents"})
	eq(t, ResolveAgentsHome("/tmp/explicit-agents", env), abs(t, "/tmp/explicit-agents"))
	eq(t, ResolveAgentsHome("", env), envHome)
	eq(t, ResolveAgentsHome("", MapEnv(nil)), DefaultAgentsHome())
}

func TestTreatsAnEmptyOrWhitespaceOnlyAgentsHomeAsUnset(t *testing.T) {
	eq(t, ResolveAgentsHome("", MapEnv(map[string]string{"DSH_AGENTS_HOME": ""})), DefaultAgentsHome())
	eq(t, ResolveAgentsHome("", MapEnv(map[string]string{"DSH_AGENTS_HOME": "   "})), DefaultAgentsHome())
}

func TestLabelsAResolvedAgentsHomeByWhetherItIsTheDefaultRoot(t *testing.T) {
	eq(t, AgentsHomeDisplay(abs(t, DefaultAgentsHome())), "~/.agents")
	eq(t, AgentsHomeDisplay("/some/other/root"), "$DSH_AGENTS_HOME")
}

type homeCase struct {
	name  string
	set   bool
	value string
	want  func(t *testing.T) string
}

func homeCases(withWhitespace bool) []homeCase {
	cases := []homeCase{
		{"unset", false, "", func(t *testing.T) string { return filepath.Join(home(t), ".zeokeel") }},
		{"empty", true, "", func(t *testing.T) string { return filepath.Join(home(t), ".zeokeel") }},
	}
	if withWhitespace {
		cases = append(cases, homeCase{"whitespace", true, "   ", func(t *testing.T) string { return filepath.Join(home(t), ".zeokeel") }})
	}
	return append(cases,
		homeCase{"tilde", true, "~/env-dsh", func(t *testing.T) string { return filepath.Join(home(t), "env-dsh") }},
		homeCase{"relative", true, "./relative-dsh", func(t *testing.T) string { return abs(t, "./relative-dsh") }},
	)
}

func setHome(t *testing.T, c homeCase) {
	if c.set {
		t.Setenv(DshHomeEnv, c.value)
		return
	}
	t.Setenv(DshHomeEnv, "")
	_ = os.Unsetenv(DshHomeEnv)
}

func TestResolvesCachePathsWithHomeEnv(t *testing.T) {
	for _, c := range homeCases(true) {
		t.Run(c.name, func(t *testing.T) {
			setHome(t, c)
			expected := c.want(t)
			eq(t, DshCachePath(), filepath.Join(expected, "cache"))
			eq(t, DshCachePath("models", "index.json"), filepath.Join(expected, "cache", "models", "index.json"))
		})
	}
}

func TestResolvesConfiguredCacheHomesBeforeTheEnvironment(t *testing.T) {
	t.Setenv(DshHomeEnv, "~/env-dsh")
	eq(t, DshCachePathIn("~/explicit-dsh"), filepath.Join(home(t), "explicit-dsh", "cache"))
	eq(t, DshCachePathIn("./explicit-dsh", "attachments", "request-images"), abs(t, "./explicit-dsh/cache/attachments/request-images"))
	eq(t, DshCachePathIn("", "attachments"), filepath.Join(home(t), "env-dsh", "cache", "attachments"))
}

func TestResolvesCategoryPathsWithHomeEnv(t *testing.T) {
	for _, c := range homeCases(false) {
		t.Run(c.name, func(t *testing.T) {
			setHome(t, c)
			expected := c.want(t)
			for _, category := range []DshHomeCategory{CategoryConfig, CategoryData, CategoryState, CategoryCache, CategoryBackup} {
				eq(t, DshPath(category), filepath.Join(expected, string(category)))
				eq(t, DshPath(category, "owner", "file.json"), filepath.Join(expected, string(category), "owner", "file.json"))
			}
		})
	}
}

func TestResolvesAConfiguredCategoryHomeBeforeTheEnvironment(t *testing.T) {
	t.Setenv(DshHomeEnv, "~/env-dsh")
	eq(t, DshPathIn(DshPathLocation{Category: CategoryState, DshHome: "~/explicit-dsh"}, "logs"), filepath.Join(home(t), "explicit-dsh", "state", "logs"))
	eq(t, DshPathIn(DshPathLocation{Category: CategoryData}), filepath.Join(home(t), "env-dsh", "data"))
}

func TestCanonicalizesAWatcherAncestorWhilePreservingAMissingSuffix(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(root, "target")
	alias := filepath.Join(root, "alias")
	if err := os.Mkdir(target, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, alias); err != nil {
		t.Fatal(err)
	}
	real, err := filepath.EvalSymlinks(target)
	if err != nil {
		t.Fatal(err)
	}
	got, err := CanonicalizeWatchPath(alias)
	if err != nil {
		t.Fatal(err)
	}
	eq(t, got, real)
	got, err = CanonicalizeWatchPath(filepath.Join(alias, "later", "config.yml"))
	if err != nil {
		t.Fatal(err)
	}
	eq(t, got, filepath.Join(real, "later", "config.yml"))
	file := filepath.Join(root, "file")
	if err := os.WriteFile(file, []byte("not a directory"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := CanonicalizeWatchPath(filepath.Join(file, "child")); !errors.Is(err, syscall.ENOTDIR) {
		t.Fatalf("want ENOTDIR, got %v", err)
	}
}

// DshHomePathIn joins onto an explicit home: the form app-boot's `dshHomePath`
// service uses, so the service answers the same directory as every other row of
// the same tree.
func TestDshHomePathIn(t *testing.T) {
	if got, want := DshHomePathIn("/h", "sessions"), filepath.Join("/h", "sessions"); got != want {
		t.Fatalf("%q, want %q", got, want)
	}
	if got, want := DshHomePathIn("/h", "office-kit", "outputs"), filepath.Join("/h", "office-kit", "outputs"); got != want {
		t.Fatalf("%q, want %q", got, want)
	}
	if got, want := DshHomePathIn("/h"), "/h"; got != filepath.Clean(want) {
		t.Fatalf("%q, want %q", got, want)
	}
}
