// Ports DSH packages/host/directory-picker-browse/tests/service.spec.ts.

package directorypickerbrowse

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	directorypicker "github.com/zeokeel/zeokeel/packages/host/directory-picker"
)

func fixture(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	for _, dir := range []string{"projects", "projects/harness", ".hidden-dir"} {
		if err := os.Mkdir(filepath.Join(root, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "notes.txt"), []byte("not a directory"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(root, "projects"), filepath.Join(root, "linked")); err != nil {
		t.Skip("symlinks unavailable:", err)
	}
	_ = os.Symlink(filepath.Join(root, "gone"), filepath.Join(root, "broken"))
	_ = os.Symlink(filepath.Join(root, "notes.txt"), filepath.Join(root, "file-link"))
	return root
}

func mount(t *testing.T, config any) directorypicker.BrowseCapability {
	t.Helper()
	ctx := cordis.Root()
	t.Cleanup(func() { _ = ctx.DisposeAll() })
	fiber, err := ctx.Plugin(Plugin{}, config)
	if err != nil {
		t.Fatal(err)
	}
	if err := fiber.AwaitSettled(); err != nil {
		t.Fatal(err)
	}
	picker, ok := ctx.Get(directorypicker.Key)
	if !ok {
		t.Fatal("directoryPicker not provided")
	}
	browse, ok := picker.Capability().(directorypicker.BrowseCapability)
	if !ok || browse.Kind() != "browse" {
		t.Fatal("browse backend must advertise the browse capability")
	}
	return browse
}

func names(entries []directorypicker.DirectoryEntry) []string {
	out := []string{}
	for _, entry := range entries {
		out = append(out, entry.Name)
	}
	return out
}

func ptr(s string) *string { return &s }

func pickerCode(t *testing.T, err error) (directorypicker.DirectoryPickerErrorCode, string) {
	t.Helper()
	var failure *directorypicker.DirectoryPickerError
	if !errors.As(err, &failure) {
		t.Fatalf("not a DirectoryPickerError: %v", err)
	}
	return failure.Code, failure.Path
}

func TestListsDirectoriesOnlyFlagsHiddenFollowsSymlinksSortsByName(t *testing.T) {
	root := fixture(t)
	listing, err := mount(t, nil).List(context.Background(), ptr(root))
	if err != nil {
		t.Fatal(err)
	}
	home, _ := os.UserHomeDir()
	if listing.Path != root || listing.Home != home || listing.Truncated {
		t.Fatalf("%+v", listing)
	}
	if got := names(listing.Entries); !reflect.DeepEqual(got, []string{".hidden-dir", "linked", "projects"}) {
		t.Fatal(got)
	}
	for i, hidden := range []bool{true, false, false} {
		if listing.Entries[i].Hidden != hidden || listing.Entries[i].Path != filepath.Join(root, listing.Entries[i].Name) {
			t.Fatalf("%+v", listing.Entries[i])
		}
	}
}

func TestCutsALevelAtMaxEntries(t *testing.T) {
	root := fixture(t)
	bounded := mount(t, map[string]any{"maxEntries": 1})
	cut, _ := bounded.List(context.Background(), ptr(root))
	if !reflect.DeepEqual(names(cut.Entries), []string{".hidden-dir"}) || !cut.Truncated {
		t.Fatalf("%+v", cut)
	}
	exact, _ := bounded.List(context.Background(), ptr(filepath.Join(root, "projects")))
	if !reflect.DeepEqual(names(exact.Entries), []string{"harness"}) || exact.Truncated {
		t.Fatalf("%+v", exact)
	}
	_ = os.Mkdir(filepath.Join(root, "projects", "harness", "a"), 0o755)
	_ = os.Mkdir(filepath.Join(root, "projects", "harness", "b"), 0o755)
	inWindow, _ := bounded.List(context.Background(), ptr(filepath.Join(root, "projects", "harness")))
	if !reflect.DeepEqual(names(inWindow.Entries), []string{"a"}) || !inWindow.Truncated {
		t.Fatalf("%+v", inWindow)
	}
}

func TestAnAbortedCallerFailsWithItsOwnReason(t *testing.T) {
	root := fixture(t)
	capability := mount(t, nil)
	gone, cancel := context.WithCancelCause(context.Background())
	cancel(errors.New("caller left"))
	for _, path := range []string{root, filepath.Join(root, "no-such-dir")} {
		if _, err := capability.List(gone, ptr(path)); err == nil || err.Error() != "caller left" {
			t.Fatal(err)
		}
	}
	live, stop := context.WithCancel(context.Background())
	defer stop()
	if complete, err := capability.List(live, ptr(root)); err != nil || complete.Truncated {
		t.Fatal(err)
	}
	_, err := capability.List(live, ptr(filepath.Join(root, "no-such-dir")))
	if code, _ := pickerCode(t, err); code != directorypicker.CodeDirectoryUnreadable {
		t.Fatal(code)
	}
}

func TestRaceAbortFollowsTheOperationUntilTheSignalWins(t *testing.T) {
	if v, err := RaceAbort(context.Background(), func() (string, error) { return "ok", nil }); v != "ok" || err != nil {
		t.Fatal(v, err)
	}
	if _, err := RaceAbort(context.Background(), func() (string, error) { return "", errors.New("raw failure") }); err == nil || err.Error() != "raw failure" {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancelCause(context.Background())
	release := make(chan struct{})
	defer close(release)
	go cancel(errors.New("caller left"))
	if _, err := RaceAbort(ctx, func() (string, error) { <-release; return "", errors.New("late read failure") }); err == nil || err.Error() != "caller left" {
		t.Fatal(err)
	}
}

func TestBoundedInsertKeepsTheWindowSortedAndBounded(t *testing.T) {
	c := func(name string) ListingCandidate { return ListingCandidate{Name: name, IsDirectory: true} }
	var window []ListingCandidate
	var evicted bool
	steps := []struct {
		name    string
		evicted bool
	}{{"m", false}, {"z", false}, {"a", true}, {"t", true}, {"m", true}}
	for _, step := range steps {
		window, evicted = BoundedInsert(window, c(step.name), 2)
		if evicted != step.evicted {
			t.Fatal(step)
		}
	}
	if got := []string{window[0].Name, window[1].Name}; !reflect.DeepEqual(got, []string{"a", "m"}) {
		t.Fatal(got)
	}
}

func TestReportsAncestryCrumbs(t *testing.T) {
	root := fixture(t)
	listing, _ := mount(t, nil).List(context.Background(), ptr(filepath.Join(root, "projects")))
	crumbs := listing.Crumbs
	tail := crumbs[len(crumbs)-1]
	if tail != (directorypicker.DirectoryEntry{Name: "projects", Path: filepath.Join(root, "projects")}) {
		t.Fatalf("%+v", tail)
	}
	if crumbs[len(crumbs)-2].Path != root || crumbs[len(crumbs)-2].Name != filepath.Base(root) || crumbs[0].Name != crumbs[0].Path {
		t.Fatalf("%+v", crumbs)
	}
}

func TestListsTheHomeDirectoryWhenNoPathIsGiven(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil {
		t.Skip(err)
	}
	listing, err := mount(t, nil).List(context.Background(), nil)
	if err != nil || listing.Path != home {
		t.Fatal(listing.Path, err)
	}
}

func TestMissingTargetIsUnreadable(t *testing.T) {
	missing := filepath.Join(fixture(t), "no-such-dir")
	_, err := mount(t, nil).List(context.Background(), ptr(missing))
	if code, path := pickerCode(t, err); code != directorypicker.CodeDirectoryUnreadable || path != missing {
		t.Fatal(code, path)
	}
}

func TestClassifiesFullyQualifiedPathsPerPlatform(t *testing.T) {
	cases := []struct {
		path, platform string
		want           bool
	}{
		{"/home/x", "linux", true}, {"x/y", "darwin", false},
		{`C:\projects`, "win32", true}, {"C:/projects", "win32", true},
		{`\\server\share`, "win32", true}, {"//server/share/deep", "win32", true},
		{`\foo`, "win32", false}, {"/foo", "win32", false}, {"C:relative", "win32", false},
		{`\\`, "win32", false}, {`\\server`, "win32", false}, {`\\server\`, "win32", false},
	}
	for _, c := range cases {
		if FullyQualified(c.path, c.platform) != c.want {
			t.Fatal(c)
		}
	}
}

func TestRejectsNonAbsolutePaths(t *testing.T) {
	capability := mount(t, nil)
	for _, relative := range []string{"", "projects", "./projects", ".."} {
		_, err := capability.List(context.Background(), ptr(relative))
		if code, path := pickerCode(t, err); code != directorypicker.CodeDirectoryUnreadable || path != relative {
			t.Fatal(code, path)
		}
		_, err = capability.CreateDirectory(relative, "child")
		if code, path := pickerCode(t, err); code != directorypicker.CodeDirectoryCreateFailed || path != relative {
			t.Fatal(code, path)
		}
	}
}

func TestCreatesOneChildDirectory(t *testing.T) {
	root := fixture(t)
	capability := mount(t, nil)
	created, err := capability.CreateDirectory(root, "fresh")
	if err != nil || created != filepath.Join(root, "fresh") {
		t.Fatal(created, err)
	}
	listing, _ := capability.List(context.Background(), ptr(root))
	found := false
	for _, name := range names(listing.Entries) {
		found = found || name == "fresh"
	}
	if !found {
		t.Fatal("fresh not listed")
	}
	_, err = capability.CreateDirectory(root, "projects")
	if code, _ := pickerCode(t, err); code != directorypicker.CodeDirectoryExists {
		t.Fatal(code)
	}
	for _, name := range []string{"", "  ", ".", "..", "a/b", `a\b`} {
		_, err := capability.CreateDirectory(root, name)
		if code, _ := pickerCode(t, err); code != directorypicker.CodeDirectoryCreateFailed {
			t.Fatal(name, code)
		}
	}
	_, err = capability.CreateDirectory(filepath.Join(root, "no-such-dir"), "child")
	if code, _ := pickerCode(t, err); code != directorypicker.CodeDirectoryCreateFailed {
		t.Fatal(code)
	}
}

func TestRejectsAMaxEntriesBelowOne(t *testing.T) {
	ctx := cordis.Root()
	t.Cleanup(func() { _ = ctx.DisposeAll() })
	fiber, err := ctx.Plugin(Plugin{}, map[string]any{"maxEntries": 0})
	if err == nil {
		err = fiber.AwaitSettled()
	}
	if err == nil {
		t.Fatal("maxEntries 0 accepted")
	}
}
