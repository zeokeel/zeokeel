// Port of DSH packages/experimental/environment-ssh/src/openssh.ts.
//
// OpenSSH helpers for the SSH transport: `ssh -G` configuration, known-hosts
// lookup and scanning, fingerprints, and POSIX quoting of the remote command.

package environmentssh

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
	homepaths "github.com/zeokeel/zeokeel/packages/util/home-paths"
)

// SshDestination holds the effective OpenSSH settings of one destination, from
// `ssh -G` (DSH `SshDestination`).
type SshDestination struct {
	// Hostname is the real host name.
	Hostname string
	// Port is the TCP port, as text.
	Port string
	// KnownHostsName is the name under which known_hosts records the host key.
	KnownHostsName string
	// UserKnownHostsFiles are the user known-hosts files in OpenSSH order.
	UserKnownHostsFiles []string
	// GlobalKnownHostsFiles are the global known-hosts files.
	GlobalKnownHostsFiles []string
}

// SshCommandResult is the captured result of one helper command.
type SshCommandResult struct {
	// ExitCode is the exit code; nil after a signal.
	ExitCode *int
	// Stdout is the collected standard output.
	Stdout string
	// Stderr is the collected standard error, trimmed.
	Stderr string
}

// ToolArgv is the argv prefix of one OpenSSH tool, such as `["ssh"]`.
type ToolArgv []string

// CommandRunner runs one OpenSSH helper command with collected output.
type CommandRunner func(ctx context.Context, tool ToolArgv, args []string, input *string) (SshCommandResult, error)

// CommandRunnerFor builds a CommandRunner over the subprocess provider.
func CommandRunnerFor(runtime subprocess.Runtime, cwd string, graceMs float64, maxBytes int64) CommandRunner {
	return func(ctx context.Context, tool ToolArgv, args []string, input *string) (SshCommandResult, error) {
		if len(tool) == 0 {
			return SshCommandResult{}, errors.New("environment-ssh: empty tool argv")
		}
		executable, err := runtime.ResolveExecutable(ctx, tool[0], nil)
		if err != nil {
			if cause := context.Cause(ctx); cause != nil {
				return SshCommandResult{}, cause
			}
			return SshCommandResult{}, NewSshEnvironmentError(CodeDependencyMissing,
				fmt.Sprintf("Required local executable %s is unavailable. Install the OpenSSH client or configure its executable path.", tool[0]), err)
		}
		argv := append([]string{executable}, tool[1:]...)
		argv = append(argv, args...)
		stdin := subprocess.StdinMode{Kind: subprocess.StdinIgnore}
		if input != nil {
			stdin = subprocess.StdinMode{Kind: subprocess.StdinData, Data: *input}
		}
		handle, err := runtime.Spawn(subprocess.SpawnSpec{
			Argv: argv, Cwd: cwd, GraceMs: graceMs, Signal: ctx,
			Stdio: subprocess.Stdio{
				Stdin:  stdin,
				Stdout: subprocess.Collected(subprocess.Collect{MaxBytes: maxBytes}),
				Stderr: subprocess.Collected(subprocess.Collect{MaxBytes: maxBytes}),
			},
		})
		if err != nil {
			return SshCommandResult{}, err
		}
		outcome, err := handle.Done()
		if err != nil {
			return SshCommandResult{}, err
		}
		collected := handle.Collected()
		read := func(reader subprocess.OutputReader) (string, bool) {
			if reader == nil {
				return "", false
			}
			out := reader.ReadFromByte(0)
			return out.Text, out.Lossy
		}
		stdout, truncated := read(collected.Stdout)
		if truncated {
			return SshCommandResult{}, fmt.Errorf("%s printed more than %d bytes", tool[0], maxBytes)
		}
		stderr, _ := read(collected.Stderr)
		return SshCommandResult{ExitCode: outcome.ExitCode, Stdout: stdout, Stderr: strings.TrimSpace(stderr)}, nil
	}
}

// ResolveDestination reads a destination's effective settings through `ssh -G`.
func ResolveDestination(run CommandRunner, ssh ToolArgv, host string, signal context.Context) (SshDestination, error) {
	result, err := run(signal, ssh, []string{"-G", "--", host}, nil)
	if err != nil {
		return SshDestination{}, err
	}
	if result.ExitCode == nil || *result.ExitCode != 0 {
		return SshDestination{}, fmt.Errorf("ssh -G %s failed: %s", host, result.Stderr)
	}
	settings := map[string]string{}
	var order []string
	for _, line := range strings.Split(result.Stdout, "\n") {
		separator := strings.Index(line, " ")
		if separator <= 0 {
			continue
		}
		key := line[:separator]
		if _, seen := settings[key]; seen {
			continue
		}
		settings[key] = strings.TrimSpace(line[separator+1:])
		order = append(order, key)
	}
	hostname := host
	if value, ok := settings["hostname"]; ok {
		hostname = value
	}
	port := "22"
	if value, ok := settings["port"]; ok {
		port = value
	}
	knownHostsName := hostname
	if alias, ok := settings["hostkeyalias"]; ok && alias != "" {
		knownHostsName = alias
	} else if port != "22" {
		knownHostsName = "[" + hostname + "]:" + port
	}
	return SshDestination{
		Hostname: hostname, Port: port, KnownHostsName: knownHostsName,
		UserKnownHostsFiles:   splitFiles(settings["userknownhostsfile"]),
		GlobalKnownHostsFiles: splitFiles(settings["globalknownhostsfile"]),
	}, nil
}

// splitFiles splits an OpenSSH file list; older releases print `~/` paths
// unexpanded, which ssh-keygen -f needs expanded.
func splitFiles(value string) []string {
	if value == "" {
		return nil
	}
	out := []string{}
	for _, file := range strings.Fields(value) {
		if file == "" || file == "none" {
			continue
		}
		out = append(out, homepaths.ExpandHomePath(file))
	}
	return out
}

// ScannedKey is one fetched host key with its fingerprint.
type ScannedKey struct {
	// Line is the known_hosts line recorded under the destination's
	// known-hosts name.
	Line string
	// Fingerprint is the `SHA256:` fingerprint, as `ssh-keygen -l` prints it.
	Fingerprint string
	// Type is the key type, such as `ED25519`.
	Type string
}

// fingerprintPattern matches `ssh-keygen -lf -` output:
// `<bits> SHA256:<hash> <comment> (<TYPE>)`.
var fingerprintPattern = regexp.MustCompile(`^\d+ (SHA256:\S+) .* \((\S+)\)$`)

// FetchHostKeys fetches the host key the destination presents, through ssh
// itself so the user's proxy and jump-host settings apply, and fingerprints it.
// ssh records the key in a scratch known-hosts file under `accept-new` and
// stops before authenticating. Fetching is unauthenticated; a person or a
// pinned fingerprint must accept a key before it is trusted.
func FetchHostKeys(
	run CommandRunner,
	ssh, sshKeygen ToolArgv,
	host string,
	destination SshDestination,
	scratch string,
	signal context.Context,
) ([]ScannedKey, error) {
	probe, probeErr := run(signal, ssh, []string{
		"-T", "-o", "BatchMode=yes", "-o", "StrictHostKeyChecking=accept-new", "-o", "HashKnownHosts=no",
		"-o", "UserKnownHostsFile=" + mustOptionQuote(scratch), "-o", "GlobalKnownHostsFile=/dev/null",
		"-o", "PreferredAuthentications=none", "--", host, "true",
	}, nil)
	defer func() { _ = os.Remove(scratch) }()
	stderr := ""
	if probeErr != nil {
		var requirement *SshEnvironmentError
		if errors.As(probeErr, &requirement) {
			return nil, probeErr
		}
	} else {
		stderr = probe.Stderr
	}
	raw, readErr := os.ReadFile(scratch)
	if readErr != nil && !errors.Is(readErr, os.ErrNotExist) {
		return nil, readErr
	}
	var lines []string
	for _, line := range strings.Split(string(raw), "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		lines = append(lines, trimmed)
	}
	if len(lines) == 0 {
		return nil, fmt.Errorf("ssh could not fetch the host key of %s: %s", host, stderr)
	}
	keys := make([]ScannedKey, 0, len(lines))
	for _, fetched := range lines {
		fields := strings.Fields(fetched)
		line := destination.KnownHostsName
		if len(fields) > 1 {
			line += " " + strings.Join(fields[1:], " ")
		}
		input := line + "\n"
		printed, err := run(signal, sshKeygen, []string{"-l", "-f", "-"}, &input)
		if err != nil {
			return nil, err
		}
		match := fingerprintPattern.FindStringSubmatch(strings.TrimSpace(printed.Stdout))
		if printed.ExitCode == nil || *printed.ExitCode != 0 || match == nil {
			return nil, fmt.Errorf("ssh-keygen could not fingerprint a key of %s: %s", destination.Hostname, printed.Stderr)
		}
		keys = append(keys, ScannedKey{Line: line, Fingerprint: match[1], Type: match[2]})
	}
	return keys, nil
}

// IsKnownHost tests whether any known-hosts file records a key for the name.
func IsKnownHost(run CommandRunner, sshKeygen ToolArgv, name string, files []string, signal context.Context) (bool, error) {
	for _, file := range files {
		result, err := run(signal, sshKeygen, []string{"-F", name, "-f", file}, nil)
		if err != nil {
			return false, err
		}
		if result.ExitCode != nil && *result.ExitCode == 0 && strings.TrimSpace(result.Stdout) != "" {
			return true, nil
		}
	}
	return false, nil
}

// ShellQuote quotes one word for a POSIX shell.
func ShellQuote(word string) string {
	return "'" + strings.ReplaceAll(word, "'", `'\''`) + "'"
}

// SshOptionQuote quotes one path inside an OpenSSH option value.
func SshOptionQuote(path string) (string, error) {
	if strings.Contains(path, `"`) {
		return "", fmt.Errorf("OpenSSH option paths cannot contain double quotes: %s", path)
	}
	return `"` + path + `"`, nil
}

func mustOptionQuote(path string) string {
	quoted, err := SshOptionQuote(path)
	if err != nil {
		return path
	}
	return quoted
}

// DescribeEnd describes how an ssh process ended, for runs that fail with the
// connection. `done` reports the process outcome and `stderr` reads the
// retained standard error once the process has ended.
func DescribeEnd(host string, done func() (subprocess.Outcome, error), stderr func() string) error {
	detail := func() string {
		text := strings.TrimSpace(stderr())
		if text == "" {
			return ""
		}
		return ": " + text
	}
	outcome, err := done()
	if err != nil {
		return fmt.Errorf("ssh to %s failed: %s%s", host, err.Error(), detail())
	}
	if outcome.Signal != "" {
		return fmt.Errorf("ssh to %s exited with %s%s", host, outcome.Signal, detail())
	}
	code := "null"
	if outcome.ExitCode != nil {
		code = fmt.Sprintf("%d", *outcome.ExitCode)
	}
	return fmt.Errorf("ssh to %s exited with code %s%s", host, code, detail())
}

// RemoteDaemon is the daemon location and start-up options on the destination.
type RemoteDaemon struct {
	// DaemonPath is the absolute artifact path on the destination.
	DaemonPath string
	// Digest is the lowercase SHA-256 digest the artifact must still have.
	Digest string
}

// RemoteCommand builds the remote shell command that serves the execution
// protocol over SSH stdio.
//
// DSH runs `node --input-type=module -e <launch> <daemonPath> serve --stdio`
// where the launch snippet re-checks the artifact digest before importing it.
// The Go artifact is a POSIX shell launcher with the metadata banner as its
// first line and the daemon executable beside it (PARITY.md), so the same
// digest check runs with the destination's sha256 tool and the launcher is
// started with the destination's `/bin/sh` (a shell script cannot be relied on
// to have its shebang on line one while the banner is).
func RemoteCommand(remote RemoteDaemon) string {
	verify := "command -v sha256sum >/dev/null 2>&1 && actual=$(sha256sum " + ShellQuote(remote.DaemonPath) + " | cut -d' ' -f1) || actual=$(shasum -a 256 " + ShellQuote(remote.DaemonPath) + " | cut -d' ' -f1); " +
		"if [ \"$actual\" != " + ShellQuote(remote.Digest) + " ]; then echo 'Execution daemon changed after bootstrap; retry the connection.' >&2; exit 1; fi; "
	return verify + "exec /bin/sh " + ShellQuote(remote.DaemonPath) + " serve --stdio"
}

// expandHome expands a leading `~` through the shared home-paths rules.
func expandHome(path string) string { return homepaths.ExpandHomePath(path) }

// dirOf is filepath.Dir with the home expansion applied first.
func dirOf(path string) string { return filepath.Dir(expandHome(path)) }
