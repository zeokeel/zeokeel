// Port of DSH packages/sandbox/sandbox-local/src/profiles.ts.
//
// Internal platform-profile builders for the local sandbox provider.

package sandboxlocal

import (
	"strings"

	"github.com/zeokeel/zeokeel/packages/sandbox/sandbox"
)

// BwrapProfileArgs builds the bwrap profile arguments for one file-effect
// policy (before the trailing separator and command argv).
func BwrapProfileArgs(policy sandbox.SandboxPolicy) ([]string, error) {
	args := []string{"--ro-bind", "/", "/", "--dev", "/dev", "--unshare-pid", "--proc", "/proc", "--die-with-parent"}
	if policy.Mode == sandbox.ModeWorkspaceWrite {
		args = append(args, "--tmpfs", "/tmp")
		roots, err := sandbox.WorkspaceWritableRoots(policy)
		if err != nil {
			return nil, err
		}
		for _, root := range roots {
			args = append(args, "--bind", root, root)
		}
	}
	return args, nil
}

// LandlockProfileArgs builds the Landlock launcher grants for one
// file-effect policy (before the trailing separator and command argv).
func LandlockProfileArgs(policy sandbox.SandboxPolicy) ([]string, error) {
	readWrite := []string{"/dev/null"}
	if policy.Mode == sandbox.ModeWorkspaceWrite {
		roots, err := sandbox.WorkspaceWritableRoots(policy)
		if err != nil {
			return nil, err
		}
		readWrite = append(append(readWrite, "/tmp"), roots...)
	}
	return GrantArgs(LauncherGrants{ReadOnly: []string{"/"}, ReadWrite: readWrite}), nil
}

// sbplString quotes one path as an SBPL string literal.
func sbplString(path string) string {
	return `"` + strings.ReplaceAll(strings.ReplaceAll(path, `\`, `\\`), `"`, `\"`) + `"`
}

// SeatbeltProfileArgs builds the sandbox-exec arguments and SBPL profile for
// one policy. The workspace-owned writable roots come from the shared
// sandbox.WritableRoots helper so the Seatbelt grant and the in-process fs
// fence can never drift apart.
func SeatbeltProfileArgs(policy sandbox.SandboxPolicy) ([]string, error) {
	forms := []string{"(version 1)", "(allow default)", "(deny file-write*)", "(allow file-write* (literal " + sbplString("/dev/null") + "))"}
	roots, err := sandbox.WritableRoots(policy)
	if err != nil {
		return nil, err
	}
	if len(roots) > 0 {
		subpaths := make([]string, len(roots))
		for i, root := range roots {
			subpaths[i] = "(subpath " + sbplString(root) + ")"
		}
		forms = append(forms, "(allow file-write* "+strings.Join(subpaths, " ")+")")
	}
	return []string{"-p", strings.Join(forms, " ")}, nil
}
