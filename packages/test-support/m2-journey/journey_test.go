// The M2 end-to-end journey (HANDOFF.md §3 阶段 1.8): one browser-shaped
// conversation that crosses every layer M2 promises.
//
//	session/create → session/prompt (one sentence) → the model streams a
//	reply and asks for a `bash` call → APPROVAL: the first ask is rejected
//	and the command must not run, the second is approved and it runs on the
//	real PTY inside the real sandbox → turn/end → the Session is durable on
//	disk and replays from a fresh persistence instance.
//
// Only the model is scripted (DSH D13: no API key on this host).

package m2journey

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	userapproval "github.com/zeokeel/zeokeel/packages/interaction/user-approval"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

const (
	// userPrompt is the one sentence the journey sends.
	userPrompt = "Please write the approved marker file."
	// runsFile records one line per executed command: the rejection leg must
	// leave it absent/empty, the approval leg must append exactly once.
	runsFile   = "m2-runs.txt"
	markerFile = "m2-approved.txt"
	markerText = "approved-by-the-user"
	// gatedCommand is the tool call the model makes on both attempts.
	gatedCommand = "printf 'run\\n' >> " + runsFile + " && printf '" + markerText + "' > " + markerFile + " && cat " + markerFile
)

// TestM2JourneyCreatePromptBashApprovalTurnEnd is the whole journey under both
// artifact encodings: `zstd` is what DSH ships (and what the DSH interop script
// opens), `none` keeps the artifact readable while debugging. Both must replay
// identically.
func TestM2JourneyCreatePromptBashApprovalTurnEnd(t *testing.T) {
	for _, compression := range []string{"zstd", "none"} {
		t.Run("compression="+compression, func(t *testing.T) {
			runApprovalJourney(t, compression)
		})
	}
}

// runApprovalJourney drives one conversation end to end.
func runApprovalJourney(t *testing.T, compression string) {
	callBash := func(callID string) scriptStep {
		return func(*llm.GenerateOptions) []llm.StreamChunk {
			return toolCallChunks(callID, "bash", map[string]string{"command": gatedCommand}, "")
		}
	}
	finalAnswer := "The approved command ran and wrote " + markerFile + "."
	adapter := &scriptedAdapter{
		fallback: finalAnswer,
		steps: []scriptStep{
			callBash("m2-call-1"), // first attempt: the user rejects it
			callBash("m2-call-2"), // retried after the rejection: approved
			func(*llm.GenerateOptions) []llm.StreamChunk { return textChunks(finalAnswer) },
		},
	}
	h := composeJourney(t, options{
		adapter: adapter, provider: "mock", model: "mock", mode: "workspace-write",
		compression: compression,
	})

	// --- the approval plane: an ask source and a scripted user ---------------
	// The ask source stands in for DSH's policy hooks that return
	// `{kind:'ask'}` from `tools/pre-execute` (experimental/auto-review,
	// hooks-claude-code); the pipeline's real `serviceAsk` then routes the
	// question through the real approval service and the real audit events.
	// See PARITY.md deviation 1.
	decisions := []userapproval.ApprovalOutcome{
		userapproval.OutcomeRejected,
		userapproval.OutcomeAllowedOnce,
	}
	var askedMu sync.Mutex
	var asked []userapproval.ApprovalRequestEvent
	var decisionsLeft = append([]userapproval.ApprovalOutcome{}, decisions...)
	if _, err := userapproval.OnRequest(h.Host.Root, func(_ context.Context, request userapproval.ApprovalRequestEvent, next func() (userapproval.ApprovalOutcome, error)) (userapproval.ApprovalOutcome, error) {
		askedMu.Lock()
		defer askedMu.Unlock()
		asked = append(asked, request)
		if len(decisionsLeft) == 0 {
			return userapproval.OutcomeUnavailable, nil
		}
		outcome := decisionsLeft[0]
		decisionsLeft = decisionsLeft[1:]
		return outcome, nil
	}); err != nil {
		t.Fatal(err)
	}
	const askReason = "The M2 journey asks before running a shell command."
	var gateMu sync.Mutex
	var gated []string
	if _, err := tools.OnPreExecute(h.Host.Root, func(_ context.Context, exec *tools.ToolExecution, next func() (tools.PreToolDecision, error)) (tools.PreToolDecision, error) {
		if exec == nil || exec.Name != "bash" {
			return next()
		}
		gateMu.Lock()
		gated = append(gated, string(exec.CallID))
		gateMu.Unlock()
		return tools.AskDecision(askReason, map[string]string{"en": "Run the shell command?"}), nil
	}); err != nil {
		t.Fatal(err)
	}

	// --- create -------------------------------------------------------------
	sessionID := h.createSession(t)
	// The real preset path owns the two knobs this journey depends on: the
	// session's sandbox mode (workspace-write → the PTY is spawned under
	// bwrap) and its approval policy (ask).
	live, ok := h.sessions.Get(session.SessionID(sessionID))
	if !ok {
		t.Fatalf("created Session %s is not in the store", sessionID)
	}
	h.setPreset(t, sessionID, "workspace-write")
	if got, err := h.presets.Current(live); err != nil || got != "workspace-write" {
		t.Fatalf("current preset = %q (%v), want workspace-write", got, err)
	}
	if policy, ok := h.approval.OverrideOf(live); !ok || policy != userapproval.PolicyAsk {
		t.Fatalf("approval policy = %v (%v), want ask", policy, ok)
	}

	// --- follow (attached before the prompt, like the browser) --------------
	mux := h.Host.Dial(t)
	mux.Open("follow", "session/follow",
		`{"request":{"address":{"kind":"session","sessionId":`+jsonString(sessionID)+`},"assistantStream":true}}`)
	// The browser attaches the stream and only then lets the user send. Without
	// that ordering the prompt can commit events before the host cuts the
	// snapshot, so the durable journal legitimately starts later and the
	// journal assertions see a truncated conversation. Wait for the opening
	// frame, which is exactly the cut the client waits for too.
	attached := mux.Read()
	var opening struct {
		Type string `json:"type"`
	}
	var envelope struct {
		Value json.RawMessage `json:"value"`
	}
	if err := json.Unmarshal([]byte(attached), &envelope); err != nil {
		t.Fatalf("first follow frame is not JSON: %s", attached)
	}
	if err := json.Unmarshal(envelope.Value, &opening); err != nil {
		t.Fatalf("first follow frame value is not JSON: %s", attached)
	}
	if opening.Type != "snapshot" {
		t.Fatalf("first follow frame type = %q, want snapshot (frame: %s)", opening.Type, attached)
	}

	// --- prompt -------------------------------------------------------------
	h.prompt(t, sessionID, "m2-request-1", userPrompt)

	// --- collect the wire until turn/end ------------------------------------
	frames := []string{attached}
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

	// --- wire shape ---------------------------------------------------------
	journal := assertWireShape(t, frames)

	// --- approval: two asks, one rejection, one grant -----------------------
	askedMu.Lock()
	askCount := len(asked)
	askedCopy := append([]userapproval.ApprovalRequestEvent{}, asked...)
	askedMu.Unlock()
	gateMu.Lock()
	gateCount := len(gated)
	gateMu.Unlock()
	if gateCount != 2 || askCount != 2 {
		t.Fatalf("gate asked %d times, approval service asked %d times, want 2 and 2", gateCount, askCount)
	}
	for _, request := range askedCopy {
		if request.ToolName != "bash" {
			t.Fatalf("approval asked for tool %q, want bash", request.ToolName)
		}
		if request.Reason == nil || *request.Reason != askReason {
			t.Fatalf("approval reason = %v, want the gate's sentence", request.Reason)
		}
		if request.CallID != "m2-call-1" && request.CallID != "m2-call-2" {
			t.Fatalf("approval call id = %q", request.CallID)
		}
	}

	// --- the rejection leg did not execute, the approval leg did ------------
	runs, err := os.ReadFile(filepath.Join(h.workspace, runsFile))
	if err != nil {
		t.Fatalf("%s: %v", runsFile, err)
	}
	if string(runs) != "run\n" {
		t.Fatalf("%s = %q, want exactly one execution (the rejected ask must not run the command)", runsFile, runs)
	}
	marker, err := os.ReadFile(filepath.Join(h.workspace, markerFile))
	if err != nil {
		t.Fatalf("%s: %v", markerFile, err)
	}
	if string(marker) != markerText {
		t.Fatalf("%s = %q, want %q", markerFile, marker, markerText)
	}

	// --- the model saw the rejection, then the real output ------------------
	if adapter.Calls() != 3 {
		t.Fatalf("model calls = %d, want 3 (tool call, retry, final answer)", adapter.Calls())
	}
	requests := adapter.Requests()
	results := toolResultTexts(requests[len(requests)-1])
	if len(results) != 2 {
		t.Fatalf("final request carries %d tool results, want 2: %v", len(results), results)
	}
	if !strings.Contains(results[0], `the user rejected tool "bash"`) || !strings.Contains(results[0], "Error:") {
		t.Fatalf("first tool result = %q, want the pipeline's approval rejection", results[0])
	}
	if strings.Contains(results[0], markerText) {
		t.Fatalf("the rejected call produced output: %q", results[0])
	}
	if !strings.Contains(results[1], markerText) || !strings.Contains(results[1], "[Command finished with exit code 0]") {
		t.Fatalf("approved tool result = %q, want the command output and exit code", results[1])
	}

	// --- the durable audit trail pairs asked/decided, in order --------------
	assertApprovalAudit(t, live)

	// --- the log replays from disk ------------------------------------------
	path, size := h.waitStored(t, live)
	if !strings.HasPrefix(path, h.persistenceRoot()) {
		t.Fatalf("artifact %q is not under %q", path, h.persistenceRoot())
	}
	if size <= 0 {
		t.Fatalf("artifact %q is empty", path)
	}
	header, replayed := h.waitReplay(t, live)
	if string(header.ID) != sessionID {
		t.Fatalf("reopened header id = %q, want %q", header.ID, sessionID)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read artifact: %v", err)
	}
	lines := bytesLines(raw)
	if len(lines) == 0 {
		t.Fatalf("artifact %q holds no records", path)
	}
	if compression == "none" {
		// A plain artifact is the reviewer-facing evidence; a zstd artifact is
		// framed, so its content is asserted through the reopen above.
		if !strings.Contains(string(raw), `"turn/end"`) || !strings.Contains(string(raw), markerFile) {
			t.Fatalf("artifact %q does not hold the turn: %s", path, string(raw))
		}
	}

	liveEvents := live.Events()
	if len(replayed) != len(liveEvents) {
		t.Fatalf("replayed %d events, live log holds %d", len(replayed), len(liveEvents))
	}
	for i := range replayed {
		if replayed[i].Seq != liveEvents[i].Seq || replayed[i].Type != liveEvents[i].Type {
			t.Fatalf("event %d replayed as (%d,%s), live is (%d,%s)",
				i, replayed[i].Seq, replayed[i].Type, liveEvents[i].Seq, liveEvents[i].Type)
		}
	}
	userTexts, assistantTexts := messageTexts(t, replayed)
	if len(userTexts) != 1 || userTexts[0] != userPrompt {
		t.Fatalf("replayed user messages = %v", userTexts)
	}
	if len(assistantTexts) == 0 || assistantTexts[len(assistantTexts)-1] != finalAnswer {
		t.Fatalf("replayed assistant messages = %v", assistantTexts)
	}

	// --- after the turn the Session is live and idle ------------------------
	h.waitIdle(t, sessionID)
	body, err := h.state(t, sessionID)
	if err != nil || !strings.Contains(body, `"active":true`) || !strings.Contains(body, `"running":false`) {
		t.Fatalf("session/state = %s (%v)", body, err)
	}
	t.Logf("journey[%s]: %d frames, %d events, artifact %s (%d bytes), model calls %d",
		compression, len(frames), len(replayed), path, size, adapter.Calls())
	t.Logf("journal: %v", journal)
	writeSummary(t, h, sessionID, path, size, len(replayed), journal, assistantTexts)
}

// summary is the machine-readable handoff tools/e2e/dsh-reads-zeokeel-session.sh
// reads to point a published DSH at this home.
type summary struct {
	Compression   string   `json:"compression"`
	Home          string   `json:"home"`
	Persistence   string   `json:"persistenceRoot"`
	Workspace     string   `json:"workspace"`
	SessionID     string   `json:"sessionId"`
	Artifact      string   `json:"artifact"`
	ArtifactBytes int64    `json:"artifactBytes"`
	Records       int      `json:"records"`
	Journal       []string `json:"journal"`
	UserText      string   `json:"userText"`
	FinalAnswer   string   `json:"finalAnswer"`
}

// writeSummary records the journey's durable facts when the run is asked to
// keep its home for an external reader.
func writeSummary(t *testing.T, h *journeyHost, sessionID, artifact string, size int64, records int, journal, assistant []string) {
	t.Helper()
	root := os.Getenv("ZEOKEEL_M2_HOME")
	if root == "" {
		return
	}
	final := ""
	if len(assistant) > 0 {
		final = assistant[len(assistant)-1]
	}
	payload, err := json.MarshalIndent(summary{
		Compression: h.compression,
		Home:        h.home, Persistence: h.persistenceRoot(), Workspace: h.workspace,
		SessionID: sessionID, Artifact: artifact, ArtifactBytes: size, Records: records,
		Journal: journal, UserText: userPrompt, FinalAnswer: final,
	}, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	// summary.json always names the DSH-native (zstd) run: tools/e2e reads it.
	if err := os.WriteFile(filepath.Join(root, "summary.json"), append(payload, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "summary-"+h.compression+".json"), append(payload, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Logf("summary written to %s", filepath.Join(root, "summary.json"))
}

// wireEvent is the `event` member of one durable journal frame. The payload
// stays raw: `data.reason` is a string on some events (request/header) and an
// object on turn/end, exactly as DSH declares them.
type wireEvent struct {
	Type string          `json:"type"`
	Seq  int             `json:"seq"`
	Data json.RawMessage `json:"data"`
}

// assertWireShape checks the frame sequence against DSH's line shape: one
// `snapshot` opening, then `event` frames (the durable journal, each a
// `{type:'event',event:{seq,type,…}}` entry) and `assistant-stream` frames
// (`{type:'assistant-stream',frame:{…}}`), ending at the durable `turn/end`.
func assertWireShape(t *testing.T, frames []string) []string {
	t.Helper()
	if len(frames) < 3 {
		t.Fatalf("follow delivered %d frames: %v", len(frames), frames)
	}
	// The mux wraps every stream frame as
	// {"type":"item","streamId":"follow","value":<payload>}; the payload is the
	// follow frame whose shape DSH's typert client validates.
	openings := make([]json.RawMessage, 0, len(frames))
	for i, frame := range frames {
		var item struct {
			Type     string          `json:"type"`
			StreamID string          `json:"streamId"`
			Value    json.RawMessage `json:"value"`
		}
		if err := json.Unmarshal([]byte(frame), &item); err != nil {
			t.Fatalf("frame %d is not JSON: %s", i, frame)
		}
		if item.Type != "item" || item.StreamID != "follow" || len(item.Value) == 0 {
			t.Fatalf("frame %d is not a follow item: %s", i, frame)
		}
		openings = append(openings, item.Value)
	}
	var opening map[string]json.RawMessage
	if err := json.Unmarshal(openings[0], &opening); err != nil {
		t.Fatalf("opening frame is not JSON: %s", openings[0])
	}
	for _, key := range []string{"type", "header", "cursor", "records", "hasMore", "projections", "assistantStream"} {
		if _, ok := opening[key]; !ok {
			t.Fatalf("opening frame lacks %q: %s", key, openings[0])
		}
	}
	if got := string(opening["type"]); got != `"snapshot"` {
		t.Fatalf("first frame type = %s, want snapshot", got)
	}

	var events []wireEvent
	var streamFrames int
	var streamKinds []string
	// The opening's `cursor` is the inclusive cut it already covered, so the
	// first durable frame must be cursor+1 and the stream must stay gap-free.
	var cursor int
	if err := json.Unmarshal(opening["cursor"], &cursor); err != nil {
		t.Fatalf("snapshot cursor: %v", err)
	}
	lastSeq := cursor
	for i, frame := range openings[1:] {
		var envelope struct {
			Type  string          `json:"type"`
			Event json.RawMessage `json:"event"`
			Frame json.RawMessage `json:"frame"`
		}
		if err := json.Unmarshal([]byte(frame), &envelope); err != nil {
			t.Fatalf("frame %d is not JSON: %s", i+1, frame)
		}
		switch envelope.Type {
		case "event":
			if len(envelope.Event) == 0 {
				t.Fatalf("event frame %d lacks its entry: %s", i+1, frame)
			}
			var event wireEvent
			if err := json.Unmarshal(envelope.Event, &event); err != nil {
				t.Fatalf("event frame %d entry: %s", i+1, frame)
			}
			if event.Type == "" {
				t.Fatalf("event frame %d has no event type: %s", i+1, frame)
			}
			// DSH's entry schema: {type, seq, time, data}.
			var entry map[string]json.RawMessage
			if err := json.Unmarshal(envelope.Event, &entry); err != nil {
				t.Fatalf("event frame %d entry: %v", i+1, err)
			}
			for _, key := range []string{"type", "seq", "time", "data"} {
				if _, ok := entry[key]; !ok {
					t.Fatalf("event frame %d lacks %q: %s", i+1, key, frame)
				}
			}
			if event.Seq != lastSeq+1 {
				t.Fatalf("event seq %d after %d (frames must be gap-free): %s", event.Seq, lastSeq, frame)
			}
			lastSeq = event.Seq
			events = append(events, event)
		case "assistant-stream":
			if len(envelope.Frame) == 0 {
				t.Fatalf("assistant-stream frame %d lacks its frame: %s", i+1, frame)
			}
			// DSH's frame union: start {attemptId, revision, startedAfterSeq,
			// turn, step} | chunk {attemptId, revision, index, time, chunk} |
			// end {attemptId, revision, index, outcome}.
			var stream struct {
				Type       string `json:"type"`
				AttemptID  string `json:"attemptId"`
				Revision   int    `json:"revision"`
				StartedAft int    `json:"startedAfterSeq"`
			}
			if err := json.Unmarshal(envelope.Frame, &stream); err != nil {
				t.Fatalf("assistant-stream frame %d: %s", i+1, frame)
			}
			if stream.Type != "start" && stream.Type != "chunk" && stream.Type != "end" {
				t.Fatalf("assistant-stream frame %d kind = %q", i+1, stream.Type)
			}
			if stream.AttemptID == "" {
				t.Fatalf("assistant-stream frame %d lacks attemptId: %s", i+1, frame)
			}
			var fields map[string]json.RawMessage
			if err := json.Unmarshal(envelope.Frame, &fields); err != nil {
				t.Fatalf("assistant-stream frame %d: %v", i+1, err)
			}
			required := map[string][]string{
				"start": {"type", "attemptId", "revision", "startedAfterSeq", "turn", "step"},
				"chunk": {"type", "attemptId", "revision", "index", "time", "chunk"},
				"end":   {"type", "attemptId", "revision", "index", "outcome"},
			}[stream.Type]
			for _, key := range required {
				if _, ok := fields[key]; !ok {
					t.Fatalf("assistant-stream %s frame %d lacks %q: %s", stream.Type, i+1, key, frame)
				}
			}
			if stream.Type == "start" && stream.StartedAft < 0 {
				t.Fatalf("assistant-stream start %d has a negative cut: %s", i+1, frame)
			}
			streamFrames++
			streamKinds = append(streamKinds, stream.Type)
		case "projection", "ready":
			// Not opened by this request shape (no projection stream), but the
			// vocabulary is DSH's: never fail on a legal frame.
		default:
			t.Fatalf("frame %d has unknown type %q: %s", i+1, envelope.Type, frame)
		}
	}
	if streamFrames == 0 {
		t.Fatalf("no assistant-stream frames in %d frames", len(frames))
	}
	if streamKinds[0] != "start" || streamKinds[len(streamKinds)-1] != "end" {
		t.Fatalf("assistant-stream kinds = %v, want start … end", streamKinds)
	}

	// The durable journal must carry the whole conversation in order.
	count := func(eventType string) int {
		n := 0
		for _, event := range events {
			if event.Type == eventType {
				n++
			}
		}
		return n
	}
	want := map[string]int{
		session.EventTurnStart:        1,
		session.EventAssistantMessage: 3, // tool call, retry, final answer
		session.EventToolCall:         2,
		session.EventToolResult:       2,
		userapproval.EventAsked:       2,
		userapproval.EventDecided:     2,
		session.EventTurnEnd:          1,
	}
	for eventType, wantCount := range want {
		if got := count(eventType); got != wantCount {
			t.Fatalf("%s appears %d times, want %d (journal: %v)", eventType, got, wantCount, eventTypesOf(events))
		}
	}
	// Exactly one user-authored message; the other `user/message` record is the
	// `runtime-context` snapshot the host injects, carrying the working
	// directory, the sandbox mode and the approval policy this journey set.
	userMessages, contexts := 0, 0
	for _, event := range events {
		if event.Type != session.EventUserMessage {
			continue
		}
		switch userMessageSource(event.Data) {
		case llm.SourceUser:
			userMessages++
		case "runtime-context":
			contexts++
		}
	}
	if userMessages != 1 || contexts != 1 {
		t.Fatalf("%d user messages and %d runtime-context messages, want 1 and 1 (journal: %v)",
			userMessages, contexts, eventTypesOf(events))
	}
	if events[len(events)-1].Type != session.EventTurnEnd {
		t.Fatalf("last journal event is %q, want turn/end", events[len(events)-1].Type)
	}
	var ended struct {
		Reason struct {
			Kind string `json:"kind"`
		} `json:"reason"`
	}
	if err := json.Unmarshal(events[len(events)-1].Data, &ended); err != nil {
		t.Fatalf("turn/end payload: %v", err)
	}
	if got := ended.Reason.Kind; got != session.TurnEndCompleted {
		t.Fatalf("turn/end reason = %q, want %q", got, session.TurnEndCompleted)
	}
	order := eventTypesOf(events)
	assertBefore(t, order, session.EventUserMessage, session.EventAssistantMessage)
	assertBefore(t, order, session.EventAssistantMessage, session.EventToolCall)
	assertBefore(t, order, session.EventToolCall, userapproval.EventAsked)
	assertBefore(t, order, userapproval.EventAsked, userapproval.EventDecided)
	assertBefore(t, order, session.EventToolResult, session.EventTurnEnd)
	return order
}

// eventTypesOf flattens one journal's event types.
func eventTypesOf(events []wireEvent) []string {
	var types []string
	for _, event := range events {
		types = append(types, event.Type)
	}
	return types
}

// userMessageSource reads a `user/message` payload's source kind.
func userMessageSource(data json.RawMessage) string {
	var payload struct {
		Source struct {
			Kind string `json:"kind"`
		} `json:"source"`
	}
	if err := json.Unmarshal(data, &payload); err != nil {
		return ""
	}
	return payload.Source.Kind
}

// assertBefore fails unless first precedes second in order.
func assertBefore(t *testing.T, order []string, first, second string) {
	t.Helper()
	firstIndex, secondIndex := -1, -1
	for i, eventType := range order {
		if eventType == first && firstIndex < 0 {
			firstIndex = i
		}
		if eventType == second {
			secondIndex = i
		}
	}
	if firstIndex < 0 || secondIndex < 0 || firstIndex > secondIndex {
		t.Fatalf("%s must precede %s in %v", first, second, order)
	}
}

// assertApprovalAudit checks the session log's approval pair ordering: each
// `approval/decided` names an id that an earlier `approval/asked` created, and
// the outcomes are rejected then allowed-once.
func assertApprovalAudit(t *testing.T, live *session.Session) {
	t.Helper()
	var askedIDs []string
	var outcomes []string
	for _, event := range live.Events() {
		switch event.Type {
		case userapproval.EventAsked:
			data, err := session.DecodeData[userapproval.AskedData](event)
			if err != nil {
				t.Fatalf("approval/asked payload: %v", err)
			}
			if data.ToolName != "bash" {
				t.Fatalf("approval/asked toolName = %q", data.ToolName)
			}
			askedIDs = append(askedIDs, string(data.ID))
		case userapproval.EventDecided:
			data, err := session.DecodeData[userapproval.DecidedData](event)
			if err != nil {
				t.Fatalf("approval/decided payload: %v", err)
			}
			if len(askedIDs) == 0 || askedIDs[len(askedIDs)-1] != string(data.ID) {
				t.Fatalf("approval/decided %q does not answer the latest ask %v", data.ID, askedIDs)
			}
			outcomes = append(outcomes, string(data.Outcome))
		}
	}
	want := []string{string(userapproval.OutcomeRejected), string(userapproval.OutcomeAllowedOnce)}
	if len(outcomes) != len(want) || outcomes[0] != want[0] || outcomes[1] != want[1] {
		t.Fatalf("approval outcomes = %v, want %v", outcomes, want)
	}
}

// messageTexts extracts the durable user and assistant message texts.
func messageTexts(t *testing.T, events []session.SessionEvent) ([]string, []string) {
	t.Helper()
	var user, assistant []string
	for _, event := range events {
		if event.Type != session.EventUserMessage && event.Type != session.EventAssistantMessage {
			continue
		}
		// `user/message` carries the Message itself; `assistant/message`
		// wraps it as {turn, step, message, stream}.
		message := llm.Message{}
		if event.Type == session.EventUserMessage {
			decoded, err := session.DecodeData[llm.Message](event)
			if err != nil {
				t.Fatalf("%s payload: %v", event.Type, err)
			}
			message = decoded
			// The runtime-context snapshot and the approval-policy notice are
			// user-sourced too; only the user's own prompt belongs here.
			if message.Source.Kind != llm.SourceUser {
				continue
			}
		} else {
			decoded, err := session.DecodeData[session.AssistantMessageData](event)
			if err != nil {
				t.Fatalf("%s payload: %v", event.Type, err)
			}
			message = decoded.Message
		}
		var text strings.Builder
		for _, block := range message.Content {
			if block.Type == llm.BlockText {
				text.WriteString(block.Text)
			}
		}
		if event.Type == session.EventUserMessage {
			user = append(user, text.String())
		} else {
			assistant = append(assistant, text.String())
		}
	}
	return user, assistant
}

// bytesLines splits an NDJSON artifact into its non-empty records.
func bytesLines(raw []byte) [][]byte {
	var lines [][]byte
	for _, line := range strings.Split(string(raw), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		lines = append(lines, []byte(line))
	}
	return lines
}
