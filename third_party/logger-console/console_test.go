package loggerconsole

import (
	"bytes"
	"strings"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"
)

func fixed() time.Time { return time.Date(2024, 3, 5, 7, 8, 9, 0, time.Local) }

func TestRenderPlain(t *testing.T) {
	e := NewConsoleExporter(Options{Colors: false, ShowTime: "yyyy-MM-dd hh:mm:ss "})
	e.Now = fixed
	got := e.Render(cordis.LogRecord{Name: "app", Level: cordis.LogWarn, Message: "a\nb", TsUnixMs: 1})
	want := "2024-03-05 07:08:09 [W] app a\n" + strings.Repeat(" ", 4+20) + "b"
	if got != want {
		t.Fatalf("%q\n%q", got, want)
	}
	width, margin := 6, 2
	e.Label = &LabelStyle{Width: &width, Margin: &margin, Align: "right"}
	e.ShowTime = ""
	if got := e.Render(cordis.LogRecord{Name: "app", Level: cordis.LogInfo, Message: "x"}); got != "   app  [I]  x" {
		t.Fatalf("%q", got)
	}
}

func TestColorsAndCode(t *testing.T) {
	if Code("app", 0) != -1 {
		t.Fatal("code without colors")
	}
	if c := Code("app", 1); c < 1 || c > 6 {
		t.Fatal(c)
	}
	if got := Color(2, 200, "n", ";1"); got != "\u001b[38;5;200;1mn\u001b[0m" {
		t.Fatalf("%q", got)
	}
	if got := Color(1, 3, "n", ";1"); got != "\u001b[33mn\u001b[0m" {
		t.Fatalf("%q", got)
	}
}

func TestPluginExportsUntilDisposed(t *testing.T) {
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	before := root.LoggerService().ExporterCount()
	fiber, err := root.Plugin(Plugin{}, map[string]any{"colors": false})
	if err != nil {
		t.Fatal(err)
	}
	if root.LoggerService().ExporterCount() != before+1 {
		t.Fatal("exporter not registered")
	}
	if err := fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	if root.LoggerService().ExporterCount() != before {
		t.Fatal("exporter not removed")
	}
	var out bytes.Buffer
	e := NewConsoleExporter(Options{Colors: 0.0})
	e.Out = &out
	e.Export(cordis.LogRecord{Name: "n", Level: cordis.LogError, Message: "m"})
	if !strings.HasSuffix(out.String(), "[E] n m\n") {
		t.Fatalf("%q", out.String())
	}
}
