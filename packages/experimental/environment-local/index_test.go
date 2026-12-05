// Port of DSH packages/experimental/environment-local/tests/loader-composition.spec.ts.
//
// The local provider registers one environment whose connection serves the
// execution protocol, and its configuration keeps DSH's schema and defaults.

package environmentlocal

import (
	"context"
	"strings"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	environment "github.com/zeokeel/zeokeel/packages/experimental/environment"
)

// functionFunc adapts a closure to environment.Function.
type functionFunc struct {
	name string
	run  func(args environment.Value, env *environment.RunContext) (environment.Value, error)
}

// Source implements environment.Function.
func (f functionFunc) Source() string { return f.name }

// Run implements environment.Function.
func (f functionFunc) Run(args environment.Value, env *environment.RunContext) (environment.Value, error) {
	return f.run(args, env)
}

func TestConfigSchemaDefaults(t *testing.T) {
	resolved, err := ConfigSchema.Validate(map[string]any{"cwd": "/tmp"})
	if err != nil {
		t.Fatalf("validate: %v", err)
	}
	fields, ok := resolved.(map[string]any)
	if !ok {
		t.Fatalf("resolved %T", resolved)
	}
	if fields["handle"] != "local" || fields["displayName"] != "Local" {
		t.Fatalf("identity defaults %v", fields)
	}
	if fields["killGraceMs"] != float64(2000) || fields["maxStderrBytes"] != float64(65536) {
		t.Fatalf("process defaults %v", fields)
	}
	if node, _ := fields["node"].(string); node == "" {
		t.Fatalf("node default %v", fields["node"])
	}
}

func TestConfigSchemaRequiresCwd(t *testing.T) {
	// DSH's schema marks `cwd` required; absoluteness is the zod refinement
	// this port re-checks in resolveConfig.
	if _, err := ConfigSchema.Validate(map[string]any{}); err == nil {
		t.Fatal("expected a missing cwd to fail validation")
	}
}

func TestResolveConfigRejectsInvalidFields(t *testing.T) {
	base := Config{Handle: "local", DisplayName: "Local", Cwd: "/tmp", Node: "node", KillGraceMs: 1, MaxStderrBytes: 1}
	if _, err := resolveConfig(base); err != nil {
		t.Fatalf("valid config: %v", err)
	}
	cases := []struct {
		name   string
		mutate func(*Config)
		want   string
	}{
		{"handle", func(c *Config) { c.Handle = "" }, "handle: Too small"},
		{"displayName", func(c *Config) { c.DisplayName = "" }, "displayName: Too small"},
		{"cwd", func(c *Config) { c.Cwd = "relative" }, "cwd must be absolute"},
		{"node", func(c *Config) { c.Node = "" }, "node: Too small"},
		{"daemon", func(c *Config) { value := "relative"; c.Daemon = &value }, "daemon must be absolute"},
		{"killGraceMs", func(c *Config) { c.KillGraceMs = 0 }, "killGraceMs: Too small"},
		{"maxStderrBytes", func(c *Config) { c.MaxStderrBytes = 0 }, "maxStderrBytes: Too small"},
	}
	for _, test := range cases {
		config := base
		test.mutate(&config)
		_, err := resolveConfig(config)
		if err == nil || !strings.Contains(err.Error(), test.want) {
			t.Fatalf("%s: error %v", test.name, err)
		}
	}
}

func TestApplyRegistersLocalEnvironment(t *testing.T) {
	root := cordis.Root()
	registries, err := environment.NewRegistry(root, environment.Config{
		MaxFrameBytes: 64 * 1024, MaxMessageBytes: 1024 * 1024, MaxPending: 8,
		CancelGraceMs: 2000, KillGraceMs: 200, ConnectTimeoutMs: 5000,
	})
	if err != nil {
		t.Fatalf("registry: %v", err)
	}
	t.Cleanup(func() { _ = registries.Dispose() })
	if _, err := root.Provide(environment.Key, registries); err != nil {
		t.Fatalf("provide: %v", err)
	}
	if err := Apply(root, Config{Cwd: t.TempDir(), Handle: "local", DisplayName: "Local", Node: "node", KillGraceMs: 100, MaxStderrBytes: 1024}); err != nil {
		t.Fatalf("apply: %v", err)
	}
	list := registries.List()
	if len(list) != 1 || list[0].DisplayName != "Local" || list[0].Handle != "local" {
		t.Fatalf("list %#v", list)
	}
	// A second Apply with the same handle is refused by the registry.
	err = Apply(root, Config{Cwd: t.TempDir(), Handle: "local", DisplayName: "Local", Node: "node", KillGraceMs: 100, MaxStderrBytes: 1024})
	if err == nil || !strings.Contains(err.Error(), "is already registered") {
		t.Fatalf("second apply: %v", err)
	}
}

func TestLocalEnvironmentRunsDefinitions(t *testing.T) {
	root := cordis.Root()
	registries, err := environment.NewRegistry(root, environment.Config{
		MaxFrameBytes: 64 * 1024, MaxMessageBytes: 1024 * 1024, MaxPending: 8,
		CancelGraceMs: 2000, KillGraceMs: 200, ConnectTimeoutMs: 5000,
	})
	if err != nil {
		t.Fatalf("registry: %v", err)
	}
	t.Cleanup(func() { _ = registries.Dispose() })
	if _, err := root.Provide(environment.Key, registries); err != nil {
		t.Fatalf("provide: %v", err)
	}
	if err := Apply(root, Config{Cwd: t.TempDir(), Handle: "local", DisplayName: "Local", Node: "node", KillGraceMs: 100, MaxStderrBytes: 1024}); err != nil {
		t.Fatalf("apply: %v", err)
	}
	handle, err := registries.Handle("local")
	if err != nil {
		t.Fatalf("handle: %v", err)
	}
	source := "environment-local:add"
	fn := functionFunc{name: source, run: func(args environment.Value, env *environment.RunContext) (environment.Value, error) {
		numbers := args.([]environment.Value)
		return numbers[0].(float64) + numbers[1].(float64), nil
	}}
	runner := registries.Define(fn, environment.DefineOptions{})
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	value, err := runner.Call(ctx, handle, []environment.Value{float64(2), float64(3)}, environment.CallOptions{})
	if err != nil {
		t.Fatalf("call: %v", err)
	}
	if value != float64(5) {
		t.Fatalf("value %v", value)
	}
}

func TestLocalEnvironmentReportsProcessEnd(t *testing.T) {
	// The in-process daemon's end is reported with DSH's `ended` wording.
	if got := localEndError(nil).Error(); got != "Local environment exited with code 0: " {
		t.Fatalf("normal end %q", got)
	}
	if got := localEndError(context.DeadlineExceeded).Error(); !strings.HasPrefix(got, "Local environment failed: context deadline exceeded: ") {
		t.Fatalf("failed end %q", got)
	}
}
