// Port of DSH packages/experimental/tool-terminal/tests/render.spec.ts.

package toolterminal

import (
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/packages/terminal/terminal"
)

func strp(v string) *string { return &v }
func intp(v int) *int       { return &v }

func running() SessionStatus { return SessionStatus{terminal.Running} }

func exited(code *int, signal *string) terminal.TerminalSessionStatus {
	return terminal.TerminalSessionStatus{Kind: "exited", ExitCode: code, Signal: signal}
}

func TestRenderSpawnWithAndWithoutNamesOrMotd(t *testing.T) {
	if got := RenderSpawn(SpawnValue{SessionSnapshot: SessionSnapshot{SessionID: "pty-1", Type: "shell", Status: running()}}, 1024); got != "started terminal session pty-1 [type: shell]\n(no startup output)" {
		t.Fatalf("%q", got)
	}
	if got := RenderSpawn(SpawnValue{SessionSnapshot: SessionSnapshot{SessionID: "pty-2", Name: strp("main"), Type: "shell", Pid: intp(2), Status: running()}, Motd: "ready"}, 1024); !strings.Contains(got, "pty-2 (main)") {
		t.Fatalf("%q", got)
	}
}

func TestRenderRunningExitedEmptyAndTruncatedSends(t *testing.T) {
	if got := RenderSend(terminal.TerminalSendResult{WaitReason: "timeout", SessionStatus: terminal.Running, Truncated: true}, 1024); got != "(no new output)\n[wait: timeout]\n[session: running]\n[output truncated]" {
		t.Fatalf("%q", got)
	}
	for _, tc := range []struct {
		status terminal.TerminalSessionStatus
		want   string
	}{
		{exited(nil, strp("SIGTERM")), "exited code=null signal=SIGTERM"},
		{exited(intp(2), nil), "exited code=2 signal=null"},
		{exited(nil, nil), "exited code=null signal=null"},
	} {
		if got := RenderSend(terminal.TerminalSendResult{Viewport: "bye", WaitReason: "session_exit", SessionStatus: tc.status}, 1024); !strings.Contains(got, tc.want) {
			t.Fatalf("%q", got)
		}
	}
	for _, tc := range []struct {
		read terminal.TerminalSendRead
		want string
	}{
		{terminal.TerminalSendRead{Delta: "", Truncated: true}, "[output truncated]"},
		{terminal.TerminalSendRead{Delta: "x", Truncated: true}, "x\n[output truncated]"},
		{terminal.TerminalSendRead{Delta: "x\n", Truncated: true}, "x\n[output truncated]"},
		{terminal.TerminalSendRead{Delta: "x"}, "x"},
	} {
		if got := RenderSendRead(tc.read); got != tc.want {
			t.Fatalf("%+v: %q", tc.read, got)
		}
	}
}

func TestRenderHistoryAndEveryListStatusShape(t *testing.T) {
	if got := RenderRead(terminal.TerminalReadResult{Truncated: true}, 1024); got != "(no retained output)\n[lines: 0-0 of 0]\n[output truncated]" {
		t.Fatalf("%q", got)
	}
	if got := RenderList(nil, 1024); got != "(no terminal sessions)" {
		t.Fatalf("%q", got)
	}
	got := RenderList([]SessionSnapshot{
		{SessionID: "pty-1", Type: "shell", Status: running()},
		{SessionID: "pty-2", Name: strp("done"), Type: "shell", Pid: intp(9), Status: SessionStatus{exited(intp(2), nil)}},
		{SessionID: "pty-3", Type: "shell", Status: SessionStatus{exited(nil, strp("SIGTERM"))}},
		{SessionID: "pty-4", Type: "shell", Status: SessionStatus{exited(nil, nil)}},
	}, 1024)
	if got != "pty-1 [shell] running\npty-2 (done) [shell] exited code=2 signal=null pid=9\npty-3 [shell] exited code=null signal=SIGTERM\npty-4 [shell] exited code=null signal=null" {
		t.Fatalf("%q", got)
	}
}

func TestRenderBoundsCompleteUTF8ResultsWhileRetainingTerminalMetadataWhenItFits(t *testing.T) {
	send := RenderSend(terminal.TerminalSendResult{Viewport: "prefix-" + strings.Repeat("界", 40), WaitReason: "stdin_read", SessionStatus: terminal.Running}, 64)
	if len(send) > 64 || !strings.Contains(send, "[wait: stdin_read]") || !strings.Contains(send, "[output truncated]") {
		t.Fatalf("%q", send)
	}
	read := RenderRead(terminal.TerminalReadResult{Text: strings.Repeat("x", 200), TotalLines: 20, LineBegin: 0, LineEnd: 10}, 48)
	if len(read) > 48 || !strings.Contains(read, "[lines: 0-10 of 20]") {
		t.Fatalf("%q", read)
	}
	spawn := SpawnValue{SessionSnapshot: SessionSnapshot{SessionID: "pty-1", Type: "shell", Status: running()}, Motd: strings.Repeat("x", 200)}
	if got := RenderSpawn(spawn, 32); len(got) > 32 {
		t.Fatalf("%q", got)
	}
	bounded := RenderSpawn(spawn, 96)
	if !strings.Contains(bounded, "started terminal session pty-1") || !strings.Contains(bounded, "[output truncated]") {
		t.Fatalf("%q", bounded)
	}
	if got := RenderSend(terminal.TerminalSendResult{Viewport: strings.Repeat("x", 200), WaitReason: "stdin_read", SessionStatus: terminal.Running}, 8); len(got) > 8 {
		t.Fatalf("%q", got)
	}
	if got := BoundTerminalText(strings.Repeat("x", 200), 8); len(got) != 8 {
		t.Fatalf("%q", got)
	}
	if got := BoundTerminalText(strings.Repeat("x", 200), 32); !strings.HasSuffix(got, "[output truncated]") {
		t.Fatalf("%q", got)
	}
}
