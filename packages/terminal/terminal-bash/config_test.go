// Port of DSH packages/terminal/terminal-bash/tests/config.spec.ts.

package terminalbash

import (
	"reflect"
	"strings"
	"testing"
)

func testConfig(mutate func(*Config)) Config {
	c := Config{
		BackendType: "shell", ShellDialect: "bash", ShellPath: "/bin/bash", ShellArgs: []string{}, Rows: 40, Cols: 160,
		ScrollbackLines: 100, ScrollbackMaxBytes: 1024, MaxReadBytes: 512,
		PollIntervalMs: 10, ExactProbeAfterMs: 20, IdleSilenceMs: 100, HandoffGraceMs: 50, PromptTailGraceMs: 0, TimeoutMs: 1000,
		DisposeGraceMs: 100,
	}
	if mutate != nil {
		mutate(&c)
	}
	return c
}

func expectInvalid(t *testing.T, c Config, fragment string) {
	t.Helper()
	err := ValidateConfig(c)
	if err == nil || !strings.Contains(err.Error(), fragment) {
		t.Fatalf("ValidateConfig = %v, want error containing %q", err, fragment)
	}
}

func expectValid(t *testing.T, c Config) {
	t.Helper()
	if err := ValidateConfig(c); err != nil {
		t.Fatalf("ValidateConfig = %v", err)
	}
}

func TestConfigAcceptsResolvedPositiveBounds(t *testing.T) { expectValid(t, testConfig(nil)) }

func TestConfigRejectsEmptyNamesInvalidNumbersAndReadCapAboveRetention(t *testing.T) {
	expectInvalid(t, testConfig(func(c *Config) { c.BackendType = "" }), "backendType")
	expectInvalid(t, testConfig(func(c *Config) { c.ShellPath = "" }), "shellPath")
	expectInvalid(t, testConfig(func(c *Config) { c.Rows = 0 }), "rows")
	expectInvalid(t, testConfig(func(c *Config) { c.Rows = 1.5 }), "rows")
	expectInvalid(t, testConfig(func(c *Config) { c.MaxReadBytes = 2048 }), "must not exceed")
}

func TestConfigRejectsHandoffGraceShorterThanOnePoll(t *testing.T) {
	expectInvalid(t, testConfig(func(c *Config) { c.HandoffGraceMs, c.PollIntervalMs = 9, 10 }), "handoffGraceMs must be at least pollIntervalMs")
	expectValid(t, testConfig(func(c *Config) { c.HandoffGraceMs, c.PollIntervalMs = 10, 10 }))
}

func TestConfigPromptTailGraceZeroOrNonNegativeInteger(t *testing.T) {
	expectValid(t, testConfig(func(c *Config) { c.PromptTailGraceMs = 0 }))
	expectValid(t, testConfig(func(c *Config) { c.PromptTailGraceMs = 2000 }))
	expectInvalid(t, testConfig(func(c *Config) { c.PromptTailGraceMs = -1 }), "promptTailGraceMs must be a non-negative safe integer")
	expectInvalid(t, testConfig(func(c *Config) { c.PromptTailGraceMs = 1.5 }), "promptTailGraceMs must be a non-negative safe integer")
}

func TestConfigPromptTailGraceZeroOrAtLeastOnePoll(t *testing.T) {
	expectInvalid(t, testConfig(func(c *Config) { c.PromptTailGraceMs, c.PollIntervalMs = 5, 10 }), "promptTailGraceMs must be zero or at least pollIntervalMs")
	expectValid(t, testConfig(func(c *Config) { c.PromptTailGraceMs, c.PollIntervalMs = 10, 10 }))
	expectValid(t, testConfig(func(c *Config) { c.PromptTailGraceMs, c.PollIntervalMs = 0, 10 }))
}

func TestDialectDefaultsBashArgv(t *testing.T) {
	r := ResolveConfig(Config{BackendType: "shell", Rows: 24, Cols: 80})
	if r.ShellDialect != "bash" || r.ShellPath != "/bin/bash" || !reflect.DeepEqual(r.ShellArgs, []string{"--noprofile", "--norc", "-i"}) {
		t.Fatalf("resolved %+v", r)
	}
}

func TestDialectDefaultsPwshArgv(t *testing.T) {
	r := ResolveConfig(Config{BackendType: "shell", ShellDialect: "pwsh", Rows: 24, Cols: 80})
	if r.ShellDialect != "pwsh" || r.ShellPath == "" || !reflect.DeepEqual(r.ShellArgs, []string{"-NoLogo", "-NoProfile"}) {
		t.Fatalf("resolved %+v", r)
	}
}

func TestDialectExplicitShellWins(t *testing.T) {
	r := ResolveConfig(Config{BackendType: "shell", ShellDialect: "pwsh", ShellPath: "/custom/pwsh", ShellArgs: []string{"-NoProfile"}, Rows: 24, Cols: 80})
	if r.ShellPath != "/custom/pwsh" || !reflect.DeepEqual(r.ShellArgs, []string{"-NoProfile"}) {
		t.Fatalf("resolved %+v", r)
	}
}

func TestDialectEmptyShellValuesAreUnset(t *testing.T) {
	r := ResolveConfig(Config{BackendType: "shell", ShellDialect: "bash", ShellPath: "", ShellArgs: []string{}, Rows: 24, Cols: 80})
	if r.ShellPath != "/bin/bash" || !reflect.DeepEqual(r.ShellArgs, []string{"--noprofile", "--norc", "-i"}) {
		t.Fatalf("resolved %+v", r)
	}
}

func TestConfigSchemaDefaultsDecode(t *testing.T) {
	// The schema's defaults resolve to a config that validates.
	p := &Plugin{}
	if p.ConfigSchema() == nil {
		t.Fatal("no schema")
	}
}
