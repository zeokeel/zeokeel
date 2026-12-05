// Port of DSH packages/util/native-command/tests/path-opener.spec.ts.

package nativecommand

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

var bg = context.Background()

func linuxFacts(release string, env map[string]string, r *recorder) PathOpenerInternals {
	return PathOpenerInternals{Platform: PlatformLinux, OSRelease: release, Env: env, Run: r.run}
}

// native path opener

func TestOpensWithMacOSOpen(t *testing.T) {
	r := newRecorder(nil)
	if err := OpenNativePath(bg, "/Users/test/file.txt", PathOpenerInternals{Platform: PlatformDarwin, Run: r.run}); err != nil {
		t.Fatal(err)
	}
	expectCall(t, r.last(), "open", []string{"/Users/test/file.txt"}, WindowHidden)
}

func TestBypassesMacOSAssociationsForTextDocuments(t *testing.T) {
	r := newRecorder(nil)
	if err := OpenNativeTextFile(bg, "/Users/test/settings.yaml", PathOpenerInternals{Platform: PlatformDarwin, Run: r.run}); err != nil {
		t.Fatal(err)
	}
	expectCall(t, r.last(), "open", []string{"-t", "/Users/test/settings.yaml"}, WindowHidden)
}

func TestUsesLinuxDesktopAssociationForTextDocuments(t *testing.T) {
	r := newRecorder(nil)
	if err := OpenNativeTextFile(bg, "/tmp/settings.yaml", linuxFacts("6.8.0-generic", map[string]string{}, r)); err != nil {
		t.Fatal(err)
	}
	expectCall(t, r.last(), "xdg-open", []string{"/tmp/settings.yaml"}, WindowHidden)
}

func TestHandsWSLTextDocumentsToWindows(t *testing.T) {
	for _, c := range []struct {
		label   string
		env     map[string]string
		release string
	}{
		{"distribution marker", map[string]string{"WSL_DISTRO_NAME": "Ubuntu"}, "6.8.0-generic"},
		{"interop marker", map[string]string{"WSL_INTEROP": "/run/WSL/123_interop"}, "6.8.0-generic"},
		{"kernel release", map[string]string{}, "5.15.153.1-microsoft-standard-WSL2"},
	} {
		t.Run(c.label, func(t *testing.T) {
			r := newRecorder(func(_ context.Context, command string, _ []string) (NativeCommandResult, error) {
				if command == "wslpath" {
					return NativeCommandResult{Stdout: `\\wsl.localhost\Ubuntu\home\test user\settings.yaml` + "\r\n"}, nil
				}
				return NativeCommandResult{}, nil
			})
			if err := OpenNativeTextFile(bg, "/home/test user/settings.yaml", linuxFacts(c.release, c.env, r)); err != nil {
				t.Fatal(err)
			}
			eq(t, len(r.calls), 2)
			expectCall(t, r.calls[0], "wslpath", []string{"-w", "/home/test user/settings.yaml"}, WindowHidden)
			expectCall(t, r.calls[1], "explorer.exe", []string{"file://wsl.localhost/Ubuntu/home/test%20user/settings.yaml"}, WindowVisible)
		})
	}
}

func TestRejectsEmptyWSLTranslationBeforeInvokingWindows(t *testing.T) {
	r := newRecorder(stdout("\r\n"))
	err := OpenNativeTextFile(bg, "/home/test/settings.yaml", linuxFacts("6.8.0-generic", map[string]string{"WSL_DISTRO_NAME": "Ubuntu"}, r))
	errorContains(t, err, "wslpath returned no Windows path")
	eq(t, len(r.calls), 1)
}

func TestDoesNotInvokeWindowsWhenAbortedDuringTranslation(t *testing.T) {
	ctx, cancel := context.WithCancelCause(bg)
	r := newRecorder(func(context.Context, string, []string) (NativeCommandResult, error) {
		cancel(errors.New("closed"))
		return NativeCommandResult{Stdout: `\\wsl.localhost\Ubuntu\home\test\settings.yaml` + "\n"}, nil
	})
	err := OpenNativeTextFile(ctx, "/home/test/settings.yaml", linuxFacts("6.8.0-generic", map[string]string{"WSL_DISTRO_NAME": "Ubuntu"}, r))
	errorContains(t, err, "closed")
	eq(t, len(r.calls), 1)
}

func TestOpensThroughTheOneEncodedExplorerTarget(t *testing.T) {
	for _, c := range [][2]string{
		{`C:\work\o'reilly, & 100%.txt`, "file:///C:/work/o'reilly%2C%20&%20100%25.txt"},
		{`C:\work\plain.txt`, "file:///C:/work/plain.txt"},
		{`C:\work\my report.txt`, "file:///C:/work/my%20report.txt"},
		{`C:\work\key=value.txt`, "file:///C:/work/key%3Dvalue.txt"},
		{`C:\my files\报告,#%.txt`, "file:///C:/my%20files/报告%2C%23%25.txt"},
		{`C:\目录\a,b=c.txt`, "file:///C:/目录/a%2Cb%3Dc.txt"},
		{`C:\工作\报告 2026.txt`, "file:///C:/工作/报告%202026.txt"},
		{`\\server\share\a,b.txt`, "file://server/share/a%2Cb.txt"},
		{`\\?\C:\work\a,b.txt`, "file:///C:/work/a%2Cb.txt"},
		{`\\?\UNC\server\share\a,b.txt`, "file://server/share/a%2Cb.txt"},
		{`\\.\C:\work\a,b.txt`, "file://./C:/work/a%2Cb.txt"},
		{`\\wsl$\Ubuntu\home\t,est a.txt`, "file://wsl$/Ubuntu/home/t%2Cest%20a.txt"},
	} {
		t.Run(c[0], func(t *testing.T) {
			r := newRecorder(nil)
			if err := OpenNativePath(bg, c[0], PathOpenerInternals{Platform: PlatformWin32, Run: r.run}); err != nil {
				t.Fatal(err)
			}
			eq(t, len(r.calls), 1)
			expectCall(t, r.calls[0], "explorer.exe", []string{c[1]}, WindowVisible)
		})
	}
}

// The corpus was produced by Node 24's pathToFileURL plus DSH's
// explorerTarget transforms on a POSIX host.
func TestExplorerTargetMatchesNodeCorpus(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("testdata", "explorer-targets.json"))
	if err != nil {
		t.Fatal(err)
	}
	var corpus []struct {
		Path   string `json:"path"`
		Target string `json:"target"`
		Error  string `json:"error"`
	}
	if err := json.Unmarshal(data, &corpus); err != nil {
		t.Fatal(err)
	}
	for _, c := range corpus {
		if c.Path == `C:\` && runtime.GOOS == "windows" {
			continue // host-separator dependent; see the next test
		}
		target, err := explorerTarget(c.Path)
		if c.Error != "" {
			if err == nil {
				t.Errorf("%q: want error %s, got %q", c.Path, c.Error, target)
			}
			continue
		}
		if err != nil || target != c.Target {
			t.Errorf("%q: got %q (%v), want %q", c.Path, target, err, c.Target)
		}
	}
}

func TestEncodesSeparatorTerminatedDriveRootAsHostResolvesIt(t *testing.T) {
	r := newRecorder(nil)
	if err := OpenNativePath(bg, `C:\`, PathOpenerInternals{Platform: PlatformWin32, Run: r.run}); err != nil {
		t.Fatal(err)
	}
	want := "file:///C://"
	if runtime.GOOS == "windows" {
		want = "file:///C:/"
	}
	expectCall(t, r.calls[0], "explorer.exe", []string{want}, WindowVisible)
}

func TestEncodesDirectoryTargetLikeFileTarget(t *testing.T) {
	r := newRecorder(nil)
	if err := OpenNativeAssociatedPath(bg, `C:\work\dir,comma`, PathOpenerInternals{Platform: PlatformWin32, Run: r.run}); err != nil {
		t.Fatal(err)
	}
	expectCall(t, r.last(), "explorer.exe", []string{"file:///C:/work/dir%2Ccomma"}, WindowVisible)
}

func TestUsesWindowsAssociationForTextDocuments(t *testing.T) {
	r := newRecorder(nil)
	if err := OpenNativeTextFile(bg, `C:\work\settings.yaml`, PathOpenerInternals{Platform: PlatformWin32, Run: r.run}); err != nil {
		t.Fatal(err)
	}
	expectCall(t, r.last(), "explorer.exe", []string{"file:///C:/work/settings.yaml"}, WindowVisible)
}

func TestOpensWithLinuxXdgOpen(t *testing.T) {
	r := newRecorder(nil)
	if err := OpenNativePath(bg, "/tmp/a.txt", linuxFacts("6.8.0-generic", map[string]string{"WSL_DISTRO_NAME": "", "WSL_INTEROP": ""}, r)); err != nil {
		t.Fatal(err)
	}
	expectCall(t, r.last(), "xdg-open", []string{"/tmp/a.txt"}, WindowHidden)
}

func TestRejectsUnsupportedPlatforms(t *testing.T) {
	errorContains(t, OpenNativePath(bg, "/x", PathOpenerInternals{Platform: "freebsd"}), "unsupported on freebsd")
}

func TestUsesCurrentProcessPlatformWithoutOverride(t *testing.T) {
	r := newRecorder(nil)
	if err := OpenNativePath(bg, "/tmp/platform-default.txt", PathOpenerInternals{OSRelease: "6.8.0-generic", Env: map[string]string{}, Run: r.run}); err != nil &&
		CurrentPlatform() != PlatformWin32 && CurrentPlatform() != PlatformLinux && CurrentPlatform() != PlatformDarwin {
		return
	} else if err != nil {
		t.Fatal(err)
	}
	want := "open"
	switch CurrentPlatform() {
	case PlatformWin32:
		want = "explorer.exe"
	case PlatformLinux:
		want = "xdg-open"
	}
	eq(t, r.calls[0].Command, want)
}

func TestSamplesAmbientWSLMarkersAndKernelRelease(t *testing.T) {
	ambient := IsWsl(HostEnvironmentFacts{Platform: PlatformLinux})
	r := newRecorder(func(_ context.Context, command string, _ []string) (NativeCommandResult, error) {
		if command == "wslpath" {
			return NativeCommandResult{Stdout: `C:\settings.yaml` + "\n"}, nil
		}
		return NativeCommandResult{}, nil
	})
	if err := OpenNativePath(bg, "/tmp/ambient-facts.yaml", PathOpenerInternals{Platform: PlatformLinux, Run: r.run}); err != nil {
		t.Fatal(err)
	}
	want := "xdg-open"
	if ambient {
		want = "wslpath"
	}
	eq(t, r.calls[0].Command, want)
}

func TestKeepsExplorerWindowsVisibleThroughDefaultAdapter(t *testing.T) {
	for name, open := range map[string]func(context.Context, string, PathOpenerInternals) error{
		"open": OpenNativePath, "reveal": RevealNativePath,
	} {
		t.Run(name, func(t *testing.T) {
			r := newRecorder(nil)
			withDefaultRunner(t, r.run)
			if err := open(bg, `C:\work\report.txt`, PathOpenerInternals{Platform: PlatformWin32}); err != nil {
				t.Fatal(err)
			}
			eq(t, r.last().Command, "explorer.exe")
			eq(t, r.last().Window, WindowVisible)
		})
	}
}

func TestDefaultAdapterPreservesCommandFailures(t *testing.T) {
	r := newRecorder(nil)
	withDefaultRunner(t, r.run)
	if err := OpenNativePath(bg, "/tmp/default.txt", PathOpenerInternals{Platform: PlatformDarwin}); err != nil {
		t.Fatal(err)
	}
	expectCall(t, r.calls[0], "open", []string{"/tmp/default.txt"}, WindowHidden)

	cause := errors.New("open failed")
	failure := &CommandError{Message: "open failed", Code: 1, Stdout: "partial output", Stderr: "failure details", Cause: cause}
	r.impl = func(context.Context, string, []string) (NativeCommandResult, error) {
		return NativeCommandResult{}, failure
	}
	err := OpenNativePath(bg, "/tmp/missing.txt", PathOpenerInternals{Platform: PlatformDarwin})
	if err != failure || !errors.Is(err, cause) {
		t.Fatalf("err = %v", err)
	}
}

// browser-renderable documents

const lsPlist = `{
    LSHandlers = (
        {
            LSHandlerPreferredVersions =             {
                LSHandlerRoleAll = "-";
            };
            LSHandlerRoleAll = "com.google.chrome";
            LSHandlerURLScheme = https;
        }
    );
}`

func TestOpensPageWithDefaultBrowserOnDarwin(t *testing.T) {
	r := newRecorder(func(_ context.Context, command string, _ []string) (NativeCommandResult, error) {
		if command == "defaults" {
			return NativeCommandResult{Stdout: lsPlist}, nil
		}
		return NativeCommandResult{}, nil
	})
	if err := OpenNativePath(bg, "/w/page.html", PathOpenerInternals{Platform: PlatformDarwin, Run: r.run}); err != nil {
		t.Fatal(err)
	}
	eq(t, r.commands(), [][]string{
		{"defaults", "read", "com.apple.LaunchServices/com.apple.launchservices.secure"},
		{"open", "-b", "com.google.chrome", "/w/page.html"},
	})
}

func TestLeavesOtherDocumentsToDefaultApplication(t *testing.T) {
	r := newRecorder(nil)
	if err := OpenNativePath(bg, "/w/report.md", PathOpenerInternals{Platform: PlatformDarwin, Run: r.run}); err != nil {
		t.Fatal(err)
	}
	eq(t, r.commands(), [][]string{{"open", "/w/report.md"}})
}

func TestFallsBackWhenNoBrowserCanBeNamed(t *testing.T) {
	r := newRecorder(func(_ context.Context, command string, _ []string) (NativeCommandResult, error) {
		if command == "defaults" {
			return NativeCommandResult{}, errors.New("domain not found")
		}
		return NativeCommandResult{}, nil
	})
	if err := OpenNativePath(bg, "/w/page.html", PathOpenerInternals{Platform: PlatformDarwin, Run: r.run}); err != nil {
		t.Fatal(err)
	}
	eq(t, r.commands(), [][]string{
		{"defaults", "read", "com.apple.LaunchServices/com.apple.launchservices.secure"},
		{"open", "/w/page.html"},
	})

	bare := newRecorder(stdout("{ LSHandlers = ( ); }"))
	if err := OpenNativePath(bg, "/w/page.html", PathOpenerInternals{Platform: PlatformDarwin, Run: bare.run}); err != nil {
		t.Fatal(err)
	}
	eq(t, bare.commands()[1], []string{"open", "/w/page.html"})
}

func TestHonorsBrowserOnLinuxAndLeavesWindowsToAssociation(t *testing.T) {
	linux := newRecorder(nil)
	if err := OpenNativePath(bg, "/w/page.html", linuxFacts("6.8.0-generic", map[string]string{"BROWSER": "firefox"}, linux)); err != nil {
		t.Fatal(err)
	}
	eq(t, linux.commands(), [][]string{{"firefox", "/w/page.html"}})

	bare := newRecorder(nil)
	if err := OpenNativePath(bg, "/w/page.html", linuxFacts("6.8.0-generic", map[string]string{}, bare)); err != nil {
		t.Fatal(err)
	}
	eq(t, bare.commands(), [][]string{{"xdg-open", "/w/page.html"}})

	win := newRecorder(nil)
	if err := OpenNativePath(bg, `C:\w\page.html`, PathOpenerInternals{Platform: PlatformWin32, Run: win.run}); err != nil {
		t.Fatal(err)
	}
	eq(t, win.calls[0].Command, "explorer.exe")
}

func TestHandsBrowserRenderableWSLPathsToWindows(t *testing.T) {
	r := newRecorder(func(_ context.Context, command string, _ []string) (NativeCommandResult, error) {
		if command == "wslpath" {
			return NativeCommandResult{Stdout: `C:\workspace\page.html` + "\n"}, nil
		}
		return NativeCommandResult{}, nil
	})
	if err := OpenNativePath(bg, "/home/test/page.html", linuxFacts("5.15.153.1-microsoft-standard-WSL2", map[string]string{"BROWSER": "firefox"}, r)); err != nil {
		t.Fatal(err)
	}
	eq(t, r.commands(), [][]string{
		{"wslpath", "-w", "/home/test/page.html"},
		{"explorer.exe", "file:///C:/workspace/page.html"},
	})
}

// canOpenNativePath

func TestCanOpenNativePathOnDesktopPlatforms(t *testing.T) {
	eq(t, CanOpenNativePath(PathOpenerInternals{Platform: PlatformDarwin, Env: map[string]string{}}), true)
	eq(t, CanOpenNativePath(PathOpenerInternals{Platform: PlatformWin32, Env: map[string]string{}}), true)
}

func TestCanOpenNativePathRequiresDisplayOrWSLOnLinux(t *testing.T) {
	linux := func(env map[string]string) PathOpenerInternals {
		return PathOpenerInternals{Platform: PlatformLinux, OSRelease: "6.8.0-generic", Env: env}
	}
	eq(t, CanOpenNativePath(linux(map[string]string{})), false)
	eq(t, CanOpenNativePath(linux(map[string]string{"DISPLAY": ":0"})), true)
	eq(t, CanOpenNativePath(linux(map[string]string{"WAYLAND_DISPLAY": "wayland-0"})), true)
	eq(t, CanOpenNativePath(PathOpenerInternals{Platform: PlatformLinux, OSRelease: "5.15.153.1-microsoft-standard-WSL2", Env: map[string]string{}}), true)
}

func TestCanOpenNativePathOnUnsupportedPlatform(t *testing.T) {
	eq(t, CanOpenNativePath(PathOpenerInternals{Platform: "freebsd", Env: map[string]string{}}), false)
}

func TestCanOpenNativePathSamplesAmbientEnvironment(t *testing.T) {
	marked := func(name string) bool { return os.Getenv(name) != "" }
	want := marked("WSL_DISTRO_NAME") || marked("WSL_INTEROP") || marked("DISPLAY") || marked("WAYLAND_DISPLAY")
	eq(t, CanOpenNativePath(PathOpenerInternals{Platform: PlatformLinux, OSRelease: "6.8.0-generic"}), want)
}

func TestCanOpenNativePathSamplesAmbientPlatform(t *testing.T) {
	eq(t, CanOpenNativePath(PathOpenerInternals{}), CanOpenNativePath(PathOpenerInternals{Platform: CurrentPlatform()}))
}

// native file manager

func TestRevealsThroughNativeFileManager(t *testing.T) {
	for _, c := range []struct {
		platform string
		manager  NativeFileManager
		path     string
		command  string
		args     []string
	}{
		{PlatformDarwin, FileManagerFinder, "/tmp/my report.txt", "open", []string{"-R", "/tmp/my report.txt"}},
		{PlatformWin32, FileManagerExplorer, `C:\work\my report.txt`, "explorer.exe", []string{"/select,", "file:///C:/work/my%20report.txt"}},
		{PlatformLinux, FileManagerDirectory, "/tmp/a $b; report.txt", "xdg-open", []string{"/tmp"}},
	} {
		t.Run(c.platform, func(t *testing.T) {
			r := newRecorder(nil)
			internals := PathOpenerInternals{Platform: c.platform, Env: map[string]string{}, OSRelease: "generic", Run: r.run}
			eq(t, NativeFileManagerOf(internals), c.manager)
			if err := RevealNativePath(bg, c.path, internals); err != nil {
				t.Fatal(err)
			}
			window := WindowHidden
			if c.platform == PlatformWin32 {
				window = WindowVisible
			}
			eq(t, len(r.calls), 1)
			expectCall(t, r.calls[0], c.command, c.args, window)
		})
	}
}

func TestSelectsTranslatedWSLPathInExplorer(t *testing.T) {
	r := newRecorder(stdout(`C:\work\报告.txt` + "\r\n"))
	internals := PathOpenerInternals{Platform: PlatformLinux, Env: map[string]string{"WSL_DISTRO_NAME": "Ubuntu"}, Run: r.run}
	eq(t, NativeFileManagerOf(internals), FileManagerExplorer)
	if err := RevealNativePath(bg, "/mnt/c/work/报告.txt", internals); err != nil {
		t.Fatal(err)
	}
	eq(t, r.commands(), [][]string{{"wslpath", "-w", "/mnt/c/work/报告.txt"}, {"explorer.exe", "/select,", "file:///C:/work/报告.txt"}})
}

func TestRefusesEmptyAndCancelledWSLTranslations(t *testing.T) {
	r := newRecorder(nil)
	internals := PathOpenerInternals{Platform: PlatformLinux, Env: map[string]string{}, OSRelease: "microsoft", Run: r.run}
	errorContains(t, RevealNativePath(bg, "/file", internals), "no Windows path")
	ctx, cancel := context.WithCancelCause(bg)
	r.impl = func(context.Context, string, []string) (NativeCommandResult, error) {
		cancel(errors.New("stopped"))
		return NativeCommandResult{Stdout: `C:\file`}, nil
	}
	errorContains(t, RevealNativePath(ctx, "/file", internals), "stopped")
	for _, c := range r.calls {
		eq(t, c.Command, "wslpath")
	}
}

func TestRevealRejectsUnsupportedCancelledAndFailedLaunches(t *testing.T) {
	r := newRecorder(func(context.Context, string, []string) (NativeCommandResult, error) {
		return NativeCommandResult{}, errors.New("desktop failed")
	})
	eq(t, NativeFileManagerOf(PathOpenerInternals{Platform: "aix"}), NativeFileManager(""))
	errorContains(t, RevealNativePath(bg, "/file", PathOpenerInternals{Platform: "aix", Run: r.run}), "unsupported")
	ctx, cancel := context.WithCancelCause(bg)
	cancel(errors.New("cancelled"))
	errorContains(t, RevealNativePath(ctx, "/file", PathOpenerInternals{Run: r.run}), "cancelled")
	eq(t, len(r.calls), 0)
	errorContains(t, RevealNativePath(bg, "/file", PathOpenerInternals{Platform: PlatformDarwin, Run: r.run}), "desktop failed")
	eq(t, NativeFileManagerOf(PathOpenerInternals{Platform: PlatformLinux, Env: map[string]string{}, OSRelease: "6.8.0-generic"}), FileManagerDirectory)
}

func TestUsesNativeRunnerForFileManagerHandoffWhenNoneInjected(t *testing.T) {
	r := newRecorder(func(_ context.Context, command string, _ []string) (NativeCommandResult, error) {
		if command == "wslpath" {
			return NativeCommandResult{Stdout: `C:\work\report.txt`}, nil
		}
		return NativeCommandResult{}, nil
	})
	withDefaultRunner(t, r.run)
	_ = RevealNativePath(bg, "/tmp/report.txt", PathOpenerInternals{})
	if CurrentPlatform() == PlatformDarwin || CurrentPlatform() == PlatformWin32 || CurrentPlatform() == PlatformLinux {
		if len(r.calls) == 0 {
			t.Fatal("default runner not used")
		}
	}
}

func delegated() error { return &CommandError{Message: "delegated", Code: 1} }

func TestAcceptsExplorerDelegateExitThroughNativeRunner(t *testing.T) {
	for _, platform := range []string{PlatformWin32, PlatformLinux} {
		t.Run(platform, func(t *testing.T) {
			withDefaultRunner(t, newRecorder(func(_ context.Context, command string, _ []string) (NativeCommandResult, error) {
				if command == "wslpath" {
					return NativeCommandResult{Stdout: `C:\work\report.txt`}, nil
				}
				return NativeCommandResult{}, delegated()
			}).run)
			path := `C:\work\report.txt`
			if platform == PlatformLinux {
				path = "/mnt/c/work/report.txt"
			}
			if err := RevealNativePath(bg, path, PathOpenerInternals{Platform: platform, Env: map[string]string{"WSL_DISTRO_NAME": "Ubuntu"}}); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestPreservesExplorerFailures(t *testing.T) {
	for _, code := range []any{2, "ENOENT", nil} {
		failure := &CommandError{Message: "launch failed", Code: code}
		withDefaultRunner(t, newRecorder(func(context.Context, string, []string) (NativeCommandResult, error) {
			return NativeCommandResult{}, failure
		}).run)
		err := RevealNativePath(bg, `C:\file.txt`, PathOpenerInternals{Platform: PlatformWin32})
		if err != failure {
			t.Fatalf("code %v: err = %v", code, err)
		}
	}
}

func TestPreservesCancellationOverDelegateExit(t *testing.T) {
	reason := errors.New("cancelled")
	ctx, cancel := context.WithCancelCause(bg)
	r := newRecorder(func(context.Context, string, []string) (NativeCommandResult, error) {
		cancel(reason)
		return NativeCommandResult{}, delegated()
	})
	err := RevealNativePath(ctx, `C:\file.txt`, PathOpenerInternals{Platform: PlatformWin32, Run: r.run})
	if err != reason {
		t.Fatalf("err = %v", err)
	}
}

func TestAcceptsExplorerDelegateExitWhenOpening(t *testing.T) {
	for _, platform := range []string{PlatformWin32, PlatformLinux} {
		t.Run(platform, func(t *testing.T) {
			r := newRecorder(func(_ context.Context, command string, _ []string) (NativeCommandResult, error) {
				if command == "wslpath" {
					return NativeCommandResult{Stdout: `C:\work\settings.yaml`}, nil
				}
				return NativeCommandResult{}, delegated()
			})
			path := `C:\work\settings.yaml`
			if platform == PlatformLinux {
				path = "/mnt/c/work/settings.yaml"
			}
			if err := OpenNativePath(bg, path, PathOpenerInternals{Platform: platform, Env: map[string]string{"WSL_DISTRO_NAME": "Ubuntu"}, Run: r.run}); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestPreservesNonDelegateExplorerFailureWhenOpening(t *testing.T) {
	failure := &CommandError{Message: "launch failed", Code: 2}
	r := newRecorder(func(context.Context, string, []string) (NativeCommandResult, error) {
		return NativeCommandResult{}, failure
	})
	if err := OpenNativePath(bg, `C:\file.txt`, PathOpenerInternals{Platform: PlatformWin32, Run: r.run}); err != failure {
		t.Fatalf("err = %v", err)
	}
}

func TestPreservesSpecialCharactersInRevealTarget(t *testing.T) {
	for _, c := range [][2]string{
		{`C:\my files\报告,#%.txt`, "file:///C:/my%20files/报告%2C%23%25.txt"},
		{`\\server\share\a,b.txt`, "file://server/share/a%2Cb.txt"},
	} {
		r := newRecorder(nil)
		if err := RevealNativePath(bg, c[0], PathOpenerInternals{Platform: PlatformWin32, Run: r.run}); err != nil {
			t.Fatal(err)
		}
		expectCall(t, r.last(), "explorer.exe", []string{"/select,", c[1]}, WindowVisible)
	}
}

func TestUsesFileAssociationDespiteConfiguredBrowser(t *testing.T) {
	for _, extension := range []string{".html", ".svg"} {
		path := "/work/report" + extension
		for _, platform := range []string{PlatformDarwin, PlatformLinux} {
			r := newRecorder(stdout("browser bundle"))
			if err := OpenNativeAssociatedPath(bg, path, PathOpenerInternals{Platform: platform, OSRelease: "6.8.0-generic", Env: map[string]string{"BROWSER": "custom-browser"}, Run: r.run}); err != nil {
				t.Fatal(err)
			}
			command := "xdg-open"
			if platform == PlatformDarwin {
				command = "open"
			}
			eq(t, len(r.calls), 1)
			expectCall(t, r.calls[0], command, []string{path}, WindowHidden)
		}
	}
}

func TestNodePathHelpers(t *testing.T) {
	for in, want := range map[string]string{"a.html": ".html", "/w/.html": "", "..x": ".x", "a.": ".", "..": "", "...": ".", "/a/b.c/": ".c", "x.tar.gz": ".gz", "/tmp/a": ""} {
		eq(t, nodeExtname(in), want)
	}
	for in, want := range map[string]string{"/tmp/a $b; report.txt": "/tmp", "/a/b.c/": "/a", "/a": "/", "a": ".", "/": "/"} {
		eq(t, nodeDirname(in), want)
	}
}
