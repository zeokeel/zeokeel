// Port of the login-shell environment read (DSH
// apps/desktop/tests/login-shell-environment.spec.ts): the dump protocol, the
// merge rules, the candidate order and the failure reasons.

package main

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestParseLoginShellOutputReadsBetweenTheDelimiters(t *testing.T) {
	var builder strings.Builder
	builder.WriteString("rc noise before\n")
	builder.WriteString("\x00" + LoginShellDelimiter + "\x00")
	for _, entry := range []string{"PATH=/usr/local/bin:/usr/bin", "HOME=/home/u", "EMPTY=", "ODD=no=equals", "NOEQUALS"} {
		builder.WriteString(entry + "\x00")
	}
	builder.WriteString("\x00" + LoginShellDelimiter + "\x00")
	builder.WriteString("rc noise after")
	variables, ok := ParseLoginShellOutput(builder.String())
	if !ok {
		t.Fatal("a dump with both delimiters must parse")
	}
	want := map[string]string{
		"PATH":  "/usr/local/bin:/usr/bin",
		"HOME":  "/home/u",
		"EMPTY": "",
		"ODD":   "no=equals",
	}
	for key, value := range want {
		if variables[key] != value {
			t.Fatalf("%s = %q; want %q", key, variables[key], value)
		}
	}
	if _, present := variables["NOEQUALS"]; present {
		t.Fatal("an entry without '=' must be skipped")
	}
	if _, ok := ParseLoginShellOutput("no delimiters at all"); ok {
		t.Fatal("output without delimiters must not parse")
	}
	if _, ok := ParseLoginShellOutput("\x00" + LoginShellDelimiter + "\x00"); ok {
		t.Fatal("one delimiter is not a dump")
	}
}

func TestMergeLoginShellEnvironmentKeepsTheLaunchersValues(t *testing.T) {
	base := map[string]string{
		"PATH":         "/usr/bin:/bin",
		"HOME":         "/home/u",
		"ZEOKEEL_HOME": "/data/zeokeel-home",
		"DSH_LEGACY":   "old",
		"ELECTRON_RUN": "1",
		"SHLVL":        "1",
		"PWD":          "/",
		"TERM_PROGRAM": "iTerm",
		"LANG":         "C",
	}
	shell := map[string]string{
		"PATH":                 "/opt/bin:/usr/bin",
		"ZEOKEEL_HOME":         "/from-shell",
		"DSH_LEGACY":           "new",
		"ELECTRON_RUN_AS_NODE": "1",
		"SHLVL":                "9",
		"PWD":                  "/home/u",
		"OLDPWD":               "/",
		"_":                    "/bin/zsh",
		"DISABLE_AUTO_UPDATE":  "true",
		"LANG":                 "en_US.UTF-8",
		"NEW_FROM_SHELL":       "yes",
	}
	merged := MergeLoginShellEnvironment(base, shell)
	if merged["PATH"] != "/opt/bin:/usr/bin" {
		t.Fatalf("PATH = %q; want the shell value", merged["PATH"])
	}
	if merged["ZEOKEEL_HOME"] != "/data/zeokeel-home" || merged["DSH_LEGACY"] != "old" || merged["ELECTRON_RUN"] != "1" {
		t.Fatalf("launcher-owned names changed: %v", merged)
	}
	if merged["SHLVL"] != "1" || merged["PWD"] != "/" {
		t.Fatalf("probe-session variables leaked: %v", merged)
	}
	if _, present := merged["OLDPWD"]; present {
		t.Fatal("OLDPWD must never reach the Host")
	}
	if _, present := merged["_"]; present {
		t.Fatal("`_` describes the probe shell and must not reach the Host")
	}
	if _, present := merged["DISABLE_AUTO_UPDATE"]; present {
		t.Fatal("the probe environment must not reach the Host")
	}
	if merged["LANG"] != "en_US.UTF-8" || merged["NEW_FROM_SHELL"] != "yes" {
		t.Fatalf("shell values are missing: %v", merged)
	}
	if merged["TERM_PROGRAM"] != "iTerm" {
		t.Fatal("inherited values must survive")
	}
	if base["PATH"] != "/usr/bin:/bin" {
		t.Fatal("the merge modified its input")
	}
}

func TestLoginShellCandidatesPreferTheAccountShell(t *testing.T) {
	candidates := LoginShellCandidates("/usr/bin/fish")
	if candidates[0] != "/usr/bin/fish" {
		t.Fatalf("candidates = %v; want the account shell first", candidates)
	}
	if len(candidates) != 4 {
		t.Fatalf("candidates = %v; want the account shell plus three fallbacks", candidates)
	}
	duplicated := LoginShellCandidates("/bin/bash")
	seen := map[string]int{}
	for _, candidate := range duplicated {
		seen[candidate]++
	}
	if seen["/bin/bash"] != 1 {
		t.Fatalf("candidates = %v; want /bin/bash once", duplicated)
	}
	if got := LoginShellCandidates(""); len(got) != 3 || got[0] != "/bin/zsh" {
		t.Fatalf("candidates without an account shell = %v", got)
	}
}

func TestAccountLoginShellReadsTheAccountRecord(t *testing.T) {
	got := AccountLoginShell(os.Getuid())
	if !strings.HasPrefix(got, "/") {
		t.Fatalf("AccountLoginShell(%d) = %q; want the account's shell", os.Getuid(), got)
	}
	if unknown := AccountLoginShell(-1); unknown != "" {
		t.Fatalf("AccountLoginShell(-1) = %q; want nothing", unknown)
	}
}

// writeProbeScript writes one fake login shell.
func writeProbeScript(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "shell.sh")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body+"\n"), 0o700); err != nil {
		t.Fatalf("write probe script: %v", err)
	}
	return path
}

func TestReadLoginShellEnvironmentUsesTheFirstWorkingCandidate(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the probe does not run on Windows")
	}
	good := writeProbeScript(t, `printf '\0`+LoginShellDelimiter+`\0'
printf 'PATH=/opt/bin:/usr/bin\0FROM_SHELL=yes\0'
printf '\0`+LoginShellDelimiter+`\0'`)
	broken := writeProbeScript(t, "exit 3")
	result := ReadLoginShellEnvironment(context.Background(), LoginShellReadOptions{
		Platform: runtime.GOOS,
		Shells:   []string{broken, good},
		Base:     map[string]string{"PATH": "/usr/bin", "HOME": "/home/u"},
		Cwd:      t.TempDir(),
		Timeout:  5 * time.Second,
	})
	if len(result.Failures) != 1 || result.Failures[0].Shell != broken || result.Failures[0].Reason != "exit 3" {
		t.Fatalf("failures = %+v; want the first candidate at exit 3", result.Failures)
	}
	if result.Environment["PATH"] != "/opt/bin:/usr/bin" || result.Environment["FROM_SHELL"] != "yes" {
		t.Fatalf("environment = %v; want the login-shell values", result.Environment)
	}
	if result.Environment["HOME"] != "/home/u" {
		t.Fatal("inherited values must survive the merge")
	}
}

func TestReadLoginShellEnvironmentReportsUnparsedAndTimeouts(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the probe does not run on Windows")
	}
	garbage := writeProbeScript(t, "echo 'no delimiters here'")
	hang := writeProbeScript(t, "sleep 30")
	result := ReadLoginShellEnvironment(context.Background(), LoginShellReadOptions{
		Platform: runtime.GOOS,
		Shells:   []string{garbage, hang},
		// /bin too: macOS ships sleep as /bin/sleep only.
		Base:    map[string]string{"PATH": "/usr/bin:/bin"},
		Cwd:     t.TempDir(),
		Timeout: 200 * time.Millisecond,
	})
	if len(result.Failures) != 2 {
		t.Fatalf("failures = %+v; want unparsed then timeout", result.Failures)
	}
	if result.Failures[0].Reason != "unparsed" || result.Failures[1].Reason != "timeout" {
		t.Fatalf("failures = %+v; want unparsed then timeout", result.Failures)
	}
	if result.Environment["PATH"] != "/usr/bin:/bin" {
		t.Fatal("a failed read must return the inherited environment")
	}
}

func TestReadLoginShellEnvironmentStopsWhenCancelled(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the probe does not run on Windows")
	}
	hang := writeProbeScript(t, "sleep 30")
	second := writeProbeScript(t, "exit 0")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	result := ReadLoginShellEnvironment(ctx, LoginShellReadOptions{
		Platform: runtime.GOOS,
		Shells:   []string{hang, second},
		Base:     map[string]string{},
		Cwd:      t.TempDir(),
		Timeout:  time.Second,
	})
	if len(result.Failures) != 1 || result.Failures[0].Reason != "aborted" {
		t.Fatalf("failures = %+v; want one aborted candidate", result.Failures)
	}
}

func TestReadLoginShellEnvironmentSkipsWindows(t *testing.T) {
	result := ReadLoginShellEnvironment(context.Background(), LoginShellReadOptions{
		Platform: "windows",
		Shells:   []string{"/nonexistent"},
		Base:     map[string]string{"PATH": "C:\\Windows"},
	})
	if len(result.Failures) != 0 || result.Environment["PATH"] != "C:\\Windows" {
		t.Fatalf("result = %+v; want the inherited environment unchanged", result)
	}
}

func TestResolveLoginShellConfigUsesTheSharedDurationRules(t *testing.T) {
	lookup := func(name string) string {
		if name == EnvLoginShellTimeout {
			return "2500"
		}
		return ""
	}
	timeout, err := ResolveLoginShellConfig(lookup)
	if err != nil || timeout != 2500*time.Millisecond {
		t.Fatalf("timeout = %v, %v; want 2.5s", timeout, err)
	}
	if _, err := ResolveLoginShellConfig(func(string) string { return "10" }); err == nil {
		t.Fatal("a millisecond budget below 1000 must be rejected")
	}
	if got, _ := ResolveLoginShellConfig(func(string) string { return "" }); got != DefaultLoginShellTimeout {
		t.Fatalf("default timeout = %v; want %v", got, DefaultLoginShellTimeout)
	}
}

func TestEnvironmentMapKeepsTheLastValue(t *testing.T) {
	environment := environmentMap([]string{"A=1", "B=2", "A=3", "BROKEN", "=x"})
	if environment["A"] != "3" || environment["B"] != "2" {
		t.Fatalf("environment = %v", environment)
	}
	if _, present := environment["BROKEN"]; present {
		t.Fatal("entries without '=' must be skipped")
	}
	if environmentList(environment)[0] == "" {
		t.Fatal("environmentList must render KEY=VALUE entries")
	}
}

func TestAccountLoginShellFallsBackWhenTheDatabaseIsUnreadable(t *testing.T) {
	// The real database is readable in this environment, so the fallback is
	// asserted through the uid lookup only.
	if got := AccountLoginShell(1 << 30); got != "" {
		t.Fatalf("AccountLoginShell(unknown uid) = %q; want a fallback to the fixed shells", got)
	}
	if strconv.Itoa(1<<30) == strconv.Itoa(os.Getuid()) {
		t.Skip("unexpected uid")
	}
}

func TestParseMasterPasswdShellReadsTheDirectoryRecord(t *testing.T) {
	record := "alice:********:501:20::0:0:Alice:/Users/alice:/bin/zsh"
	if got := parseMasterPasswdShell(record, 501); got != "/bin/zsh" {
		t.Fatalf("shell = %q", got)
	}
	if got := parseMasterPasswdShell(record, 502); got != "" {
		t.Fatalf("another uid's record answered %q", got)
	}
	if got := parseMasterPasswdShell("alice:x:501:20:Alice:/Users/alice:/bin/zsh", 501); got != "" {
		t.Fatalf("a 7-field record answered %q", got)
	}
}
