// Port of DSH packages/host/directory-picker-native/src/native-picker.ts.
//
// Cross-platform native single-directory chooser behind the native backend's
// capability.

package directorypickernative

import (
	"context"
	"errors"
	"runtime"
	"strings"

	nativecommand "github.com/zeokeel/zeokeel/packages/util/native-command"
)

// DirectoryPickerRunner is the testable command boundary; native
// implementations never invoke a shell.
type DirectoryPickerRunner = nativecommand.NativeCommandRunner

// DirectoryPickerInternals are injectable platform facts for deterministic
// adapter tests.
type DirectoryPickerInternals struct {
	// Platform is a Node `process.platform` name; empty means the host.
	Platform string
	Run      DirectoryPickerRunner
	// PickWin32Dialog replaces the in-process Win32 dialog.
	PickWin32Dialog func(ctx context.Context) (*string, error)
}

// DialogTitle is the prompt every native chooser shows.
const DialogTitle = "Select Workspace Directory"

// MacPanel is the macOS panel source, run by the system JXA host
// (`osascript -l JavaScript`). It installs the Edit menu so ⌘C/⌘V/⌘A/⌘X work
// in the panel's text fields; the prompt arrives as argv and a cancel prints
// an empty line.
const MacPanel = `
ObjC.import('AppKit');
function run(argv) {
  var app = $.NSApplication.sharedApplication;
  app.setActivationPolicy($.NSApplicationActivationPolicyAccessory);
  var mainMenu = $.NSMenu.alloc.init;
  mainMenu.addItem($.NSMenuItem.alloc.init);
  var editMenu = $.NSMenu.alloc.initWithTitle('Edit');
  var editItem = $.NSMenuItem.alloc.init;
  editItem.submenu = editMenu;
  mainMenu.addItem(editItem);
  editMenu.addItemWithTitleActionKeyEquivalent('Undo', 'undo:', 'z');
  editMenu.addItemWithTitleActionKeyEquivalent('Redo', 'redo:', 'Z');
  editMenu.addItemWithTitleActionKeyEquivalent('Cut', 'cut:', 'x');
  editMenu.addItemWithTitleActionKeyEquivalent('Copy', 'copy:', 'c');
  editMenu.addItemWithTitleActionKeyEquivalent('Paste', 'paste:', 'v');
  editMenu.addItemWithTitleActionKeyEquivalent('Select All', 'selectAll:', 'a');
  app.mainMenu = mainMenu;
  var panel = $.NSOpenPanel.openPanel;
  panel.canChooseFiles = false;
  panel.canChooseDirectories = true;
  panel.canCreateDirectories = true;
  panel.allowsMultipleSelection = false;
  panel.message = argv[0];
  $.NSOperationQueue.mainQueue.addOperationWithBlock(function() {
    app.activateIgnoringOtherApps(true);
  });
  if (panel.runModal !== $.NSModalResponseOK) return '';
  var urls = panel.URLs;
  if (urls.count < 1) return '';
  return ObjC.unwrap(urls.objectAtIndex(0).path);
}`

func outputPath(stdout string) *string {
	path := strings.TrimRight(stdout, "\r\n")
	if path == "" {
		return nil
	}
	return &path
}

func isExitCode(err error, code int) bool {
	value, ok := nativecommand.ErrorCode(err).(int)
	return ok && value == code
}

func isMissingCommand(err error) bool { return nativecommand.ErrorCode(err) == "ENOENT" }

func hostPlatform() string {
	if runtime.GOOS == "windows" {
		return "win32"
	}
	return runtime.GOOS
}

// PickNativeDirectory opens the platform directory picker. ctx is the
// caller/connection lifetime; cancellation terminates the native command.
// It returns the selected path, or nil when the user cancels.
func PickNativeDirectory(ctx context.Context, internals DirectoryPickerInternals) (*string, error) {
	platform := internals.Platform
	if platform == "" {
		platform = hostPlatform()
	}
	run := internals.Run
	if run == nil {
		run = nativecommand.RunNativeCommand
	}

	switch platform {
	case "darwin":
		result, err := run(ctx, "osascript", []string{"-l", "JavaScript", "-e", MacPanel, DialogTitle}, nativecommand.WindowHidden)
		if err != nil {
			return nil, err
		}
		return outputPath(result.Stdout), nil
	case "win32":
		// The IFileOpenDialog conversation; no fallback tier.
		pick := internals.PickWin32Dialog
		if pick == nil {
			pick = func(ctx context.Context) (*string, error) { return PickWin32Directory(ctx, Win32DialogInternals{}) }
		}
		return pick(ctx)
	case "linux":
		result, err := run(ctx, "zenity", []string{"--file-selection", "--directory", "--title=" + DialogTitle}, nativecommand.WindowHidden)
		if err == nil {
			return outputPath(result.Stdout), nil
		}
		if ctx.Err() != nil {
			return nil, err
		}
		if isExitCode(err, 1) {
			return nil, nil
		}
		if !isMissingCommand(err) {
			return nil, err
		}
		result, err = run(ctx, "kdialog", []string{"--getexistingdirectory", ".", "--title", DialogTitle}, nativecommand.WindowHidden)
		if err == nil {
			return outputPath(result.Stdout), nil
		}
		if ctx.Err() != nil {
			return nil, err
		}
		if isExitCode(err, 1) {
			return nil, nil
		}
		if isMissingCommand(err) {
			return nil, errors.New("no supported native directory picker found (install zenity or kdialog)")
		}
		return nil, err
	}
	return nil, errors.New("native directory picker is unsupported on " + platform)
}
