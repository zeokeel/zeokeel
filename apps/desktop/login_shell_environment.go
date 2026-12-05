// Port of DSH apps/desktop/src/login-shell-environment.ts.
//
// A Desktop launch inherits only the session manager's environment: on macOS a
// Dock/Finder launch sees launchd's PATH, and a Linux session started from a
// desktop entry sees the display manager's. Every shell tool the Host spawns
// (git, ripgrep, node, language toolchains) is therefore missing from PATH
// unless the shell reads the user's login-shell environment once and hands it
// to the Host.
//
// DSH runs `<login shell> -ilc` with stdin closed, dumps `env -0` between two
// delimiters, kills the process group on timeout, and merges the first
// successful candidate over the inherited environment. The Go port keeps that
// protocol, the candidate order, the excluded variables and the failure
// reasons, and applies the merged environment to the process environment before
// the in-process Host takes its launch snapshot (DSH passes it to the child
// process instead).

package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	// LoginShellDelimiter brackets the dumped environment.
	LoginShellDelimiter = "_ZEOKEEL_SHELL_ENV_DELIMITER_"
	// DefaultLoginShellTimeout bounds one candidate shell.
	DefaultLoginShellTimeout = 10 * time.Second
	// EnvLoginShellTimeout overrides the per-candidate deadline.
	EnvLoginShellTimeout = "ZEOKEEL_DESKTOP_LOGIN_SHELL_TIMEOUT_MS"
	// EnvLoginShellSkip disables the probe (a shell that hangs on startup would
	// otherwise delay every launch by the timeout).
	EnvLoginShellSkip = "ZEOKEEL_DESKTOP_LOGIN_SHELL"
)

// loginShellFallbacks are the fixed candidates after the account's login shell.
var loginShellFallbacks = []string{"/bin/zsh", "/bin/bash", "/bin/sh"}

// loginShellProbeEnvironment keeps oh-my-zsh update prompts and tmux autostart
// plugins from blocking a non-terminal read.
var loginShellProbeEnvironment = map[string]string{
	"DISABLE_AUTO_UPDATE":  "true",
	"ZSH_TMUX_AUTOSTARTED": "true",
	"ZSH_TMUX_AUTOSTART":   "false",
}

// loginShellSessionKeys describe the probe shell process rather than the user's
// configuration and never reach the Host.
var loginShellSessionKeys = map[string]bool{
	"PWD": true, "OLDPWD": true, "SHLVL": true, "_": true,
	"DISABLE_AUTO_UPDATE": true, "ZSH_TMUX_AUTOSTARTED": true, "ZSH_TMUX_AUTOSTART": true,
}

// loginShellOwnedPrefixes are the launcher's own names: the shell resolves
// paths such as ZEOKEEL_HOME before the read, so the Host keeps the inherited
// values (HANDOFF D15 renames DSH_*; DSH_ and ELECTRON_ stay excluded so a
// stale value never leaks in).
var loginShellOwnedPrefixes = []string{"ZEOKEEL_", "DSH_", "ELECTRON_"}

// LoginShellDumpCommand is the probe the login shell runs.
func LoginShellDumpCommand() string {
	return fmt.Sprintf("printf '\\0%s\\0' '%s'; command env -0 || exit; printf '\\0%s\\0' '%s'; exit",
		LoginShellDelimiter, LoginShellDelimiter, LoginShellDelimiter, LoginShellDelimiter)
}

// ParseLoginShellOutput extracts the variables printed between the two
// delimiters; ok is false when both delimiters are not present.
//
// Anything rc files print around the dump is ignored, and an entry without `=`
// or with an empty name is skipped.
func ParseLoginShellOutput(stdout string) (map[string]string, bool) {
	parts := strings.Split(stdout, "\x00")
	first, last := -1, -1
	for index, part := range parts {
		if part != LoginShellDelimiter {
			continue
		}
		if first == -1 {
			first = index
		}
		last = index
	}
	if first == -1 || first == last {
		return nil, false
	}
	variables := make(map[string]string, last-first-1)
	for _, entry := range parts[first+1 : last] {
		separator := strings.Index(entry, "=")
		if separator <= 0 {
			continue
		}
		variables[entry[:separator]] = entry[separator+1:]
	}
	return variables, true
}

// MergeLoginShellEnvironment overlays login-shell variables on the inherited
// environment; shell values win except for probe-session variables and
// launcher-owned names. Neither argument is modified.
func MergeLoginShellEnvironment(base, shell map[string]string) map[string]string {
	merged := make(map[string]string, len(base)+len(shell))
	for key, value := range base {
		merged[key] = value
	}
	for key, value := range shell {
		if loginShellSessionKeys[key] {
			continue
		}
		owned := false
		for _, prefix := range loginShellOwnedPrefixes {
			if strings.HasPrefix(key, prefix) {
				owned = true
				break
			}
		}
		if owned {
			continue
		}
		merged[key] = value
	}
	return merged
}

// LoginShellCandidates lists the candidates in trial order: the account
// record's login shell (not `$SHELL`), then the fixed system shells.
func LoginShellCandidates(accountShell string) []string {
	candidates := make([]string, 0, len(loginShellFallbacks)+1)
	seen := make(map[string]bool, len(loginShellFallbacks)+1)
	if accountShell != "" {
		candidates = append(candidates, accountShell)
		seen[accountShell] = true
	}
	for _, shell := range loginShellFallbacks {
		if seen[shell] {
			continue
		}
		candidates = append(candidates, shell)
	}
	return candidates
}

// AccountLoginShell reads the login shell recorded for this uid.
//
// DSH uses Node's `os.userInfo().shell` (getpwuid); Go's os/user does not
// expose the field, so /etc/passwd is read directly and, on macOS, the
// directory record via `id -P`. An unreadable or empty record leaves only the
// fixed candidates.
func AccountLoginShell(uid int) string {
	if shell := passwdFileShell(uid); shell != "" {
		return shell
	}
	// macOS keeps ordinary accounts in Open Directory, not /etc/passwd;
	// getpwuid (what os.userInfo() reads) sees them there.
	return directoryAccountShell(uid)
}

// passwdFileShell reads the shell field of uid's /etc/passwd record.
func passwdFileShell(uid int) string {
	if uid < 0 {
		return ""
	}
	data, err := os.ReadFile("/etc/passwd")
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Split(line, ":")
		if len(fields) < 7 {
			continue
		}
		if fields[2] != strconv.Itoa(uid) {
			continue
		}
		return fields[6]
	}
	return ""
}

// ResolveLoginShellConfig reads the per-candidate deadline.
func ResolveLoginShellConfig(getenv func(string) string) (time.Duration, error) {
	return ResolveDurationMs(getenv, EnvLoginShellTimeout, DefaultLoginShellTimeout)
}

// LoginShellFailure is one candidate shell that produced no environment.
type LoginShellFailure struct {
	// Shell is the candidate.
	Shell string
	// Reason is `exit <code>`, a signal name, a spawn error, `timeout`,
	// `aborted`, or `unparsed` for output without both delimiters.
	Reason string
}

// LoginShellResult is the Host environment and the failures that preceded it.
type LoginShellResult struct {
	// Environment is the inherited environment merged with the first
	// successful shell's variables, or the inherited one when none succeeded.
	Environment map[string]string
	// Failures are the candidates tried before the successful one.
	Failures []LoginShellFailure
}

// LoginShellReadOptions are the inputs of one read.
type LoginShellReadOptions struct {
	// Platform is the operating system; Windows launches already inherit the
	// registry environment and read nothing.
	Platform string
	// Shells are the candidates in trial order.
	Shells []string
	// Base is the inherited environment.
	Base map[string]string
	// Cwd is the probe's working directory.
	Cwd string
	// Timeout bounds each candidate.
	Timeout time.Duration
}

// ReadLoginShellEnvironment reads the user's login-shell environment once.
//
// It never fails: each failing candidate is recorded and the next one tried,
// and the inherited environment is returned when all fail or the read is
// cancelled.
func ReadLoginShellEnvironment(ctx context.Context, options LoginShellReadOptions) LoginShellResult {
	if options.Platform == "windows" {
		return LoginShellResult{Environment: options.Base}
	}
	timeout := options.Timeout
	if timeout <= 0 {
		timeout = DefaultLoginShellTimeout
	}
	cwd := options.Cwd
	if cwd == "" {
		if home, err := os.UserHomeDir(); err == nil {
			cwd = home
		}
	}
	failures := make([]LoginShellFailure, 0, len(options.Shells))
	for _, shell := range options.Shells {
		probed, reason := readLoginShellCandidate(ctx, shell, options.Base, cwd, timeout)
		if reason == "" {
			return LoginShellResult{Environment: MergeLoginShellEnvironment(options.Base, probed), Failures: failures}
		}
		failures = append(failures, LoginShellFailure{Shell: shell, Reason: reason})
		if reason == "aborted" {
			break
		}
	}
	return LoginShellResult{Environment: options.Base, Failures: failures}
}

// readLoginShellCandidate runs one candidate; a non-empty reason means the
// candidate produced no environment.
func readLoginShellCandidate(ctx context.Context, shell string, base map[string]string, cwd string, timeout time.Duration) (map[string]string, string) {
	if ctx.Err() != nil {
		return nil, "aborted"
	}
	command := exec.CommandContext(ctx, shell, "-ilc", LoginShellDumpCommand())
	command.Dir = cwd
	command.Env = environmentList(mergeProbeEnvironment(base))
	command.Stdin = nil
	output := &markerWatcher{}
	command.Stdout = output
	command.Stderr = nil
	setProcessGroup(command)
	if err := command.Start(); err != nil {
		return nil, err.Error()
	}
	// Members that left the process group can keep stdout open after a kill, so
	// the read finishes at the closing delimiter rather than at process exit.
	timer := time.AfterFunc(timeout, func() {
		output.finish("timeout")
		killProcessGroup(command)
	})
	stopped := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			output.finish("aborted")
			killProcessGroup(command)
		case <-stopped:
		}
	}()
	waitErr := command.Wait()
	timer.Stop()
	close(stopped)
	if _, complete := output.markers(); complete {
		if variables, ok := ParseLoginShellOutput(string(output.bytes())); ok {
			return variables, ""
		}
		return nil, "unparsed"
	}
	if reason := output.finishedReason(); reason != "" {
		return nil, reason
	}
	if waitErr != nil {
		return nil, describeShellExit(waitErr)
	}
	return nil, "unparsed"
}

// describeShellExit renders a failed probe exit the way DSH reports it.
func describeShellExit(err error) string {
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		if status, ok := exitErr.Sys().(interface{ Signal() os.Signal }); ok {
			if signal := status.Signal(); signal != nil {
				return signalName(signal)
			}
		}
		return fmt.Sprintf("exit %d", exitErr.ExitCode())
	}
	return err.Error()
}

// signalName renders one signal the way Node names close signals.
func signalName(signal os.Signal) string {
	switch signal.String() {
	case "killed":
		return "SIGKILL"
	case "terminated":
		return "SIGTERM"
	case "interrupt":
		return "SIGINT"
	case "hangup":
		return "SIGHUP"
	case "quit":
		return "SIGQUIT"
	case "aborted":
		return "SIGABRT"
	}
	return signal.String()
}

// mergeProbeEnvironment is the probe shell's environment: the inherited one
// plus the variables that keep rc files non-interactive.
func mergeProbeEnvironment(base map[string]string) map[string]string {
	merged := make(map[string]string, len(base)+len(loginShellProbeEnvironment))
	for key, value := range base {
		merged[key] = value
	}
	for key, value := range loginShellProbeEnvironment {
		merged[key] = value
	}
	return merged
}

// environmentList renders a map as an environment slice.
func environmentList(environment map[string]string) []string {
	list := make([]string, 0, len(environment))
	for key, value := range environment {
		list = append(list, key+"="+value)
	}
	return list
}

// environmentMap captures a process environment as a map.
func environmentMap(list []string) map[string]string {
	environment := make(map[string]string, len(list))
	for _, entry := range list {
		separator := strings.Index(entry, "=")
		if separator <= 0 {
			continue
		}
		environment[entry[:separator]] = entry[separator+1:]
	}
	return environment
}

// markerWatcher counts the probe delimiters in the shell's output and keeps
// the bytes for parsing.
//
// Delimiters can arrive split across reads, so the count is taken over the
// whole capture instead of per chunk.
type markerWatcher struct {
	mu       sync.Mutex
	buffer   bytes.Buffer
	reason   string
	finished bool
}

// marker is the byte sequence the probe prints around the dump.
var marker = []byte("\x00" + LoginShellDelimiter + "\x00")

// Write records one chunk.
func (w *markerWatcher) Write(chunk []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.buffer.Write(chunk)
	return len(chunk), nil
}

// markers reports the delimiter count so far.
func (w *markerWatcher) markers() (count int, complete bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	count = bytes.Count(w.buffer.Bytes(), marker)
	return count, count >= 2
}

// bytes returns the captured output.
func (w *markerWatcher) bytes() []byte {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]byte(nil), w.buffer.Bytes()...)
}

// finish records why the read stopped, once.
func (w *markerWatcher) finish(reason string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.finished {
		return
	}
	w.finished = true
	w.reason = reason
}

// finishedReason reports the recorded stop reason, if any.
func (w *markerWatcher) finishedReason() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.reason
}

// applyLoginShellEnvironment reads the login-shell environment once and applies
// it to the process environment before the in-process Host takes its launch
// snapshot.
//
// DSH hands the merged environment to the child Host process; the Go Host runs
// in this process, so the merged values are set here instead. Values the shell
// reports win over the inherited ones (except the excluded names), which is the
// same merge DSH performs.
func (s *shellState) applyLoginShellEnvironment(stderr *os.File) {
	if runtime.GOOS == "windows" {
		return
	}
	if value := os.Getenv(EnvLoginShellSkip); value == "off" || value == "0" || value == "false" {
		return
	}
	timeout, err := ResolveLoginShellConfig(os.Getenv)
	if err != nil {
		fmt.Fprintf(stderr, "%s: %v\n", ProductName, err)
		return
	}
	result := ReadLoginShellEnvironment(context.Background(), LoginShellReadOptions{
		Platform: runtime.GOOS,
		Shells:   LoginShellCandidates(AccountLoginShell(os.Getuid())),
		Base:     environmentMap(os.Environ()),
		Timeout:  timeout,
	})
	for _, failure := range result.Failures {
		fmt.Fprintf(stderr, "%s: login shell %s failed (%s)\n", ProductName, failure.Shell, failure.Reason)
	}
	for key, value := range result.Environment {
		if current, ok := os.LookupEnv(key); ok && current == value {
			continue
		}
		_ = os.Setenv(key, value)
	}
}

// parseMasterPasswdShell returns the shell of one master.passwd-format record
// (10 fields, shell last) when it belongs to uid.
func parseMasterPasswdShell(record string, uid int) string {
	fields := strings.Split(record, ":")
	if len(fields) != 10 || fields[2] != strconv.Itoa(uid) {
		return ""
	}
	return fields[9]
}
