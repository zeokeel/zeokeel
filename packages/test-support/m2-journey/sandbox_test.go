// The sandbox leg of the M2 journey: the `bash` tool the model calls runs on a
// real PTY whose argv is confined by the REAL sandbox-local provider at the
// Session's mode (permission-presets → sandbox-policy → terminal-bash →
// bwrap). A write inside the workspace lands; the same command's write beside
// the workspace is refused by the kernel and leaves no file.

package m2journey

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	"github.com/zeokeel/zeokeel/packages/sandbox/sandbox"
	sandboxlocal "github.com/zeokeel/zeokeel/packages/sandbox/sandbox-local"
)

// bwrapUsable skips when the real bwrap profile cannot be created here.
func bwrapUsable(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("bwrap"); err != nil {
		t.Skip("bwrap is not installed")
	}
	profile, err := sandboxlocal.BwrapProfileArgs(sandbox.SandboxPolicy{Mode: sandbox.ModeReadOnly, WorkspaceRoot: "/"})
	if err != nil {
		t.Fatalf("bwrap profile: %v", err)
	}
	if err := exec.Command("bwrap", append(profile, "--", "true")...).Run(); err != nil {
		t.Skipf("bwrap cannot create a profile here: %v", err)
	}
}

// TestM2JourneyBashRunsConfinedByTheRealSandbox drives one more real turn where
// the model's bash call writes inside and beside the workspace.
func TestM2JourneyBashRunsConfinedByTheRealSandbox(t *testing.T) {
	bwrapUsable(t)
	outside := scratch(t)
	insideFile := "m2-confined.txt"
	// LC_ALL=C keeps the kernel's refusal text ASCII (the host locale is zh_CN).
	command := "export LC_ALL=C LANG=C; printf 'inside' > " + insideFile +
		"; printf 'escaped' > " + filepath.Join(outside, "escaped.txt")
	adapter := &scriptedAdapter{
		fallback: "The confined command ran.",
		steps: []scriptStep{
			func(*llm.GenerateOptions) []llm.StreamChunk {
				return toolCallChunks("m2-sandbox-call", "bash", map[string]string{"command": command}, "")
			},
			func(*llm.GenerateOptions) []llm.StreamChunk { return textChunks("The confined command ran.") },
		},
	}
	h := composeJourney(t, options{adapter: adapter, provider: "mock", model: "mock", mode: "workspace-write"})
	sessionID := h.createSession(t)
	live, ok := h.sessions.Get(session.SessionID(sessionID))
	if !ok {
		t.Fatalf("created Session %s is not in the store", sessionID)
	}
	h.setPreset(t, sessionID, "workspace-write")

	mux := h.Host.Dial(t)
	mux.Open("follow", "session/follow",
		`{"request":{"address":{"kind":"session","sessionId":`+jsonString(sessionID)+`},"assistantStream":true}}`)
	h.prompt(t, sessionID, "m2-sandbox-request", "Write the marker inside the workspace.")

	var frames []string
	for {
		frame := mux.Read()
		frames = append(frames, frame)
		if strings.Contains(frame, `"type":"turn/end"`) {
			break
		}
		if len(frames) > 4096 {
			t.Fatalf("follow delivered %d frames without turn/end", len(frames))
		}
	}
	journal := assertWireShapeLoose(t, frames)
	if !containsString(journal, string(session.EventToolResult)) {
		t.Fatalf("journal has no tool result: %v", journal)
	}

	// The write inside the workspace landed.
	if data, err := os.ReadFile(filepath.Join(h.workspace, insideFile)); err != nil || string(data) != "inside" {
		t.Fatalf("%s = %q (%v), want the confined write to land", insideFile, data, err)
	}
	// The write beside the workspace was refused by the kernel and left no file.
	if _, err := os.Lstat(filepath.Join(outside, "escaped.txt")); err == nil {
		t.Fatalf("%s/escaped.txt exists: the sandbox did not confine the shell", outside)
	}
	// The tool result carries the kernel's refusal and the failing exit code.
	results := toolResultTexts(adapter.Requests()[len(adapter.Requests())-1])
	if len(results) == 0 {
		t.Fatal("the model saw no tool result")
	}
	last := results[len(results)-1]
	if !strings.Contains(last, "Read-only file system") && !strings.Contains(last, "Permission denied") {
		t.Fatalf("tool result = %q, want the sandbox refusal text", last)
	}
	if !strings.Contains(last, "[Command finished with exit code 1]") {
		t.Fatalf("tool result = %q, want exit code 1", last)
	}
	// The session's mode is durable and the shell spawned under it.
	var modes []string
	for _, event := range live.Events() {
		if event.Type == "sandbox/mode" {
			data, err := session.DecodeData[struct {
				Mode string `json:"mode"`
			}](event)
			if err != nil {
				t.Fatalf("sandbox/mode payload: %v", err)
			}
			modes = append(modes, data.Mode)
		}
	}
	if len(modes) == 0 || modes[len(modes)-1] != string(sandbox.ModeWorkspaceWrite) {
		t.Fatalf("sandbox modes = %v, want workspace-write", modes)
	}
	t.Logf("journal: %v", journal)
	t.Logf("tool result: %s", last)
}

// assertWireShapeLoose only checks the frame envelope and returns the journal,
// for journeys that assert their own event counts.
func assertWireShapeLoose(t *testing.T, frames []string) []string {
	t.Helper()
	if len(frames) == 0 {
		t.Fatal("no frames")
	}
	var journal []string
	for _, frame := range frames {
		var item struct {
			Type     string `json:"type"`
			StreamID string `json:"streamId"`
			Value    struct {
				Type  string `json:"type"`
				Event struct {
					Type string `json:"type"`
				} `json:"event"`
			} `json:"value"`
		}
		if err := json.Unmarshal([]byte(frame), &item); err != nil {
			t.Fatalf("frame is not a follow item: %s", frame)
		}
		if item.Type != "item" || item.StreamID != "follow" {
			t.Fatalf("unexpected frame envelope: %s", frame)
		}
		if item.Value.Type == "event" && item.Value.Event.Type != "" {
			journal = append(journal, item.Value.Event.Type)
		}
	}
	return journal
}

// containsString reports whether list holds item.
func containsString(list []string, item string) bool {
	for _, entry := range list {
		if entry == item {
			return true
		}
	}
	return false
}
