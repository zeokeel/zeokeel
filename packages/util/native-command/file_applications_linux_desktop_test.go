// Port of DSH packages/util/native-command/tests/file-applications-linux.spec.ts.

package nativecommand

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"testing"
)

type linuxFixture struct {
	root  string
	r     *recorder
	facts PathOpenerInternals
}

func newLinuxFixture(t *testing.T) linuxFixture {
	t.Helper()
	root := t.TempDir()
	must(t, os.MkdirAll(filepath.Join(root, "applications", "nested"), 0o755))
	must(t, os.Mkdir(filepath.Join(root, "pixmaps"), 0o755))
	must(t, os.WriteFile(filepath.Join(root, "applications", "player.desktop"), []byte("[Desktop Entry]\nName=Player\nName[zh_CN]=播放器\nIcon=player\nExec=player %f\n[Desktop Action Extra]\nName=Wrong\n"), 0o644))
	must(t, os.WriteFile(filepath.Join(root, "applications", "nested", "other.desktop"), []byte("[Desktop Entry]\nName=Other\nExec=other %f\n"), 0o644))
	must(t, os.WriteFile(filepath.Join(root, "pixmaps", "player.svg"), []byte(`<svg xmlns="http://www.w3.org/2000/svg"/>`), 0o644))
	r := newRecorder(func(_ context.Context, command string, args []string) (NativeCommandResult, error) {
		switch {
		case command == "gio" && args[0] == "info":
			return NativeCommandResult{Stdout: "  standard::content-type: audio/mpeg\n"}, nil
		case command == "env":
			return NativeCommandResult{Stdout: "Default application for audio/mpeg: player.desktop\nRegistered applications:\n  player.desktop\n  nested-other.desktop\n  missing.desktop\nRecommended applications:\n  player.desktop\n"}, nil
		}
		return NativeCommandResult{}, nil
	})
	return linuxFixture{root, r, PathOpenerInternals{Platform: PlatformLinux, OSRelease: "linux",
		Env: map[string]string{"XDG_DATA_HOME": root, "XDG_DATA_DIRS": "", "LANG": "zh_CN.UTF-8"}, Run: r.run}}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestDeduplicatesGIOHandlersResolvesNestedIdsLocalizesAndReusesArtwork(t *testing.T) {
	f := newLinuxFixture(t)
	apps, err := NativeFileApplications(bg, "/file.mp3", f.facts)
	if err != nil {
		t.Fatal(err)
	}
	eq(t, len(apps), 2)
	if apps[0].Icon == nil || !regexp.MustCompile(`^data:image/svg\+xml;base64,`).MatchString(*apps[0].Icon) {
		t.Fatalf("icon = %v", apps[0].Icon)
	}
	apps[0].Icon = nil
	eq(t, apps, []NativeFileApplication{
		{ID: filepath.Join(f.root, "applications", "player.desktop"), Name: "播放器", Default: true},
		{ID: filepath.Join(f.root, "applications", "nested", "other.desktop"), Name: "Other"},
	})
	if err := OpenNativeFileApplication(bg, "/file.mp3", apps[0].ID, f.facts); err != nil {
		t.Fatal(err)
	}
	expectCall(t, f.r.last(), "gio", []string{"launch", apps[0].ID, "/file.mp3"}, WindowHidden)
	errorContains(t, OpenNativeFileApplication(bg, "/file.mp3", "/unregistered.desktop", f.facts), "not registered")
}

func TestKeepsNondefaultApplicationsAndOmitsHiddenOrUnnamedEntries(t *testing.T) {
	f := newLinuxFixture(t)
	must(t, os.WriteFile(filepath.Join(f.root, "applications", "player.desktop"), []byte("[Desktop Entry]\nHidden=true\nName=Hidden\n"), 0o644))
	must(t, os.WriteFile(filepath.Join(f.root, "applications", "unnamed.desktop"), []byte("[Desktop Entry]\nExec=unnamed\n"), 0o644))
	f.r.impl = func(_ context.Context, command string, _ []string) (NativeCommandResult, error) {
		if command == "gio" {
			return NativeCommandResult{Stdout: "standard::content-type: audio/mpeg"}, nil
		}
		return NativeCommandResult{Stdout: "Registered applications:\n  player.desktop\n  unnamed.desktop\n  nested-other.desktop\n"}, nil
	}
	apps, err := NativeFileApplications(bg, "/file.mp3", f.facts)
	if err != nil {
		t.Fatal(err)
	}
	eq(t, apps, []NativeFileApplication{{ID: filepath.Join(f.root, "applications", "nested", "other.desktop"), Name: "Other"}})
}

func TestRejectsMissingContentTypeMetadata(t *testing.T) {
	f := newLinuxFixture(t)
	f.r.impl = stdout("no content type")
	_, err := NativeFileApplications(bg, "/file.mp3", f.facts)
	errorContains(t, err, "content type")
}

func TestToleratesAbsentRootsAndDirectoryShapedIcons(t *testing.T) {
	f := newLinuxFixture(t)
	icon := filepath.Join(f.root, "folder.png")
	must(t, os.Mkdir(icon, 0o755))
	if DesktopApplicationIcon(icon, nil) != nil {
		t.Fatal("directory read as an icon")
	}
	facts := f.facts
	facts.Env = map[string]string{"XDG_DATA_HOME": f.root, "XDG_DATA_DIRS": filepath.Join(f.root, "absent")}
	apps, err := NativeFileApplications(bg, "/file.mp3", facts)
	if err != nil {
		t.Fatal(err)
	}
	eq(t, apps[0].Name, "Player")
}

func TestDesktopEntryFieldsReadOnlyTheMainSection(t *testing.T) {
	eq(t, DesktopEntryFields("# c\n[Desktop Entry]\r\n Name = A \n#Icon=x\nbad\n=v\n[Desktop Action X]\nName=B\n"), map[string]string{"Name": "A"})
	eq(t, DesktopDataDirectories("/h", map[string]string{}), []string{"/h/.local/share", "/usr/local/share", "/usr/share"})
}
