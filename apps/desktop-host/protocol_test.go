// Port of the runtime validation inside DSH apps/desktop-host/src/index.ts.
//
// The reference Host validates every received message field before acting;
// these cases pin the same accept/reject set.

package desktophost

import (
	"encoding/json"
	"errors"
	"testing"
)

func TestParseRequestAcceptsTheDocumentedShapes(t *testing.T) {
	cases := []struct {
		name string
		data string
		want Request
	}{
		{"shutdown", `{"type":"shutdown"}`, Request{Kind: MessageShutdown}},
		{"desktop-auth", `{"type":"desktop-auth","secret":"abc"}`, Request{Kind: MessageDesktopAuth, Secret: "abc"}},
		{"file-drag-resource", `{"type":"file-drag-resource","requestId":7,"address":"dsh-resource://file/session/s/a.txt"}`,
			Request{Kind: MessageFileDragResource, RequestID: 7, Address: "dsh-resource://file/session/s/a.txt"}},
		{"file-drag-cancel", `{"type":"file-drag-cancel","requestId":1}`, Request{Kind: MessageFileDragCancel, RequestID: 1}},
		{"quit-inspection", `{"type":"quit-inspection","requestId":9007199254740991}`,
			Request{Kind: MessageQuitInspection, RequestID: maxSafeInteger}},
		{"update-lock", `{"type":"update-tasks","requestId":2,"action":"lock"}`,
			Request{Kind: MessageUpdateTasks, RequestID: 2, Action: UpdateLock}},
		{"update-inspect", `{"type":"update-tasks","requestId":3,"action":"inspect"}`,
			Request{Kind: MessageUpdateTasks, RequestID: 3, Action: UpdateInspect}},
		{"update-unlock", `{"type":"update-tasks","requestId":4,"action":"unlock"}`,
			Request{Kind: MessageUpdateTasks, RequestID: 4, Action: UpdateUnlock}},
		{"shared-texture", `{"type":"shared-texture","requestId":5,"request":{"op":"capabilities"}}`,
			Request{Kind: MessageSharedTexture, RequestID: 5}},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			got, err := ParseRequest([]byte(testCase.data))
			if err != nil {
				t.Fatalf("ParseRequest: %v", err)
			}
			if got != testCase.want {
				t.Fatalf("ParseRequest = %+v; want %+v", got, testCase.want)
			}
		})
	}
}

func TestParseRequestRejectsMalformedMessages(t *testing.T) {
	cases := []struct {
		name string
		data string
	}{
		{"not json", `{"type":`},
		{"trailing data", `{"type":"shutdown"}{"type":"shutdown"}`},
		{"array", `["shutdown"]`},
		{"missing type", `{"requestId":1}`},
		{"unknown type", `{"type":"quit"}`},
		{"auth without secret", `{"type":"desktop-auth"}`},
		{"auth with numeric secret", `{"type":"desktop-auth","secret":7}`},
		{"resource without address", `{"type":"file-drag-resource","requestId":1}`},
		{"resource without id", `{"type":"file-drag-resource","address":"x"}`},
		{"fractional id", `{"type":"quit-inspection","requestId":1.5}`},
		{"string id", `{"type":"quit-inspection","requestId":"1"}`},
		{"negative id", `{"type":"quit-inspection","requestId":-1}`},
		{"zero id", `{"type":"quit-inspection","requestId":0}`},
		{"id beyond the safe range", `{"type":"quit-inspection","requestId":9007199254740992}`},
		{"unknown action", `{"type":"update-tasks","requestId":1,"action":"stop"}`},
		{"missing action", `{"type":"update-tasks","requestId":1}`},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			if _, err := ParseRequest([]byte(testCase.data)); !errors.Is(err, ErrRequestInvalid) {
				t.Fatalf("ParseRequest(%s) error = %v; want ErrRequestInvalid", testCase.data, err)
			}
		})
	}
}

func TestRepliesCarryTheCorrelationIdAndOneOutcome(t *testing.T) {
	reply := LocalDragResourceReply{
		Type: MessageFileDragResource, RequestID: 9,
		Resource: &LocalDragResource{Path: "/workspace/a.txt", SHA256: "ab", Size: 3},
	}
	encoded, err := json.Marshal(reply)
	if err != nil {
		t.Fatal(err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded["requestId"] != float64(9) || decoded["type"] != MessageFileDragResource {
		t.Fatalf("reply = %s; want the request id and type", encoded)
	}
	if _, present := decoded["error"]; present {
		t.Fatalf("a successful reply must omit error: %s", encoded)
	}

	failed := LocalDragResourceReply{Type: MessageFileDragResource, RequestID: 9, Error: "File drag resource unavailable"}
	encoded, err = json.Marshal(failed)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded["error"] != "File drag resource unavailable" || decoded["resource"] != nil {
		t.Fatalf("failed reply = %s; want the error and a null resource", encoded)
	}
}

func TestQuitInspectionReplayReportsUnknownAsActive(t *testing.T) {
	reply := QuitInspectionReply{Type: MessageQuitInspection, RequestID: 4, ActiveTasks: true,
		ScheduledTasks: false, Error: "desktop quit: Host is stopping"}
	encoded, err := json.Marshal(reply)
	if err != nil {
		t.Fatal(err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded["activeTasks"] != true || decoded["scheduledTasks"] != false {
		t.Fatalf("reply = %s; want scheduledTasks present and false", encoded)
	}
}
