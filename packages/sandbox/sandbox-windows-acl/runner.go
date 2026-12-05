// Port of DSH packages/sandbox/sandbox-windows-acl/src/runner.ts: the
// windows-acl confinement runner, the argv-prefix wrapper the sandbox seam
// spawns in place of the caller's command. It creates the WRITE_RESTRICTED
// token with the workspace write-SID allowlist, spawns the wrapped argv under
// it with the CALLER'S stdio inherited (bytes flow straight through), mirrors
// the child's exit code, and revokes its temp grant on exit (workspace ACEs
// stay standing as the reuse cache).
//
// Stable argv contract (the seam builds it; DSH's prefix is
// `[node, runner.js]`, a native replacement keeps the same contract):
//
//	[<prefix>, '--workspace', <dir>, '--temp', <dir>,
//	 '--mode', <read-only|workspace-write>,
//	 ['--write-sid', <S-1-4-…>, '--temp-write-sid', <S-1-4-…>], '--', <argv...>]
//
// Modes:
//   - workspace-write: the workspace and temp directories carry distinct
//     capability-SID Write grants; other ACL-addressable writes are denied
//     except for the documented Everyone and hard-link boundaries.
//   - read-only: no capability-SID grants; the restricting list carries no
//     capability SID, so a standing grant ACE from an earlier workspace-write
//     period stays inert.
//
// `--write-sid` + `--temp-write-sid`: the seam's grant contract — the CALLER
// has already materialized distinct workspace and private-temp ACEs and owns
// their revocation, so the runner neither grants nor revokes (ManageDacls
// false). Both values are checked against their owning paths. Without the
// pair (standalone/agentless use), workspace-write treats `--temp` as a ROOT,
// creates a random private child directory, derives its own temp SID, and
// removes that directory after the child exits. In both flows the runner
// rewrites TMP/TEMP in its OWN environment to the private directory before
// spawning; the child inherits that block (lpEnvironment NULL). Read-only
// leaves the ambient temp entries untouched.
//
// Failure contract: every runner-side failure (bad args, missing
// directories, token/grant/spawn errors) prints `windows-acl-run: <detail>`
// to stderr and exits 127 — the seam's RUNNER_FAILURE_RULES matches that
// signature. The child is NEVER spawned unrestricted.

package sandboxwindowsacl

import (
	"errors"
	"fmt"
	"io"
	"os"
)

// RunnerSignature is the stderr prefix of every runner-side failure.
const RunnerSignature = "windows-acl-run"

// RunnerFailureExit is the exit code of every runner-side failure.
const RunnerFailureExit = 127

// runnerFailure is a failure whose signature line is already printed.
type runnerFailure struct{ detail string }

func (f *runnerFailure) Error() string { return f.detail }

// runnerIO carries the runner's stderr.
type runnerIO struct{ stderr io.Writer }

// fail prints the runner-failure signature line and unwinds.
func (r runnerIO) fail(detail string) error {
	fmt.Fprintf(r.stderr, "%s: %s\n", RunnerSignature, detail)
	return &runnerFailure{detail}
}

type parsedArgs struct {
	workspace    string
	temp         string
	mode         string
	writeSid     *string
	tempWriteSid *string
	command      string
	args         []string
}

func (r runnerIO) parseArgs(raw []string) (*parsedArgs, error) {
	var workspace, temp, mode, writeSid, tempWriteSid *string
	index := 0
	for ; index < len(raw); index++ {
		token := raw[index]
		if token == "--" {
			index++
			break
		}
		index++
		if index >= len(raw) {
			return nil, r.fail("missing value after " + token)
		}
		value := raw[index]
		switch token {
		case "--workspace":
			workspace = &value
		case "--temp":
			temp = &value
		case "--mode":
			mode = &value
		case "--write-sid":
			writeSid = &value
		case "--temp-write-sid":
			tempWriteSid = &value
		default:
			return nil, r.fail("unknown argument: " + token)
		}
	}
	if workspace == nil {
		return nil, r.fail("missing --workspace")
	}
	if temp == nil {
		return nil, r.fail("missing --temp")
	}
	if mode == nil || (*mode != ModeReadOnly && *mode != ModeWorkspaceWrite) {
		shown := "undefined"
		if mode != nil {
			shown = *mode
		}
		return nil, r.fail("unknown mode: " + shown)
	}
	var argv []string
	if index <= len(raw) {
		argv = raw[index:]
	}
	if len(argv) == 0 {
		return nil, r.fail("missing command after --")
	}
	return &parsedArgs{
		workspace: *workspace, temp: *temp, mode: *mode,
		writeSid: writeSid, tempWriteSid: tempWriteSid,
		command: argv[0], args: argv[1:],
	}, nil
}

func (r runnerIO) requireDirectory(label, path string) error {
	if !isDirectory(path) {
		return r.fail(fmt.Sprintf("%s is not an existing directory: %s", label, path))
	}
	return nil
}

// validate is main's platform-neutral prefix: both directories are validated
// in both modes (a provider bug that passes a bogus root must fail loudly at
// the runner boundary, never mid-child), then the SID-pair contract.
func (r runnerIO) validate(parsed *parsedArgs) (seamManaged bool, err error) {
	if err := r.requireDirectory("--workspace", parsed.workspace); err != nil {
		return false, err
	}
	if err := r.requireDirectory("--temp", parsed.temp); err != nil {
		return false, err
	}
	seamManaged = parsed.writeSid != nil || parsed.tempWriteSid != nil
	if parsed.mode == ModeReadOnly && seamManaged {
		return false, r.fail("read-only does not accept --write-sid or --temp-write-sid")
	}
	if parsed.mode == ModeWorkspaceWrite && (parsed.writeSid == nil) != (parsed.tempWriteSid == nil) {
		return false, r.fail("workspace-write requires --write-sid and --temp-write-sid together")
	}
	if parsed.mode == ModeWorkspaceWrite {
		if err := AssertTempRootOutsideWorkspace(parsed.workspace, parsed.temp); err != nil {
			return false, err
		}
	}
	return seamManaged, nil
}

// runnerPlan is the seam contract resolved before any Win32 call: the
// capability SIDs, whether this runner manages the DACLs itself, and where its
// private temp directory comes from. DSH resolves the same facts at the top of
// `main()` with the same failure text; keeping them platform-neutral means the
// contract (SID derivation, pair matching, standalone temp root) is verified on
// every host instead of only on Windows.
type runnerPlan struct {
	// SeamManaged reports the `--write-sid`/`--temp-write-sid` contract: the
	// CALLER materialized the ACEs and owns their revocation.
	SeamManaged bool
	// ManageDacls is DSH's `manageDacls: !seamManaged`.
	ManageDacls bool
	// WriteSid is the workspace capability SID (workspace-write only).
	WriteSid string
	// PrivateTempDir is the private temp directory; empty means none.
	PrivateTempDir string
	// TempWriteSid is the capability SID of PrivateTempDir.
	TempWriteSid string
	// OwnedTempRoot is the `--temp` ROOT the runner must create its own private
	// child directory under (standalone workspace-write only).
	OwnedTempRoot string
	// OwnedTempDir is the directory `ownPrivateTempDir` created and the runner
	// removes after the child exits.
	OwnedTempDir string
}

// mkdirTemp creates the runner-owned private temp directory (test seam for the
// standalone flow, which a Windows host would otherwise be the only witness of).
var mkdirTemp = os.MkdirTemp

// planned is DSH's `main()` from the mode switch up to the `AclSandbox`
// construction, minus the Win32 calls: it derives the capability SIDs and
// matches the seam's pair against their owning paths.
func (r runnerIO) planned(parsed *parsedArgs, seamManaged bool) (runnerPlan, error) {
	plan := runnerPlan{SeamManaged: seamManaged, ManageDacls: !seamManaged}
	if parsed.mode != ModeWorkspaceWrite {
		return plan, nil
	}
	plan.WriteSid = WorkspaceWriteSid(parsed.workspace)
	if !seamManaged {
		// Standalone/agentless use: `--temp` is a ROOT for a random private child.
		plan.OwnedTempRoot = parsed.temp
		return plan, nil
	}
	if *parsed.writeSid != plan.WriteSid {
		return runnerPlan{}, r.fail("--write-sid does not match --workspace")
	}
	plan.PrivateTempDir = parsed.temp
	plan.TempWriteSid = TempWriteSid(plan.PrivateTempDir)
	if *parsed.tempWriteSid != plan.TempWriteSid {
		return runnerPlan{}, r.fail("--temp-write-sid does not match --temp")
	}
	return plan, nil
}

// ownPrivateTempDir creates the runner-owned private temp directory under
// plan.OwnedTempRoot (`mkdtempSync(join(temp, 'dsh-'))`) and derives its
// capability SID, completing the plan with what to grant and what to remove.
func (r runnerIO) ownPrivateTempDir(plan *runnerPlan) error {
	created, err := mkdirTemp(plan.OwnedTempRoot, "dsh-")
	if err != nil {
		return err
	}
	plan.OwnedTempDir = created
	plan.PrivateTempDir = created
	plan.TempWriteSid = TempWriteSid(created)
	return nil
}

// RunnerMain runs the windows-acl runner over argv (the arguments after the
// runner prefix) and returns the process exit code: the confined child's
// exit code mirrored full-width (a child's NTSTATUS such as 0xC0000005 is
// returned as the uint32 value), or RunnerFailureExit after printing
// `windows-acl-run: <detail>` to stderr.
func RunnerMain(argv []string, stderr io.Writer) int {
	r := runnerIO{stderr: stderr}
	exitCode, err := r.main(argv)
	if err != nil {
		var printed *runnerFailure
		if !errors.As(err, &printed) {
			fmt.Fprintf(stderr, "%s: %s\n", RunnerSignature, errorText(err))
		}
		return RunnerFailureExit
	}
	return int(exitCode)
}

func (r runnerIO) main(argv []string) (uint32, error) {
	parsed, err := r.parseArgs(argv)
	if err != nil {
		return 0, err
	}
	seamManaged, err := r.validate(parsed)
	if err != nil {
		return 0, err
	}
	plan, err := r.planned(parsed, seamManaged)
	if err != nil {
		return 0, err
	}
	return r.run(parsed, plan)
}
