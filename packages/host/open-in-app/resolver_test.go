// Ports pure cases of DSH packages/host/open-in-app/tests/resolver.spec.ts and
// launch-detached.spec.ts.

package openinapp

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
)

func TestParseRegistryDumpNormalizesTheLocalizedDefaultMarker(t *testing.T) {
	dump := "\r\nHKEY_CURRENT_USER\\App Paths\\Code.exe\r\n    (默认)    REG_SZ    \"C:\\VS Code\\Code.exe\"\r\n    Path    REG_EXPAND_SZ    %LOCALAPPDATA%\\x\r\n    Bin    REG_BINARY    00\r\n"
	keys := ParseRegistryDump(dump)
	if len(keys) != 1 || keys[0].Path != `HKEY_CURRENT_USER\App Paths\Code.exe` {
		t.Fatal(keys)
	}
	want := map[string]string{"(Default)": `"C:\VS Code\Code.exe"`, "Path": `%LOCALAPPDATA%\x`}
	if !reflect.DeepEqual(keys[0].Values, want) {
		t.Fatal(keys[0].Values)
	}
}

func TestExecCommandAndLaunchArgs(t *testing.T) {
	quoted, bare := `"/opt/my app/bin" --flag`, "code --new-window %F"
	if got, _ := ExecCommand(&quoted); got != "/opt/my app/bin" {
		t.Fatal(got)
	}
	if got, _ := ExecCommand(&bare); got != "code" {
		t.Fatal(got)
	}
	if _, ok := ExecCommand(nil); ok {
		t.Fatal("nil exec")
	}
	if got := launchArgs([]string{"--cd=" + PathToken}, "/w"); !reflect.DeepEqual(got, []string{"--cd=/w"}) {
		t.Fatal(got)
	}
	if got := launchArgs([]string{"-d"}, "/w"); !reflect.DeepEqual(got, []string{"-d", "/w"}) {
		t.Fatal(got)
	}
}

func TestVersionDirectoriesSortNumericNewestFirst(t *testing.T) {
	got := newestFirst([]string{"IntelliJ IDEA 2024.1.9", "other", "IntelliJ IDEA 2024.1.10", "IntelliJ IDEA 2023.3"}, "IntelliJ IDEA")
	want := []string{"IntelliJ IDEA 2024.1.10", "IntelliJ IDEA 2024.1.9", "IntelliJ IDEA 2023.3"}
	if !reflect.DeepEqual(got, want) {
		t.Fatal(got)
	}
}

func TestExpandCandidate(t *testing.T) {
	internals := ResolvedInternals{Env: map[string]string{"ProgramFiles": `C:\PF`}, Home: "/home/u"}
	if got, ok := ExpandCandidate("${ProgramFiles}/JetBrains", internals); !ok || got != `C:\PF/JetBrains` {
		t.Fatal(got)
	}
	if _, ok := ExpandCandidate("${LOCALAPPDATA}/x", internals); ok {
		t.Fatal("unset variable expanded")
	}
	if got, _ := ExpandCandidate("~/bin/x", internals); got != filepath.Join("/home/u", "bin/x") {
		t.Fatal(got)
	}
}

func TestResolveInternalsRequiresResolveExecutable(t *testing.T) {
	if _, err := ResolveInternals(OpenInAppInternals{}); err == nil || !strings.Contains(err.Error(), "resolveExecutable is required") {
		t.Fatal(err)
	}
}

func TestMacCatalogResolvesBundlesFromApplicationRoots(t *testing.T) {
	root := t.TempDir()
	_ = os.MkdirAll(filepath.Join(root, "Cursor.app"), 0o755)
	apps, err := ResolveOpenInAppApps(1000, OpenInAppInternals{Platform: "darwin", ApplicationRoots: []string{root}, Run: rejectRun, ResolveExecutable: pathTable(nil)})
	if err != nil {
		t.Fatal(err)
	}
	if got := apps.Keys(); !reflect.DeepEqual(got, []string{"finder", "cursor", "terminal"}) {
		t.Fatal(got)
	}
	cursor, _ := apps.Get("cursor")
	if !reflect.DeepEqual(cursor.Launch.Args, []string{"-a", filepath.Join(root, "Cursor.app")}) || cursor.Icon.Kind != IconAppBundle {
		t.Fatalf("%+v", cursor)
	}
}

func TestLaunchDetachedApp(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell fixture")
	}
	if err := LaunchDetachedApp("/bin/sh", []string{"-c", "exit 0"}, LaunchOptions{WatchMs: 2000}); err != nil {
		t.Fatal(err)
	}
	if err := LaunchDetachedApp("/bin/sh", []string{"-c", "sleep 5"}, LaunchOptions{WatchMs: 50}); err != nil {
		t.Fatal(err)
	}
	err := LaunchDetachedApp("/bin/sh", []string{"-c", "exit 3"}, LaunchOptions{WatchMs: 2000})
	if err == nil || err.Error() != "launcher exited with code 3, signal null" || isMissingExecutable(err) {
		t.Fatal(err)
	}
	err = LaunchDetachedApp(filepath.Join(t.TempDir(), "missing"), nil, LaunchOptions{WatchMs: 50})
	var launchErr *LaunchError
	if !errors.As(err, &launchErr) || !isMissingExecutable(err) {
		t.Fatal(err)
	}
	t.Setenv("ELECTRON_RUN_AS_NODE", "1")
	t.Setenv("DSH_TEST_SECRET", "x")
	marker := filepath.Join(t.TempDir(), "env")
	if err := LaunchDetachedApp("/bin/sh", []string{"-c", `printf "%s:%s:%s" "${ELECTRON_RUN_AS_NODE-unset}" "${DSH_TEST_SECRET-unset}" "$EXTRA" > "$0"`, marker}, LaunchOptions{WatchMs: 2000, Env: map[string]string{"EXTRA": "y"}}); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(marker); string(data) != "unset:unset:y" {
		t.Fatalf("%q", data)
	}
}
