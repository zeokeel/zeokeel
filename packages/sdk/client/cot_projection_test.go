// Port of DSH packages/sdk/client/tests/cot-translation-projection.spec.ts.
//
// The SDK projection is a raw audit pass-through: plugin records the translator
// writes stay in `result.events` and in their `session.event` notifications, are
// not replaced by the assistant response, and never acquire surface metadata.

package sdkclient

import (
	"encoding/json"
	"os"
	"testing"
)

// translationProjection is DSH's `tests/expected/cot-translation-projection.json`.
type translationProjection struct {
	FinalResponse      string                   `json:"finalResponse"`
	AuditEvents        []map[string]any         `json:"auditEvents"`
	AuditNotifications []auditNotificationShape `json:"auditNotifications"`
	AssistantTexts     []string                 `json:"assistantTexts"`
}

// auditNotificationShape is one projected `session.event` notification.
type auditNotificationShape struct {
	Method string         `json:"method"`
	Event  map[string]any `json:"event"`
}

// isTranslationAudit reports a translator audit record.
func isTranslationAudit(event map[string]any) bool {
	kind, _ := event["type"].(string)
	return kind == "plugin:translator/request" || kind == "plugin:translator/result"
}

// TestCotTranslationProjectionKeepsTheMainResponse is DSH's `preserves common
// translation requests and results in SDK events without replacing the main
// response`.
func TestCotTranslationProjectionKeepsTheMainResponse(t *testing.T) {
	encoded, err := os.ReadFile("testdata/cot-translation-projection.json")
	if err != nil {
		t.Fatalf("read expected projection: %v", err)
	}
	var expected translationProjection
	if err := json.Unmarshal(encoded, &expected); err != nil {
		t.Fatalf("decode expected projection: %v", err)
	}
	auditJSON, err := json.Marshal(expected.AuditEvents)
	if err != nil {
		t.Fatal(err)
	}

	options := fakeRuntimeOptions(t, "translation")
	options.Environment = func() []string {
		environment := fakeRuntimeOptions(t, "translation").Environment()
		return append(environment,
			"ZEOKEEL_FAKE_TEXT="+expected.FinalResponse,
			"ZEOKEEL_FAKE_SESSION_EVENTS="+string(auditJSON),
		)
	}
	harness, err := NewHarnessWithRuntime(options, HarnessOptions{Provider: "fake", Model: "fake"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = harness.Close() })

	result, err := harness.Run("Keep the original response.", nil)
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if result.FinalResponse != expected.FinalResponse {
		t.Fatalf("final response = %q", result.FinalResponse)
	}

	// Every audit record survives verbatim in the collected events, and none of
	// them carries surface metadata the SDK would have to reconstruct.
	audits := []map[string]any{}
	for _, event := range result.Events {
		encoded, err := json.Marshal(event)
		if err != nil {
			t.Fatal(err)
		}
		var record map[string]any
		if err := json.Unmarshal(encoded, &record); err != nil {
			t.Fatal(err)
		}
		if !isTranslationAudit(record) {
			continue
		}
		if _, ok := record["surfaceOp"]; ok {
			t.Fatalf("audit event carries surfaceOp: %v", record)
		}
		if _, ok := record["sourceEventSeqs"]; ok {
			t.Fatalf("audit event carries sourceEventSeqs: %v", record)
		}
		audits = append(audits, record)
	}
	if len(audits) != len(expected.AuditEvents) || len(audits) != 2 {
		t.Fatalf("audit events = %d, want %d", len(audits), len(expected.AuditEvents))
	}
	got, _ := json.Marshal(audits)
	want, _ := json.Marshal(expected.AuditEvents)
	if string(got) != string(want) {
		t.Fatalf("audit events = %s\nwant %s", got, want)
	}

	// The same records reach the host as `session.event` notifications.
	notifications := []auditNotificationShape{}
	for _, notification := range result.Notifications {
		if notification.Method != "session.event" {
			continue
		}
		var payload struct {
			SessionID string         `json:"sessionId"`
			Event     map[string]any `json:"event"`
		}
		if err := json.Unmarshal(notification.Params, &payload); err != nil {
			t.Fatalf("decode session.event: %v", err)
		}
		if !isTranslationAudit(payload.Event) {
			continue
		}
		if payload.SessionID != result.SessionID {
			t.Fatalf("notification sessionId = %q", payload.SessionID)
		}
		notifications = append(notifications, auditNotificationShape{Method: "session.event", Event: payload.Event})
	}
	got, _ = json.Marshal(notifications)
	want, _ = json.Marshal(expected.AuditNotifications)
	if string(got) != string(want) {
		t.Fatalf("audit notifications = %s\nwant %s", got, want)
	}

	// The committed answer is untouched by the audit records.
	texts := []string{}
	for _, event := range result.Events {
		if event.Type != "assistant/message" {
			continue
		}
		var data struct {
			Message struct {
				Content []struct {
					Type string `json:"type"`
					Text string `json:"text"`
				} `json:"content"`
			} `json:"message"`
		}
		if err := event.DecodeData(&data); err != nil {
			t.Fatalf("decode assistant/message: %v", err)
		}
		for _, block := range data.Message.Content {
			if block.Type == "text" {
				texts = append(texts, block.Text)
			}
		}
	}
	got, _ = json.Marshal(texts)
	want, _ = json.Marshal(expected.AssistantTexts)
	if string(got) != string(want) {
		t.Fatalf("assistant texts = %s, want %s", got, want)
	}
}
