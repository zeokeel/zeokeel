// Port of DSH packages/identity/anonymous-user-id/tests/anonymous-user-id.spec.ts.

package anonymoususerid

import (
	"os"
	"path/filepath"
	"regexp"
	"testing"

	homepaths "github.com/zeokeel/zeokeel/packages/util/home-paths"
)

var uuid = regexp.MustCompile(`(?i)^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// homeEnv points the harness home variable (DSH_HOME; ZeoKeel: ZEOKEEL_HOME) at home.
func homeEnv(home string) homepaths.Env {
	return homepaths.MapEnv(map[string]string{homepaths.DshHomeEnv: home})
}

func read(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestCreatesPersistsAndReturnsABareUUIDLineOnFirstUse(t *testing.T) {
	home := t.TempDir()
	id := GetOrCreateAnonymousUserID(Options{Env: homeEnv(home)})
	if !uuid.MatchString(string(id)) || read(t, filepath.Join(home, AnonymousUserIDFileName)) != string(id)+"\n" {
		t.Fatalf("id %q", id)
	}
}

func TestCreatesTheHomeDirectoryWhenMissing(t *testing.T) {
	home := filepath.Join(t.TempDir(), "nested", "home")
	id := GetOrCreateAnonymousUserID(Options{Env: homeEnv(home)})
	if read(t, filepath.Join(home, AnonymousUserIDFileName)) != string(id)+"\n" {
		t.Fatal("not persisted")
	}
}

func TestReturnsThePersistedIDToleratingSurroundingWhitespace(t *testing.T) {
	home := t.TempDir()
	existing := "01234567-89ab-4cde-8f01-23456789abcd"
	_ = os.WriteFile(filepath.Join(home, AnonymousUserIDFileName), []byte("  "+existing+"\n\n"), 0o644)
	if got := GetOrCreateAnonymousUserID(Options{Env: homeEnv(home)}); string(got) != existing {
		t.Fatalf("got %q", got)
	}
}

func TestOverwritesACorruptFileWithAFreshID(t *testing.T) {
	home := t.TempDir()
	file := filepath.Join(home, AnonymousUserIDFileName)
	_ = os.WriteFile(file, []byte("not-a-uuid\n"), 0o644)
	id := GetOrCreateAnonymousUserID(Options{Env: homeEnv(home)})
	if !uuid.MatchString(string(id)) || read(t, file) != string(id)+"\n" {
		t.Fatalf("id %q", id)
	}
}

func TestAdoptsAConcurrentWinner(t *testing.T) {
	home := t.TempDir()
	winner := "aaaaaaaa-bbbb-4ccc-8ddd-eeeeeeeeeeee"
	file := filepath.Join(home, AnonymousUserIDFileName)
	// The generator hook runs between the initial read (absent) and the
	// exclusive write, so planting the winner here simulates the concurrent
	// first launch.
	id := GetOrCreateAnonymousUserID(Options{Env: homeEnv(home), RandomUUID: func() string {
		_ = os.WriteFile(file, []byte(winner+"\n"), 0o644)
		return "ffffffff-0000-4000-8000-000000000000"
	}})
	if string(id) != winner {
		t.Fatalf("got %q", id)
	}
}

func TestReturnsAUsableIDWhenTheHomeCannotContainFiles(t *testing.T) {
	blocked := filepath.Join(t.TempDir(), "blocked")
	_ = os.WriteFile(blocked, []byte("occupied\n"), 0o644)
	id := GetOrCreateAnonymousUserID(Options{Env: homeEnv(blocked)})
	if !uuid.MatchString(string(id)) {
		t.Fatalf("id %q", id)
	}
	if _, err := os.Stat(filepath.Join(blocked, AnonymousUserIDFileName)); err == nil {
		t.Fatal("persisted under a file")
	}
}

func TestMemoizesPerResolvedHome(t *testing.T) {
	home := t.TempDir()
	first := GetOrCreateAnonymousUserID(Options{Env: homeEnv(home)})
	_ = os.Remove(filepath.Join(home, AnonymousUserIDFileName))
	if GetOrCreateAnonymousUserID(Options{Env: homeEnv(home)}) != first {
		t.Fatal("not memoized")
	}
}

func TestKeepsDistinctHomesOnDistinctIDs(t *testing.T) {
	a := GetOrCreateAnonymousUserID(Options{Env: homeEnv(t.TempDir())})
	b := GetOrCreateAnonymousUserID(Options{Env: homeEnv(t.TempDir())})
	if a == b {
		t.Fatal("shared id")
	}
}

func TestReadsTheProcessEnvironmentByDefault(t *testing.T) {
	home := t.TempDir()
	t.Setenv(homepaths.DshHomeEnv, home)
	id := GetOrCreateAnonymousUserID(Options{})
	if read(t, filepath.Join(home, AnonymousUserIDFileName)) != string(id)+"\n" {
		t.Fatal("not persisted under the env home")
	}
}
