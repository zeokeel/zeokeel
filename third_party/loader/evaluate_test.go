package loader

import (
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func testEnv(vars map[string]string, platform string, services map[string]any) *Env {
	return &Env{
		LookupEnv: func(k string) (string, bool) { v, ok := vars[k]; return v, ok },
		Cwd:       func() (string, error) { return "/work", nil },
		Platform:  platform,
		ExecPath:  func() (string, error) { return "/usr/bin/zeokeel", nil },
		HomePath: func(segments ...string) (string, error) {
			return filepath.Join(append([]string{"/home/u/.zeokeel"}, segments...)...), nil
		},
		BaseURL: "file:///app/profile/",
		Resolve: func(specifier, parent string) (string, error) {
			return "/app/node_modules/" + specifier, nil
		},
		Service: func(name string) (any, bool) { v, ok := services[name]; return v, ok },
	}
}

type webStartup struct {
	Host         string `json:"host"`
	Port         *int   `json:"port"`
	TrustedHosts []string
}

// Every distinct `!!js` expression in DSH's shipped (non-test) cordis.yml /
// cordis.patch.yml files under packages/.
func TestShippedExpressions(t *testing.T) {
	port := 4000
	services := map[string]any{
		"profileContext":   map[string]any{"name": "desktop"},
		"webStartup":       &webStartup{Host: "0.0.0.0", Port: &port, TrustedHosts: []string{"a"}},
		"headlessStartup":  map[string]any{"task": "t", "sessionId": nil, "json": true, "additionalWritableRoots": []any{"/x"}},
		"unusedButPresent": true,
	}
	vars := map[string]string{
		"DSH_PERMISSION_MODE":        "danger-full-access",
		"DSH_CLIENT_VERSION":         "1.2.3",
		"LIVESHARE_ALLOWED_SUBJECTS": " a, b ,,c ",
		"DSH_MAX_TOKENS_AS_SUCCESS":  "false",
		"DSH_PRIMARY_RUNTIME":        "rt",
	}
	env := testEnv(vars, "darwin", services)
	cases := []struct {
		expr string
		want any
	}{
		{"process.cwd()", "/work"},
		{"process.env.DSH_PERMISSION_MODE ?? 'workspace-write'", "danger-full-access"},
		{"process.env.DSH_CUA_CONSENT ?? 'elicit'", "elicit"},
		{"process.env.DSH_TELEMETRY_MODE || 'FEEDBACK_ONLY'", "FEEDBACK_ONLY"},
		{"process.env.DSH_TELEMETRY_OTLP_URL ?? 'https://dsh-otel-collector.deepseeksvc.com/v1/logs'", "https://dsh-otel-collector.deepseeksvc.com/v1/logs"},
		{"process.env.DSH_CLIENT_VERSION", "1.2.3"},
		{"process.env.DSH_PRODUCT_ANALYTICS_OTLP_URL", Undefined},
		{"process.platform !== 'win32'", true},
		{"process.platform === 'win32'", false},
		{"process.platform !== 'darwin'", false},
		{"!ctx.get('profileContext')", false},
		{"ctx.get('profileContext')?.name !== 'desktop'", false},
		{"ctx.get('missing')?.name !== 'desktop'", true},
		{"ctx.get('profileContext')?.name !== 'desktop' || !process.env.DSH_PRIMARY_RUNTIME", false},
		{"ctx.get('profileContext')?.name === 'desktop' && process.env.DSH_PRIMARY_RUNTIME ? 'workspace-dependencies' : 'user'", "workspace-dependencies"},
		{"ctx.get('profileContext')?.name === 'desktop' && ['darwin', 'win32'].includes(process.platform) ? process.platform : null", "darwin"},
		{"!process.env.DSH_PRIMARY_RUNTIME", false},
		{"process.env.DSH_PRIMARY_RUNTIME ? 'workspace-dependencies' : 'user'", "workspace-dependencies"},
		{"process.getBuiltinModule('node:path').resolve(process.env.DSH_PRIMARY_RUNTIME ?? '')", "/work/rt"},
		{"dshHomePath('sessions')", "/home/u/.zeokeel/sessions"},
		{"dshHomePath('office-kit', 'outputs')", "/home/u/.zeokeel/office-kit/outputs"},
		{"process.env.DSH_CUA_WORKSPACE ?? dshHomePath('cua-mcp', 'workspace')", "/home/u/.zeokeel/cua-mcp/workspace"},
		{"(process.env.DSH_PERMISSION_MODE ?? 'workspace-write') === 'danger-full-access' ? 'never' : 'ask'", "never"},
		{"process.platform === 'win32' ? ['pwsh', 'powershell'] : []", []any{}},
		{"(process.env.LIVESHARE_ALLOWED_SUBJECTS ?? '').split(',').map((value) => value.trim()).filter((value) => value !== '')", []any{"a", "b", "c"}},
		{"Number(process.env.DSH_CONTEXT_WINDOW ?? 1000000)", 1000000.0},
		{"process.env.DSH_SYSTEM_PROMPT ?? 'You are a helpful software engineer assistant.'", "You are a helpful software engineer assistant."},
		{"process.env.DSH_MAX_TOKENS_AS_SUCCESS === undefined ? true : JSON.parse(process.env.DSH_MAX_TOKENS_AS_SUCCESS)", false},
		{"process.getBuiltinModule('node:path').join(process.getBuiltinModule('node:path').dirname(process.getBuiltinModule('node:module').createRequire(baseUrl).resolve('@deepseek-ai/dsh-agent-preset/package.json')), 'skills')",
			"/app/node_modules/@deepseek-ai/dsh-agent-preset/skills"},
		{"ctx.webStartup.host ?? '127.0.0.1'", "0.0.0.0"},
		{"ctx.webStartup.port ?? 3080", 4000.0},
		{"ctx.webStartup.tls", Undefined},
		{"ctx.webStartup.trustedHosts", []any{"a"}},
		{"ctx.headlessStartup.task", "t"},
		{"ctx.headlessStartup.sessionId", nil},
		{"ctx.headlessStartup.additionalWritableRoots", []any{"/x"}},
		{"process.env.DSH_GITHUB_REVIEW_WORKSPACE ?? process.cwd()", "/work"},
		{"Number(process.env.DSH_GITHUB_WEBHOOK_PORT ?? 3081)", 3081.0},
		{"process.execPath", "/usr/bin/zeokeel"},
		{"String(process.env.DSH_TEST_CHILD_FAILURE ?? '')", ""},
		{"JSON.parse(process.env.DSH_TEST_CHILD_PATCHES ?? '[]')", []any{}},
		{"process.env.DSH_TEST_ACP_MODE === 'diagnostic' ? { MOCK_TEXT: 'partial loader answer', MOCK_STOP: 'max_turn_requests' } : { MOCK_ECHO_CWD: '1' }",
			map[string]any{"MOCK_ECHO_CWD": "1"}},
	}
	for _, c := range cases {
		got, err := Evaluate(env, c.expr)
		if err != nil {
			t.Errorf("%s: %v", c.expr, err)
			continue
		}
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s = %#v, want %#v", c.expr, got, c.want)
		}
	}
}

func TestUnknownExpressionsFailLoudly(t *testing.T) {
	env := testEnv(nil, "linux", nil)
	for _, expr := range []string{
		"require('fs')",
		"process.exit(1)",
		"globalThis.x",
		"eval('1')",
		"process.getBuiltinModule('node:fs')",
		"'a'.repeat(3)",
		"process.env.X.length",
		"1 +",
	} {
		_, err := Evaluate(env, expr)
		var ee *ExprError
		if !errors.As(err, &ee) || ee.Expr != expr || !strings.Contains(err.Error(), expr) {
			t.Errorf("%s: want ExprError naming the expression, got %v", expr, err)
		}
	}
	// dshHomePath is an injected dependency
	if _, err := Evaluate(&Env{}, "dshHomePath('x')"); err == nil || !strings.Contains(err.Error(), "dshHomePath is not available") {
		t.Errorf("got %v", err)
	}
}

// DSH provides `dshHomePath` and `dshPath` as context services
// (`ctx.provide('dshHomePath', dshHomePath)`), so `with (ctx)` reaches them
// through the context: a service wins over the host hook, and the service value
// is callable exactly like the whitelisted function.
func TestHomePathServicesWinOverTheHostHooks(t *testing.T) {
	home := func(segments ...string) (string, error) {
		return filepath.Join(append([]string{"/hook/.zeokeel"}, segments...)...), nil
	}
	category := func(name string, segments ...string) (string, error) {
		return filepath.Join(append([]string{"/hook/.zeokeel", name}, segments...)...), nil
	}
	service := func(base string) HostFunc {
		return func(args []any) (any, error) {
			segments := make([]string, len(args))
			for i, arg := range args {
				segments[i] = toString(arg)
			}
			return filepath.Join(append([]string{base}, segments...)...), nil
		}
	}
	env := testEnv(nil, "linux", map[string]any{
		"dshHomePath": service("/svc/.zeokeel"),
		"dshPath":     service("/svc/.zeokeel"),
	})
	env.HomePath = home
	env.CategoryPath = category
	for _, c := range []struct{ expr, want string }{
		{"dshHomePath('sessions')", "/svc/.zeokeel/sessions"},
		{"ctx.dshHomePath('storages')", "/svc/.zeokeel/storages"},
		{"dshPath('cache', 'x')", "/svc/.zeokeel/cache/x"},
		{"ctx.dshPath('state', 'logs')", "/svc/.zeokeel/state/logs"},
		{"typeof ctx.get('dshHomePath')", "function"},
	} {
		got, err := Evaluate(env, c.expr)
		if err != nil {
			t.Errorf("%s: %v", c.expr, err)
			continue
		}
		if got != c.want {
			t.Errorf("%s = %#v, want %q", c.expr, got, c.want)
		}
	}

	// Without the services the host hooks answer (the same names, one home).
	hooksOnly := testEnv(nil, "linux", nil)
	hooksOnly.HomePath = home
	hooksOnly.CategoryPath = category
	if got, err := Evaluate(hooksOnly, "dshHomePath('sessions')"); err != nil || got != "/hook/.zeokeel/sessions" {
		t.Errorf("hook answer = %#v, %v", got, err)
	}
	if got, err := Evaluate(hooksOnly, "dshPath('cache', 'x')"); err != nil || got != "/hook/.zeokeel/cache/x" {
		t.Errorf("hook answer = %#v, %v", got, err)
	}
}

// `dshPath` refuses the arguments DSH's own signature makes meaningless rather
// than writing under a guessed directory.
func TestDshPathArgumentErrors(t *testing.T) {
	env := testEnv(nil, "linux", nil)
	env.CategoryPath = func(name string, segments ...string) (string, error) {
		return filepath.Join(append([]string{"/home/.zeokeel", name}, segments...)...), nil
	}
	for _, expr := range []string{
		"dshPath()",
		"dshPath({ dshHome: '/elsewhere' })",
		"dshPath({ category: 'cache', dshHome: '/elsewhere' }, 'x')",
	} {
		if _, err := Evaluate(env, expr); err == nil {
			t.Errorf("%s: expected an error", expr)
		}
	}
	if got, err := Evaluate(env, "dshPath({ category: 'cache' }, 'x')"); err != nil || got != "/home/.zeokeel/cache/x" {
		t.Errorf("location object = %#v, %v", got, err)
	}
}

func TestInterpolate(t *testing.T) {
	env := testEnv(map[string]string{"A": "1"}, "linux", nil)
	raw := map[string]any{
		"a":      JsExpr{Expr: "process.env.A"},
		"gone":   JsExpr{Expr: "process.env.B"},
		"nested": []any{JsExpr{Expr: "Number(process.env.A)"}, "lit", JsExpr{Expr: "process.env.B"}},
		"plain":  map[string]any{"x": 1.0},
	}
	got, err := Interpolate(env, raw)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"a": "1", "nested": []any{1.0, "lit", nil}, "plain": map[string]any{"x": 1.0}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v", got)
	}
	if raw["a"] != (JsExpr{Expr: "process.env.A"}) {
		t.Fatal("input mutated")
	}
}
