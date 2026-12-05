// Port of DSH packages/subprocess/subprocess-local/src/shell-activity.ts.
//
// Private shell lifecycle files; ordinary output never authorizes terminal
// reclamation.

package subprocesslocal

import (
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"

	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
)

func shellQuote(value string) string { return "'" + strings.ReplaceAll(value, "'", `'\''`) + "'" }

// ShellActivity is the opt-in startup integration and revision tracking for
// one ordinary interactive shell.
type ShellActivity struct {
	mu          sync.Mutex
	directory   string
	argv        []string
	env         map[string]string
	revision    int
	observed    string
	invalidated *string
	state       string
}

// Argv is the shell launch preserving supported user startup files.
func (s *ShellActivity) Argv() []string { return s.argv }

// Env is the environment with any temporary startup redirect.
func (s *ShellActivity) Env() map[string]string { return s.env }

// Invalidate invalidates prompt evidence before delivering input or a signal.
func (s *ShellActivity) Invalidate() {
	s.mu.Lock()
	defer s.mu.Unlock()
	record := s.read()
	s.invalidated = &record
	s.revision++
	s.state = "unknown"
}

var shellRecord = regexp.MustCompile(`^(\d+):(\d+):(idle|busy)\n?$`)

// Inspect reads the latest top-level shell transition, fenced against input
// since that transition.
func (s *ShellActivity) Inspect(pid int) subprocess.TerminalActivity {
	s.mu.Lock()
	defer s.mu.Unlock()
	record := s.read()
	if record != s.observed {
		s.observed = record
		s.revision++
	}
	match := shellRecord.FindStringSubmatch(record)
	switch {
	case s.invalidated != nil && record == *s.invalidated, match == nil, match[1] != strconv.Itoa(pid):
		s.state = "unknown"
	default:
		s.state = match[3]
	}
	return subprocess.TerminalActivity{State: s.state, Revision: s.revision}
}

// Dispose removes private startup and status files after process quiescence.
func (s *ShellActivity) Dispose() { _ = os.RemoveAll(s.directory) }

func (s *ShellActivity) read() string {
	data, err := os.ReadFile(filepath.Join(s.directory, "state"))
	if err != nil {
		return ""
	}
	return string(data)
}

// writeStartupFile writes one startup file (test seam: DSH's
// `shell-activity-files.spec.ts` injects a `writeFileSync` failure to pin the
// cleanup of the private directory).
var writeStartupFile = writeExclusive

func writeExclusive(path, content string) error {
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if _, err := file.WriteString(content); err != nil {
		_ = file.Close()
		return err
	}
	return file.Close()
}

// PrepareShellActivity prepares optional Bash or Zsh integration for a
// plain, non-login interactive launch; nil for unsupported launches.
func PrepareShellActivity(spec subprocess.TerminalSpawnSpec, env map[string]string, platform string) (*ShellActivity, error) {
	if !spec.ShellActivity || platform == "win32" || len(spec.Argv) != 2 || spec.Argv[1] != "-i" {
		return nil, nil
	}
	shell := filepath.Base(spec.Argv[0])
	if shell != "bash" && shell != "zsh" {
		return nil, nil
	}
	directory, err := os.MkdirTemp("", "dsh-shell-")
	if err != nil {
		return nil, err
	}
	state := shellQuote(filepath.Join(directory, "state"))
	guards := shellQuote(filepath.Join(directory, "guards"))
	if shell == "bash" {
		rc := filepath.Join(directory, "bashrc")
		err := writeStartupFile(rc, strings.Join([]string{
			`[[ ! -r ~/.bashrc ]] || builtin source ~/.bashrc`,
			`if (( BASH_VERSINFO[0] > 4 || (BASH_VERSINFO[0] == 4 && BASH_VERSINFO[1] >= 4) )) && [[ ! $(declare -p PROMPT_COMMAND PS0 2>/dev/null) =~ declare\ -[^[:space:]]*r ]]; then`,
			`  __dsh_shell_pid=$BASHPID; __dsh_shell_sequence=0`,
			`  __dsh_shell_idle() {`,
			`    local result=$?`,
			`    if [[ $BASHPID == "$__dsh_shell_pid" ]]; then`,
			`      (( ++__dsh_shell_sequence ))`,
			`      local activity=idle`,
			`      builtin trap -p >| ` + guards,
			`      [[ ! -s ` + guards + ` ]] || activity=unknown`,
			`      builtin printf '%s:%s:%s\n' "$BASHPID" "$__dsh_shell_sequence" "$activity" >| ` + state,
			`    fi`,
			`    return "$result"`,
			`  }`,
			`  if [[ $(declare -p PROMPT_COMMAND 2>/dev/null) == "declare -a "* ]]; then`,
			`    PROMPT_COMMAND+=(__dsh_shell_idle)`,
			`  else`,
			`    PROMPT_COMMAND="${PROMPT_COMMAND}"$'\n'"__dsh_shell_idle"`,
			`  fi`,
			`  PS0+=` + shellQuote(`$(builtin printf '%s:%s:busy' "$__dsh_shell_pid" "$__dsh_shell_sequence" >| `+state+`)`),
			`fi`,
			``,
		}, "\n"))
		if err != nil {
			_ = os.RemoveAll(directory)
			return nil, err
		}
		return &ShellActivity{directory: directory, argv: []string{spec.Argv[0], "--rcfile", rc, "-i"}, env: env, state: "unknown"}, nil
	}
	zdotdir := "unset ZDOTDIR"
	if value, ok := env["ZDOTDIR"]; ok {
		zdotdir = "ZDOTDIR=" + shellQuote(value)
	}
	err = writeStartupFile(filepath.Join(directory, ".zshenv"), strings.Join([]string{
		zdotdir,
		`[[ ! -r ${ZDOTDIR:-$HOME}/.zshenv ]] || builtin source "${ZDOTDIR:-$HOME}/.zshenv"`,
		`typeset -g __dsh_shell_pid=$$ __dsh_shell_sequence=0`,
		`__dsh_shell_activity() {`,
		`  (( ZSH_SUBSHELL == 0 && $$ == __dsh_shell_pid )) || return`,
		`  (( ++__dsh_shell_sequence ))`,
		`  builtin printf '%s:%s:%s\n' "$$" "$__dsh_shell_sequence" "$1" >| ` + state,
		`  return 0`,
		`}`,
		`__dsh_shell_idle() {`,
		`  { builtin trap; zle -F; } >| ` + guards,
		`  if [[ $CONTEXT != start || -n $BUFFER ]]; then __dsh_shell_activity busy`,
		`  elif [[ -s ` + guards + ` || -n ${(k)functions[(I)TRAP*]} ]]; then __dsh_shell_activity unknown`,
		`  else __dsh_shell_activity idle; fi`,
		`}`,
		`__dsh_shell_busy() { __dsh_shell_activity busy }`,
		`__dsh_shell_init() {`,
		`  autoload -Uz add-zle-hook-widget add-zsh-hook`,
		`  add-zle-hook-widget line-init __dsh_shell_idle`,
		`  add-zle-hook-widget line-finish __dsh_shell_busy`,
		`  add-zsh-hook preexec __dsh_shell_busy`,
		`  precmd_functions=(${precmd_functions:#__dsh_shell_init})`,
		`}`,
		`typeset -ga precmd_functions`,
		`precmd_functions+=(__dsh_shell_init)`,
		``,
	}, "\n"))
	if err != nil {
		_ = os.RemoveAll(directory)
		return nil, err
	}
	next := make(map[string]string, len(env)+1)
	for key, value := range env {
		next[key] = value
	}
	next["ZDOTDIR"] = directory
	return &ShellActivity{directory: directory, argv: spec.Argv, env: next, state: "unknown"}, nil
}
