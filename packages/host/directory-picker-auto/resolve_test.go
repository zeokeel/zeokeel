// Ports DSH packages/host/directory-picker-auto/tests/resolve.spec.ts and the
// mount/unmount cases of tests/loader-composition.spec.ts.

package directorypickerauto

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
	directorypicker "github.com/zeokeel/zeokeel/packages/host/directory-picker"
	_ "github.com/zeokeel/zeokeel/packages/host/directory-picker-browse"
	"github.com/zeokeel/zeokeel/third_party/loader"
)

var attended = DirectoryPickerHostFacts{BindHost: "127.0.0.1", Platform: "darwin", Env: DirectoryPickerEnv{}}

func TestResolveDirectoryPickerBackend(t *testing.T) {
	with := func(mutate func(*DirectoryPickerHostFacts)) DirectoryPickerHostFacts {
		facts := attended
		mutate(&facts)
		return facts
	}
	linux := with(func(f *DirectoryPickerHostFacts) { f.Platform = "linux"; f.LinuxChooser = true })
	withEnv := func(base DirectoryPickerHostFacts, env DirectoryPickerEnv, chooser bool) DirectoryPickerHostFacts {
		base.Env = env
		base.LinuxChooser = chooser
		return base
	}
	cases := []struct {
		facts DirectoryPickerHostFacts
		want  DirectoryPickerBackendKind
	}{
		{attended, BackendNative},
		{with(func(f *DirectoryPickerHostFacts) { f.Platform = "win32" }), BackendNative},
		{with(func(f *DirectoryPickerHostFacts) { f.BindHost = "::1" }), BackendNative},
		{with(func(f *DirectoryPickerHostFacts) { f.BindHost = "10.1.2.3" }), BackendBrowse},
		{with(func(f *DirectoryPickerHostFacts) { f.BindHost = "fd00::1" }), BackendBrowse},
		{with(func(f *DirectoryPickerHostFacts) { f.AllowsRemoteAuthorities = true }), BackendBrowse},
		{with(func(f *DirectoryPickerHostFacts) { f.SSH = true }), BackendBrowse},
		{linux, BackendBrowse},
		{withEnv(linux, DirectoryPickerEnv{"DISPLAY": ":0"}, true), BackendNative},
		{withEnv(linux, DirectoryPickerEnv{"WAYLAND_DISPLAY": "wayland-1"}, true), BackendNative},
		{withEnv(linux, DirectoryPickerEnv{"DISPLAY": ":0"}, false), BackendBrowse},
		{withEnv(with(func(f *DirectoryPickerHostFacts) { f.Platform = "freebsd" }), DirectoryPickerEnv{"DISPLAY": ":0"}, true), BackendBrowse},
		{withEnv(with(func(f *DirectoryPickerHostFacts) { f.Platform = "openbsd" }), DirectoryPickerEnv{"WAYLAND_DISPLAY": "wayland-1"}, false), BackendBrowse},
		{withEnv(linux, DirectoryPickerEnv{"DISPLAY": "", "WAYLAND_DISPLAY": ""}, true), BackendBrowse},
	}
	for i, c := range cases {
		if got := ResolveDirectoryPickerBackend(c.facts); got != c.want {
			t.Fatalf("case %d: %s", i, got)
		}
	}
}

func TestHasLinuxChooserBinary(t *testing.T) {
	sep := string(os.PathListSeparator)
	var seen []string
	found := HasLinuxChooserBinary(strings.Join([]string{"", "/opt/none", "/usr/local/bin"}, sep), func(candidate string) bool {
		seen = append(seen, candidate)
		return candidate == filepath.Join("/usr/local/bin", "kdialog")
	})
	want := []string{filepath.Join("/opt/none", "zenity"), filepath.Join("/opt/none", "kdialog"), filepath.Join("/usr/local/bin", "zenity"), filepath.Join("/usr/local/bin", "kdialog")}
	if !found || !reflect.DeepEqual(seen, want) {
		t.Fatal(seen)
	}
	if HasLinuxChooserBinary("/a"+sep+"/b", func(string) bool { return false }) || HasLinuxChooserBinary("", func(string) bool { return true }) {
		t.Fatal("false positive")
	}
}

func TestCanExecute(t *testing.T) {
	root := t.TempDir()
	binary := filepath.Join(root, "zenity")
	if err := os.WriteFile(binary, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if !CanExecute(binary) || CanExecute(filepath.Join(root, "kdialog")) {
		t.Fatal("probe")
	}
}

func TestMountsTheBackendAndSurfaceAndUnmountsBoth(t *testing.T) {
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	l, _, err := loader.Start(root, loader.Options{})
	if err != nil {
		t.Fatal(err)
	}
	unmount, err := Mount(l, BackendBrowse)
	if err != nil {
		t.Fatal(err)
	}
	picker, ok := root.Get(directorypicker.Key)
	if !ok || picker.Capability().Kind() != "browse" {
		t.Fatal("browse backend not mounted")
	}
	var mounted []string
	for _, entry := range l.Root.Data() {
		mounted = append(mounted, entry.(loader.EntryOptions)["name"].(string))
	}
	if !reflect.DeepEqual(mounted, []string{BackendPackages[BackendBrowse], SurfacePackages[BackendBrowse]}) {
		t.Fatal(mounted)
	}
	unmount()
	if _, ok := root.Get(directorypicker.Key); ok {
		t.Fatal("backend survived unmount")
	}
	if len(l.Root.Data()) != 0 {
		t.Fatal("entries survived unmount")
	}
	// A second mount succeeds: nothing of the first interaction lingers.
	again, err := Mount(l, BackendBrowse)
	if err != nil {
		t.Fatal(err)
	}
	again()
}

func TestMountFailsAndCleansUpWhenTheBackendCannotLoad(t *testing.T) {
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	l, _, err := loader.Start(root, loader.Options{Lookup: func(string) (registry.Factory, bool) { return nil, false }})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Mount(l, BackendBrowse); err == nil || err.Error() != "directory-picker-auto: failed to load @deepseek-ai/dsh-host-directory-picker-browse" {
		t.Fatal(err)
	}
	if len(l.Root.Data()) != 0 {
		t.Fatal("entries survived the failed mount")
	}
}
