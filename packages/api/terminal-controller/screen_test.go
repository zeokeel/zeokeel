// Go tests modeled on DSH tests/screen.spec.ts, run against the Go
// emulator (vt.go) in place of @xterm/headless.

package terminalcontroller

import (
	"reflect"
	"strings"
	"testing"
)

func screenOf(data string, cols int) *vtScreen {
	s := newVTScreen(cols, 6, 100)
	s.Write(data)
	return s
}

func rendered(s *vtScreen) []string {
	b := s.active
	return renderLines(b, 0, lastContentRow(b)+1)
}

func TestRenderLines(t *testing.T) {
	s := screenOf("$ make\r\nprogress 10%\rprogress 100%\r\n0123456789012345678901234\r\n终端输出\r\n$ ", 20)
	if got := rendered(s); !reflect.DeepEqual(got, []string{"$ make", "progress 100%", "0123456789012345678901234", "终端输出", "$"}) {
		t.Fatalf("%q", got)
	}
	alt := screenOf("history\r\n\x1b[?1049h\x1b[Hfull screen app", 20)
	if !alt.active.alternate || !reflect.DeepEqual(rendered(alt), []string{"full screen app"}) {
		t.Fatalf("%q", rendered(alt))
	}
	alt.Write("\x1b[?1049l")
	if got := rendered(alt); alt.active.alternate || got[0] != "history" {
		t.Fatalf("%q", got)
	}
	wrapped := screenOf("0123456789abcdefghij0123\r\n", 10)
	if got := renderLines(wrapped.active, 1, 3); !reflect.DeepEqual(got, []string{"abcdefghij0123"}) {
		t.Fatalf("%q", got)
	}
	if got := renderLines(screenOf("one", 20).active, 3, 3); len(got) != 0 {
		t.Fatalf("%q", got)
	}
	cursor := screenOf("done\r\n$ 0123456789abcdefghij", 10)
	if cursor.active.y != 3 || cursorLineStart(cursor.active) != 1 {
		t.Fatal(cursor.active.y, cursorLineStart(cursor.active))
	}
	if top := screenOf("0123456789abcdefghij", 10); cursorLineStart(top.active) != 0 {
		t.Fatal(cursorLineStart(top.active))
	}
	blank := screenOf("one\r\n\r\n", 20)
	if got := rendered(blank); !reflect.DeepEqual(got, []string{"one", "", ""}) || lastContentRow(blank.active) != 2 {
		t.Fatalf("%q", got)
	}
}

func TestEmulatorEditing(t *testing.T) {
	s := screenOf("\x1b[31mred\x1b[0m line\x1b]0;title\x07\r\nabcdef\x1b[3D\x1b[K!\r\nxyz\x1b[2J\x1b[Hfresh", 20)
	if got := rendered(s); got[0] != "fresh" {
		t.Fatalf("%q", got)
	}
	s = screenOf("red line\r\nabcdef\x1b[3D\x1b[K!\r\nab\x08\x08X\tY", 20)
	if got := rendered(s); !reflect.DeepEqual(got, []string{"red line", "abc!", "Xb      Y"}) {
		t.Fatalf("%q", got)
	}
	// Scrollback is bounded; a marker on a trimmed row is disposed.
	small := newVTScreen(10, 2, 2)
	small.Write("a\r\n")
	marker := &vtMarker{line: cursorLineStart(small.active)}
	small.active.markers = append(small.active.markers, marker)
	small.Write(strings.Repeat("x\r\n", 6))
	if !marker.disposed || len(small.active.lines) != 4 {
		t.Fatal(marker, len(small.active.lines))
	}
	// Resizing keeps text.
	s = screenOf("0123456789\r\n$ ", 20)
	s.Resize(5, 3)
	if got := rendered(s); got[0] != "0123456789" {
		t.Fatalf("%q", got)
	}
}

func TestPageLines(t *testing.T) {
	lines := []string{"first", "second", "third", "fourth"}
	cases := []struct {
		request TerminalScreenRequest
		want    TerminalScreenPage
	}{
		{TerminalScreenRequest{0, 2, 1000}, TerminalScreenPage{"third\nfourth", 4, 0, 2, false}},
		{TerminalScreenRequest{2, 5, 1000}, TerminalScreenPage{"first\nsecond", 4, 2, 4, false}},
		{TerminalScreenRequest{9, 2, 1000}, TerminalScreenPage{"", 4, 9, 9, false}},
		{TerminalScreenRequest{0, 4, 12}, TerminalScreenPage{"third\nfourth", 4, 0, 2, true}},
	}
	for _, c := range cases {
		if got := pageLines(lines, c.request); got != c.want {
			t.Fatal(c.request, got)
		}
	}
	if got := pageLines([]string{"前缀终端"}, TerminalScreenRequest{0, 1, 7}); got != (TerminalScreenPage{"终端", 1, 0, 1, true}) {
		t.Fatal(got)
	}
}
