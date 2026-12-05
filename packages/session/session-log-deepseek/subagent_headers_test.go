// Port of DSH packages/session/session-log-deepseek/tests/subagent-headers.spec.ts.

package sessionlogdeepseek

import (
	"testing"

	"github.com/zeokeel/zeokeel/packages/core/session"
	ext "github.com/zeokeel/zeokeel/packages/llm/deepseek-llm-api-extensions"
)

func headers(h *host, id, purpose string) map[string]string {
	return h.registry.Headers(ext.DeepSeekLlmApiHeaderRequest{SessionID: id, Purpose: purpose})
}

func TestMarksOnlySubagentSessions(t *testing.T) {
	h := newHost(t, map[string]any{"enabled": true})
	parent := h.create(t, "parent", nil)
	fork := h.create(t, "fork", &session.CreateSessionOptions{Meta: &session.SessionHeaderMeta{ParentSession: parent.ID()}})
	side := h.create(t, "side", &session.CreateSessionOptions{Meta: &session.SessionHeaderMeta{Origin: "side", ParentSession: parent.ID()}})
	for _, id := range []string{string(parent.ID()), string(fork.ID()), string(side.ID()), "unloaded", ""} {
		if got := headers(h, id, ""); len(got) != 0 {
			t.Fatalf("%q: %v", id, got)
		}
	}
}

func TestSendsRecordedDirectParentRegardlessOfUploadEnabled(t *testing.T) {
	for _, enabled := range []bool{true, false} {
		h := newHost(t, map[string]any{"enabled": enabled})
		child := h.create(t, "child", &session.CreateSessionOptions{Meta: &session.SessionHeaderMeta{Origin: "subagent", ParentSession: "offline parent"}})
		deepEqual(t, headers(h, string(child.ID()), "compaction"), map[string]string{
			HeaderSessionType:           "subagent",
			HeaderSubagentParentSession: "offline parent",
		})
	}
}

func TestKeepsSubagentMarkerWhenParentIsAbsentOrUnsendable(t *testing.T) {
	h := newHost(t, map[string]any{"enabled": true})
	for i, parent := range []string{"", " leading", "trailing\t", "a\r\nb", "父"} {
		child := h.create(t, "child-"+string(rune('a'+i)), &session.CreateSessionOptions{Meta: &session.SessionHeaderMeta{Origin: "subagent", ParentSession: session.SessionID(parent)}})
		deepEqual(t, headers(h, string(child.ID()), ""), map[string]string{HeaderSessionType: "subagent"})
	}
	want := `deepseek-llm-api-extensions: omitting header "x-deepseek-harness-subagent-parent-session-id" from this request because its value cannot be sent verbatim as an HTTP field value`
	if got := h.logs.snapshot(); len(got) != 1 || got[0] != want {
		t.Fatalf("warnings %q", got)
	}
}
