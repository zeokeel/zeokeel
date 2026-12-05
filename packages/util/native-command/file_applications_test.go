// Port of DSH packages/util/native-command/tests/file-applications.spec.ts.

package nativecommand

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"os"
	"strings"
	"testing"
)

var music = NativeFileApplication{ID: "/Applications/Music.app", Name: "Music", Default: true}

func jsonText(t *testing.T, value any) string {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func darwin(r *recorder) PathOpenerInternals {
	return PathOpenerInternals{Platform: PlatformDarwin, Run: r.run}
}

func TestPassesFilePathsAsArgumentsAndPreservesDefault(t *testing.T) {
	r := newRecorder(stdout(jsonText(t, []NativeFileApplication{music})))
	path := "/tmp/中文 $(touch nope).mp3"
	apps, err := NativeFileApplications(bg, path, darwin(r))
	if err != nil {
		t.Fatal(err)
	}
	eq(t, apps, []NativeFileApplication{music})
	expectCall(t, r.last(), "osascript", []string{"-l", "JavaScript", "-e", macApplications, path, "icons"}, WindowHidden)
}

func TestRejectsMalformedNativeOutput(t *testing.T) {
	bad := jsonText(t, []map[string]any{{"id": music.ID, "name": music.Name, "default": true, "icon": "javascript:alert(1)"}})
	for _, out := range []string{"{}", "[null]", `[{"id":1}]`,
		`[{"id":"/a.app","default":false,"icon":null,"bundle":"b"}]`,
		`[{"id":"/a.app","name":"A","default":false,"icon":null,"bundle":5}]`, bad} {
		t.Run(out, func(t *testing.T) {
			if _, err := NativeFileApplications(bg, "/file.mp3", darwin(newRecorder(stdout(out)))); err == nil {
				t.Fatal("accepted malformed output")
			}
		})
	}
}

func macCopy(id, name string, extra map[string]any) map[string]any {
	entry := map[string]any{"id": id, "name": name, "default": false, "icon": nil}
	for k, v := range extra {
		entry[k] = v
	}
	return entry
}

func ids(apps []NativeFileApplication) []string {
	out := []string{}
	for _, app := range apps {
		out = append(out, app.ID)
	}
	return out
}

func TestCollapsesDuplicateCopiesToDefaultOrNewest(t *testing.T) {
	out := jsonText(t, []map[string]any{
		macCopy("/Applications/Quark.app", "夸克", map[string]any{"default": true, "bundle": "com.quark.desktop", "version": "7.1.5"}),
		macCopy("/Applications/Doubao.app", "豆包", map[string]any{"bundle": "com.bot.pc.doubao", "version": "2.18.12"}),
		macCopy("/Applications/Xcode.app", "Xcode", map[string]any{"bundle": "com.apple.dt.Xcode", "version": "26.2"}),
		macCopy("/Applications/Xcode-26.0.0.app", "Xcode-26.0.0", map[string]any{"bundle": "com.apple.dt.Xcode", "version": "26.0"}),
		macCopy("/stale/WeChat.app", "WeChat", map[string]any{"bundle": "com.tencent.xinWeChat", "version": "4.0"}),
		macCopy("/updates/Quark.app", "夸克", map[string]any{"bundle": "com.quark.desktop", "version": "9.9"}),
		macCopy("/versions/Doubao.app", "豆包", map[string]any{"bundle": "com.bot.pc.doubao", "version": "2.25.16"}),
		macCopy("/Applications/WeChat.app", "WeChat", map[string]any{"default": true, "bundle": "com.tencent.xinWeChat", "version": "3.9"}),
		macCopy("/script-a.app", "Script", nil),
		macCopy("/script-b.app", "Script", map[string]any{"bundle": nil, "version": nil}),
	})
	apps, err := NativeFileApplications(bg, "/file.txt", darwin(newRecorder(stdout(out))))
	if err != nil {
		t.Fatal(err)
	}
	eq(t, ids(apps), []string{
		"/Applications/Quark.app",
		"/versions/Doubao.app",
		"/Applications/Xcode.app",
		"/Applications/Xcode-26.0.0.app",
		"/Applications/WeChat.app",
		"/script-a.app",
		"/script-b.app",
	})
	eq(t, apps[4].Default, true)
	for _, app := range apps {
		var fields map[string]any
		must(t, json.Unmarshal([]byte(jsonText(t, app)), &fields))
		if _, ok := fields["bundle"]; ok {
			t.Fatalf("grouping metadata leaked: %v", fields)
		}
		if _, ok := fields["version"]; ok {
			t.Fatalf("grouping metadata leaked: %v", fields)
		}
	}
}

func TestKeepsFirstCopyOnVersionTies(t *testing.T) {
	copyOf := func(id, bundle string, version ...string) map[string]any {
		entry := map[string]any{"id": id, "name": bundle, "default": false, "icon": nil, "bundle": bundle}
		if len(version) > 0 {
			entry["version"] = version[0]
		}
		return entry
	}
	out := jsonText(t, []map[string]any{
		copyOf("/a/H.app", "h", "1.0"), copyOf("/b/H.app", "h", "1.0.0"),
		copyOf("/a/N.app", "n"), copyOf("/b/N.app", "n"),
		copyOf("/a/V.app", "v", ""), copyOf("/b/V.app", "v", "0.1"),
		copyOf("/a/W.app", "w", "0.1"), copyOf("/b/W.app", "w"),
	})
	apps, err := NativeFileApplications(bg, "/file.txt", darwin(newRecorder(stdout(out))))
	if err != nil {
		t.Fatal(err)
	}
	eq(t, ids(apps), []string{"/a/H.app", "/a/N.app", "/b/V.app", "/a/W.app"})
}

func TestRejectsMalformedCopyEvenWhenDedupeWouldDiscardIt(t *testing.T) {
	out := jsonText(t, []map[string]any{
		{"id": music.ID, "name": "Music", "default": true, "icon": nil, "bundle": "com.apple.Music", "version": "2.0"},
		{"id": "/updates/Music.app", "name": "Music", "icon": nil, "bundle": "com.apple.Music", "version": "1.0"},
	})
	_, err := NativeFileApplications(bg, "/file.mp3", darwin(newRecorder(stdout(out))))
	errorContains(t, err, "Invalid native application entry")
}

func TestLaunchesOnlyCurrentlyRegisteredApplication(t *testing.T) {
	r := newRecorder(stdout(jsonText(t, []NativeFileApplication{music})))
	if err := OpenNativeFileApplication(bg, "/file.mp3", music.ID, darwin(r)); err != nil {
		t.Fatal(err)
	}
	expectCall(t, r.calls[0], "osascript", []string{"-l", "JavaScript", "-e", macApplications, "/file.mp3", "handlers"}, WindowHidden)
	expectCall(t, r.last(), "open", []string{"-a", music.ID, "/file.mp3"}, WindowHidden)
	r.calls = nil
	errorContains(t, OpenNativeFileApplication(bg, "/file.mp3", "/arbitrary.app", darwin(r)), "not registered")
	eq(t, len(r.calls), 1)
}

func TestLaunchesRegisteredCopyCollapsedOutOfDisplay(t *testing.T) {
	out := jsonText(t, []map[string]any{
		{"id": music.ID, "name": "Music", "default": true, "icon": nil, "bundle": "com.apple.Music", "version": "2.0"},
		{"id": "/updates/Music.app", "name": "Music", "default": false, "icon": nil, "bundle": "com.apple.Music", "version": "1.0"},
	})
	r := newRecorder(stdout(out))
	shown, err := NativeFileApplications(bg, "/file.mp3", darwin(r))
	if err != nil {
		t.Fatal(err)
	}
	eq(t, ids(shown), []string{music.ID})
	if err := OpenNativeFileApplication(bg, "/file.mp3", "/updates/Music.app", darwin(r)); err != nil {
		t.Fatal(err)
	}
	expectCall(t, r.last(), "open", []string{"-a", "/updates/Music.app", "/file.mp3"}, WindowHidden)
}

func TestDoesNotQueryAfterCancellationOrOnUnsupportedPlatforms(t *testing.T) {
	r := newRecorder(nil)
	apps, err := NativeFileApplications(bg, "/file.mp3", PathOpenerInternals{Platform: "freebsd", Run: r.run})
	if err != nil {
		t.Fatal(err)
	}
	eq(t, apps, []NativeFileApplication{})
	ctx, cancel := context.WithCancel(bg)
	cancel()
	if _, err := NativeFileApplications(ctx, "/file.mp3", darwin(r)); err == nil {
		t.Fatal("aborted query resolved")
	}
	eq(t, len(r.calls), 0)
}

func TestUsesProductionAdapterAndCurrentPlatformByDefault(t *testing.T) {
	app := jsonText(t, []NativeFileApplication{music})
	r := newRecorder(func(_ context.Context, command string, _ []string) (NativeCommandResult, error) {
		switch command {
		case "gio":
			return NativeCommandResult{Stdout: "standard::content-type: audio/mpeg"}, nil
		case "env":
			return NativeCommandResult{Stdout: "No applications found"}, nil
		case "wslpath":
			return NativeCommandResult{Stdout: `C:\file.mp3` + "\n"}, nil
		}
		return NativeCommandResult{Stdout: app}, nil
	})
	withDefaultRunner(t, r.run)
	apps, err := NativeFileApplications(bg, "/file.mp3", PathOpenerInternals{})
	if err != nil {
		t.Fatal(err)
	}
	switch {
	case CurrentPlatform() == PlatformLinux && !IsWsl(HostEnvironmentFacts{}):
		eq(t, apps, []NativeFileApplication{})
	case CurrentPlatform() == PlatformLinux, CurrentPlatform() == PlatformDarwin, CurrentPlatform() == PlatformWin32:
		eq(t, apps, []NativeFileApplication{music})
	}
	if err := OpenNativeFileApplication(bg, "/file.mp3", music.ID, PathOpenerInternals{Platform: PlatformDarwin}); err != nil {
		t.Fatal(err)
	}
	expectCall(t, r.last(), "open", []string{"-a", music.ID, "/file.mp3"}, WindowHidden)
}

func TestEncodesWindowsQueryAndInvocationDataSeparately(t *testing.T) {
	var scripts []string
	r := newRecorder(func(_ context.Context, _ string, args []string) (NativeCommandResult, error) {
		data, err := os.ReadFile(args[len(args)-1])
		if err != nil {
			return NativeCommandResult{}, err
		}
		scripts = append(scripts, string(data))
		return NativeCommandResult{Stdout: jsonText(t, []NativeFileApplication{music})}, nil
	})
	path := `C:\测试\a'; write-host nope.mp3`
	win := PathOpenerInternals{Platform: PlatformWin32, Run: r.run}
	apps, err := NativeFileApplications(bg, path, win)
	if err != nil {
		t.Fatal(err)
	}
	eq(t, apps, []NativeFileApplication{music})
	encoded := base64.StdEncoding.EncodeToString([]byte(path))
	if !strings.Contains(scripts[0], encoded) || strings.Contains(scripts[0], path) || !strings.Contains(scripts[0], "::List($path)") {
		t.Fatalf("query script does not encode the path:\n%s", scripts[0][len(scripts[0])-400:])
	}
	if err := OpenNativeFileApplication(bg, path, music.ID, win); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(scripts[1], "::Open($path, $application)") {
		t.Fatal("invocation script does not open")
	}
	eq(t, r.calls[1].Command, "powershell.exe")
	eq(t, r.calls[1].Args[:6], []string{"-NoProfile", "-NonInteractive", "-STA", "-ExecutionPolicy", "Bypass", "-File"})
	eq(t, len(r.calls[1].Args), 7)
	// PowerShell 5.1 reads a -File script as ANSI without the BOM.
	if !strings.HasPrefix(scripts[1], "\uFEFF") {
		t.Fatal("script lacks the UTF-8 BOM")
	}
	if _, err := os.Stat(r.calls[1].Args[6]); !os.IsNotExist(err) {
		t.Fatal("temporary script was not removed")
	}
}

func TestKeepsWindowsCommandLineBelowCreateProcessLimit(t *testing.T) {
	r := newRecorder(stdout("[]"))
	paths := []string{`C:\work\` + strings.Repeat("测", 210) + ".txt", `C:\work\` + strings.Repeat("测", 3000) + ".txt"}
	for _, path := range paths {
		if _, err := NativeFileApplications(bg, path, PathOpenerInternals{Platform: PlatformWin32, Run: r.run}); err != nil {
			t.Fatal(err)
		}
	}
	eq(t, len(r.calls), len(paths))
	for i, c := range r.calls {
		line := strings.Join(append([]string{c.Command}, c.Args...), " ")
		if len([]rune(line)) >= 1000 || !strings.Contains(line, "powershell.exe") || !strings.Contains(line, "-File") ||
			strings.Contains(line, paths[i]) || strings.Contains(line, base64.StdEncoding.EncodeToString([]byte(paths[i]))) {
			t.Fatalf("command line %q", line)
		}
	}
}

func TestUsesWindowsDesktopForWSLPaths(t *testing.T) {
	app := jsonText(t, []NativeFileApplication{music})
	r := newRecorder(func(_ context.Context, command string, _ []string) (NativeCommandResult, error) {
		if command == "wslpath" {
			return NativeCommandResult{Stdout: `C:\音频.mp3` + "\n"}, nil
		}
		return NativeCommandResult{Stdout: app}, nil
	})
	facts := PathOpenerInternals{Platform: PlatformLinux, OSRelease: "microsoft", Env: map[string]string{}, Run: r.run}
	apps, err := NativeFileApplications(bg, "/mnt/c/音频.mp3", facts)
	if err != nil {
		t.Fatal(err)
	}
	eq(t, apps, []NativeFileApplication{music})
	if err := OpenNativeFileApplication(bg, "/mnt/c/音频.mp3", music.ID, facts); err != nil {
		t.Fatal(err)
	}
	expectCall(t, r.calls[0], "wslpath", []string{"-w", "/mnt/c/音频.mp3"}, WindowHidden)
	facts.Run = newRecorder(stdout("")).run
	_, err = NativeFileApplications(bg, "/a", facts)
	errorContains(t, err, "no Windows path")
}

func TestUsesProductionDefaultsForLinuxAndWSL(t *testing.T) {
	app := jsonText(t, []NativeFileApplication{music})
	withDefaultRunner(t, newRecorder(func(_ context.Context, command string, _ []string) (NativeCommandResult, error) {
		switch command {
		case "gio":
			return NativeCommandResult{Stdout: "standard::content-type: audio/mpeg"}, nil
		case "env":
			return NativeCommandResult{Stdout: "No applications found"}, nil
		case "wslpath":
			return NativeCommandResult{Stdout: `C:\file.mp3` + "\n"}, nil
		}
		return NativeCommandResult{Stdout: app}, nil
	}).run)
	apps, err := NativeFileApplications(bg, "/file.mp3", PathOpenerInternals{Platform: PlatformLinux, OSRelease: "linux"})
	if err != nil {
		t.Fatal(err)
	}
	if !IsWsl(HostEnvironmentFacts{Platform: PlatformLinux, OSRelease: "linux"}) {
		eq(t, apps, []NativeFileApplication{})
	}
	apps, err = NativeFileApplications(bg, "/file.mp3", PathOpenerInternals{Platform: PlatformLinux, OSRelease: "microsoft", Env: map[string]string{}})
	if err != nil {
		t.Fatal(err)
	}
	eq(t, apps, []NativeFileApplication{music})
}

func TestCompareVersionsFollowsJavaScriptNumber(t *testing.T) {
	eq(t, compareVersions("1.0", "1.0.0"), 0)
	eq(t, compareVersions("", "0.1") < 0, true)
	eq(t, compareVersions("2.x", "2.0"), 0)
	eq(t, compareVersions("0x10", "15") > 0, true)
	eq(t, compareVersions(" 3 ", "3"), 0)
}
