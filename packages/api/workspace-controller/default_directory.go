// Port of DSH packages/api/workspace-controller/src/default-directory.ts and
// src/default-workspace.ts.
//
// Resolve the Host account's Documents directory for first-use Workspace
// creation, and the fixed first-use Workspace naming.

package workspacecontroller

import (
	"context"
	"fmt"
	"os"
	"regexp"
	"runtime"
	"strings"

	nativecommand "github.com/zeokeel/zeokeel/packages/util/native-command"
	"github.com/zeokeel/zeokeel/packages/workspace/workspace"
)

// DefaultWorkspaceDirectory is the leaf directory name of the first-use
// Workspace under `<Documents>/deepseek-harness`.
const DefaultWorkspaceDirectory = "default-workspace"

// WorkspaceDisplayTitle labels a Workspace: the automatic first-use title
// reads as the caller's localized default name; every other title verbatim.
func WorkspaceDisplayTitle(title, localizedDefault string) string {
	if title == DefaultWorkspaceDirectory {
		return localizedDefault
	}
	return title
}

// DocumentsDirectoryInternals are platform observations replaceable in tests
// (zero values = the host).
type DocumentsDirectoryInternals struct {
	Platform string
	Home     string
	Run      nativecommand.NativeCommandRunner
}

func hostPlatform() string {
	if runtime.GOOS == "windows" {
		return "win32"
	}
	return runtime.GOOS
}

// ValidateDocumentsDirectory validates a configured or OS-returned Documents
// path without resolving it against cwd and returns the normalized directory.
func ValidateDocumentsDirectory(directory, platform string) (string, error) {
	if platform == "" {
		platform = hostPlatform()
	}
	if platform == "win32" {
		root := workspace.Win32Root(directory)
		absolute := directory != "" && (directory[0] == '/' || directory[0] == '\\' ||
			(len(directory) > 2 && directory[1] == ':' && (directory[2] == '/' || directory[2] == '\\')))
		if !absolute || root == `\` || root == "/" {
			return "", fmt.Errorf("Documents directory must be fully qualified: '%s'", directory)
		}
		return workspace.Win32Normalize(directory), nil
	}
	if !strings.HasPrefix(directory, "/") {
		return "", fmt.Errorf("Documents directory must be fully qualified: '%s'", directory)
	}
	return workspace.PosixNormalize(directory), nil
}

var trailingNewlines = regexp.MustCompile(`[\r\n]+$`)

// DefaultWorkspaceDirectoryPath resolves the first-use directory on the Host
// without creating files.
func DefaultWorkspaceDirectoryPath(signal context.Context, documentsDirectory string, internals DocumentsDirectoryInternals) (string, error) {
	platform := internals.Platform
	if platform == "" {
		platform = hostPlatform()
	}
	if err := context.Cause(signal); err != nil {
		return "", err
	}
	directory := documentsDirectory
	if directory == "" {
		run := internals.Run
		if run == nil {
			run = nativecommand.RunNativeCommand
		}
		var result nativecommand.NativeCommandResult
		var err error
		switch platform {
		case "darwin":
			result, err = run(signal, "osascript", []string{"-e", "POSIX path of (path to documents folder from user domain without folder creation)"}, nativecommand.WindowHidden)
		case "win32":
			result, err = run(signal, "powershell.exe", []string{"-NoLogo", "-NoProfile", "-NonInteractive", "-Command",
				"[Console]::OutputEncoding = [System.Text.UTF8Encoding]::new($false); " +
					"[Environment]::GetFolderPath([Environment+SpecialFolder]::MyDocuments, " +
					"[Environment+SpecialFolderOption]::DoNotVerify)"}, nativecommand.WindowHidden)
		case "linux":
			result, err = run(signal, "xdg-user-dir", []string{"DOCUMENTS"}, nativecommand.WindowHidden)
		default:
			return "", fmt.Errorf("system Documents directory is unavailable on %s", platform)
		}
		if err != nil {
			return "", err
		}
		directory = trailingNewlines.ReplaceAllString(result.Stdout, "")
		home := internals.Home
		if home == "" {
			home, _ = os.UserHomeDir()
		}
		// XDG reports the home directory when this user directory is disabled.
		if directory == "" || (platform == "linux" && workspace.PosixNormalize(directory) == home) {
			return "", fmt.Errorf("system Documents directory is unavailable")
		}
	}
	directory, err := ValidateDocumentsDirectory(directory, platform)
	if err != nil {
		return "", err
	}
	if err := context.Cause(signal); err != nil {
		return "", err
	}
	if platform == "win32" {
		return workspace.Win32Normalize(directory + `\deepseek-harness\` + DefaultWorkspaceDirectory), nil
	}
	return workspace.PosixNormalize(directory + "/deepseek-harness/" + DefaultWorkspaceDirectory), nil
}
