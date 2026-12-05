// Port of DSH packages/client/ui-theme/tests/config.host.spec.ts and the
// string-level cases of tests/boot-theme.client.spec.ts.

package uitheme

import (
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/host/webserver"
	"github.com/zeokeel/zeokeel/third_party/cosmokit"

	dshsettings "github.com/zeokeel/zeokeel/packages/settings/settings"
)

func collect(ctx cordis.Context) []webserver.IndexInjection {
	table := &webserver.IndexInjectionTable{}
	ctx.Emit(webserver.EventIndexInject, table, nil)
	return table.Rows
}

func plain(t *testing.T, v cordis.Value) map[string]any {
	t.Helper()
	m, ok := v.(map[string]any)
	if !ok {
		t.Fatalf("config %T", v)
	}
	out := map[string]any{}
	for k, item := range m {
		if vol, ok := item.(*cosmokit.Volatile); ok {
			item = vol.Get()
		}
		out[k] = item
	}
	return out
}

func TestConfigValidation(t *testing.T) {
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	fiber, err := root.Plugin(&Plugin{}, map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	got := plain(t, fiber.Config())
	want := map[string]any{"preference": "system", "fontSize": 14.0, "codeFontSize": 11.0, "terminalFontSize": 13.0,
		"textFontFamily": "", "codeFontFamily": "", "terminalFontFamily": ""}
	for k, v := range want {
		if got[k] != v {
			t.Fatalf("%s = %v, want %v", k, got[k], v)
		}
	}
	for _, bad := range []map[string]any{
		{"preference": "sepia"}, {"fontSize": 9.0}, {"fontSize": 23.0}, {"codeFontSize": 17.0}, {"terminalFontSize": 9.0}, {"fontSize": 14.5},
	} {
		if _, err := Config.Validate(bad); err == nil {
			t.Fatalf("%v accepted", bad)
		}
	}
	if _, err := Config.Validate(map[string]any{"fontSize": 22.0, "preference": "dark", "codeFontSize": 16.0}); err != nil {
		t.Fatal(err)
	}
}

func TestIndexInjectRows(t *testing.T) {
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	if _, err := root.On(webserver.EventIndexInject, func(args []cordis.Value) cordis.EventResult {
		args[0].(*webserver.IndexInjectionTable).Push(webserver.IndexInjection{Kind: webserver.KindScript, Placement: webserver.PlacementHead, Text: "window.afterTheme=true"})
		return cordis.Continue()
	}); err != nil {
		t.Fatal(err)
	}
	fiber, err := root.Plugin(&Plugin{}, map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	rows := collect(root)
	if len(rows) != 3 || rows[0].Kind != "style" || rows[1].Kind != "script" || rows[1].Placement != "body" || rows[2].Text != "window.afterTheme=true" {
		t.Fatalf("rows %+v", rows)
	}
	if !strings.Contains(rows[0].Text, "@media(prefers-color-scheme:dark)") || !strings.Contains(rows[1].Text, `const preference = "system"`) ||
		!strings.Contains(rows[1].Text, `"14px"`) || strings.Contains(rows[1].Text, "--dsh-font-family") {
		t.Fatalf("rows %+v", rows)
	}
	if err := fiber.Update(map[string]any{"preference": "dark", "fontSize": 22.0, "terminalFontSize": 18.0, "terminalFontFamily": "MesloLGS NF"}); err != nil {
		t.Fatal(err)
	}
	rows = collect(root)
	for _, want := range []string{`"--dsh-terminal-font-size", "18px"`, `"--dsh-font-family-terminal", "\"MesloLGS NF\""`, `const preference = "dark"`, `"22px"`} {
		if !strings.Contains(rows[1].Text, want) {
			t.Fatalf("missing %s in %s", want, rows[1].Text)
		}
	}
	if !strings.Contains(rows[0].Text, "color-scheme:dark") {
		t.Fatal(rows[0].Text)
	}
	if err := fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	rows = collect(root)
	if len(rows) != 1 || rows[0].Text != "window.afterTheme=true" {
		t.Fatalf("after dispose %+v", rows)
	}
}

// Port of `keeps its own instance off the generated Settings pages`
// (DSH omitsGeneratedPage) against the real `settings` service.
func TestSettingsPresentation(t *testing.T) {
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	forms := dshsettings.New(root)
	if _, err := root.Provide(dshsettings.Key, forms); err != nil {
		t.Fatal(err)
	}
	fiber, err := root.Plugin(&Plugin{}, map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	root.WhenIdle()
	presentation, ok := forms.PresentationOf(fiber)
	if !ok || presentation.Auto == nil || *presentation.Auto {
		t.Fatalf("presentation %+v %v", presentation, ok)
	}
	_ = fiber.Dispose()
	root.WhenIdle()
	if _, ok := forms.PresentationOf(fiber); ok {
		t.Fatal("presentation not withdrawn")
	}
}

func TestBootThemeRows(t *testing.T) {
	rows := BootThemeInjections("dark", nil, nil)
	if rows[0].Text != ":root{color-scheme:dark}body{background-color:#151517;--dsh-boot-bg:#151517}" {
		t.Fatal(rows[0].Text)
	}
	if BootThemeInjections("light", nil, nil)[0].Text != ":root{color-scheme:light}body{background-color:#fff;--dsh-boot-bg:#fff}" {
		t.Fatal("light")
	}
	if BootThemeInjections("system", nil, nil)[0].Text != ":root{color-scheme:light}body{background-color:#fff;--dsh-boot-bg:#fff}"+
		"@media(prefers-color-scheme:dark){:root{color-scheme:dark}body{background-color:#151517;--dsh-boot-bg:#151517}}" {
		t.Fatal("system")
	}
	body := BootThemeInjections("", nil, nil)[1].Text
	want := `(() => {
  const preference = "system"
  const systemDark = preference === 'system'
    && typeof matchMedia !== 'undefined'
    && matchMedia('(prefers-color-scheme: dark)').matches
  const dark = preference === 'dark' || systemDark
  document.documentElement.dataset.dsThemeSource = preference
  document.body.toggleAttribute('data-ds-dark-theme', dark)
  document.body.style.setProperty("--dsh-content-font-size", "14px")
  document.body.style.setProperty("--dsh-code-font-size", "11px")
  document.body.style.setProperty("--dsh-terminal-font-size", "13px")
})()`
	if body != want {
		t.Fatalf("body script\n%s", body)
	}
}

func TestNormalizeFontFamily(t *testing.T) {
	for in, want := range map[string]string{
		"":                                  "",
		"Iosevka,  monospace":               `"Iosevka", monospace`,
		`"Fira  Code"<x>, 'JetBrains Mono'`: `"Fira Codex", "JetBrains Mono"`,
		" , ,":                              "",
		"BlinkMacSystemFont, -apple-system": `BlinkMacSystemFont, -apple-system`,
		"A 　B\x01":                          `"A B"`,
	} {
		got := NormalizeFontFamily(in)
		if got != want {
			t.Fatalf("%q → %q, want %q", in, got, want)
		}
		if NormalizeFontFamily(got) != got {
			t.Fatalf("not idempotent: %q", got)
		}
	}
}
