// Port of DSH packages/session/session-format-v0-to-v1/src/migration.ts.

package sessionformatv0tov1

import (
	"fmt"
	"strings"

	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
)

var legacyAssistantSourceKey = strings.Join([]string{"pro", "venance"}, "")

// SessionFormatV0ToV1 is the identity format edge that promotes released v0 into released v1.
var SessionFormatV0ToV1 = sf.MustDefineSessionFormatMigration(&sf.Migration{
	Name:        "@deepseek-ai/dsh-session-format-v0-to-v1",
	FromVersion: 0,
	ToVersion:   1,
	MigrateHeader: func(header sf.Header) (sf.Header, error) {
		if err := assertHeaderVersion(header, 0); err != nil {
			return nil, err
		}
		return header.With("version", 1), nil
	},
	CreateStage: func(input sf.MigrationStageInput) (sf.MigrationStage, error) {
		return newReleasedV0ToV1Stage(input)
	},
	ValidateTargetHeader: AssertReleasedV1Header,
})

type legacyNormalizationState struct {
	messageIDs   map[int]string
	retryIDs     map[string]string
	compactionID *string
}

type releasedV0ToV1Stage struct {
	input                     sf.MigrationStageInput
	headerInheritedEventCount int
	state                     *legacyNormalizationState
}

func newReleasedV0ToV1Stage(input sf.MigrationStageInput) (*releasedV0ToV1Stage, error) {
	if err := assertHeaderVersion(input.SourceHeader, 0); err != nil {
		return nil, err
	}
	n, err := sf.SessionFormatCount(input.SourceInheritedEventCount.AsValue(), "format v0 inherited event count")
	if err != nil {
		return nil, err
	}
	return &releasedV0ToV1Stage{
		input: input, headerInheritedEventCount: n,
		state: &legacyNormalizationState{messageIDs: map[int]string{}, retryIDs: map[string]string{}},
	}, nil
}

func (s *releasedV0ToV1Stage) HeaderInheritedEventCount() sf.OptionalCount {
	return sf.Count(s.headerInheritedEventCount)
}

func (s *releasedV0ToV1Stage) TransformEvent(event sf.Event, context sf.MigrationContext) (err error) {
	normalized, err := func() (e sf.Event, err error) {
		defer catch(&err)
		return normalizeReleasedV0Event(event, sf.HeaderID(s.input.SourceHeader), s.state), nil
	}()
	if err != nil {
		return err
	}
	if err := assertSourceDeliveryMarker(normalized, s.input); err != nil {
		return err
	}
	return context.EmitEvent(normalized)
}

func (s *releasedV0ToV1Stage) TransformRun(run sf.EventRun, context sf.MigrationContext) error {
	if _, ok := IsReleasedAssistantChunkRun(run); ok {
		return context.EmitRun(run)
	}
	for event := range run.Expand() {
		if err := s.TransformEvent(event, context); err != nil {
			return err
		}
	}
	return nil
}

func (s *releasedV0ToV1Stage) Finish(_ sf.MigrationContext) (int, error) {
	return s.headerInheritedEventCount, nil
}

func assertHeaderVersion(header sf.Header, version int) error {
	if !sf.StrictEqual(header.At("version"), version) {
		return sf.Errorf("expected format v%d header", version)
	}
	return nil
}

func normalizeReleasedV0Event(event sf.Event, sessionID string, state *legacyNormalizationState) sf.Event {
	named := normalizeLegacyCompactionType(event)
	assertSupportedLegacyType(named, sessionID)
	start := normalizeLegacyTurnStart(named, sessionID)
	end := normalizeLegacyTurnEnd(start, sessionID)
	header := normalizeLegacyRequestHeader(end, sessionID)
	steering := normalizeLegacySteering(header, sessionID)
	retry := normalizeLegacyRetry(steering, sessionID, state.retryIDs)
	compaction := normalizeLegacyCompaction(retry, sessionID, state)
	message := normalizeLegacyMessage(compaction, sessionID, state.messageIDs)
	if sf.EventType(message) != "assistant/chunk" {
		check(AssertReleasedEventPayload(message, 0))
	}
	if messageID, ok := eventMessageID(message); ok {
		state.messageIDs[sf.EventSeq(message)] = messageID
	}
	return message
}

func normalizeLegacyCompactionType(event sf.Event) sf.Event {
	switch sf.EventType(event) {
	case "compact/start":
		return event.With("type", "compaction/start")
	case "compact/summary":
		return event.With("type", "compaction/summary")
	case "compact/end":
		return event.With("type", "compaction/end")
	case "compact/prune":
		return event.With("type", "compaction/prune")
	}
	return event
}

func assertSourceDeliveryMarker(event sf.Event, input sf.MigrationStageInput) error {
	if sf.EventType(event) != "session-log-deepseek/delivery-accepted" {
		return nil
	}
	data, err := releasedV0Record(event.At("data"), fmt.Sprintf("%s %d data", sf.EventType(event), sf.EventSeq(event)))
	if err != nil {
		return err
	}
	acceptedVersion := data.At("sessionFormatVersion")
	if undef(acceptedVersion) || acceptedVersion == nil {
		acceptedVersion = 0.0
	}
	inherited := false
	if !undef(input.SourceHeader.At("parentSession")) {
		n, err := sf.SessionFormatCount(input.SourceInheritedEventCount.AsValue(), "format v0 inherited event count")
		if err != nil {
			return err
		}
		inherited = sf.EventSeq(event) < n
	}
	if sf.StrictEqual(acceptedVersion, 0) && !inherited && !sf.StrictEqual(data.At("sessionId"), input.SourceHeader.At("id")) {
		return sf.Errorf("current-generation delivery marker names the wrong Session")
	}
	return nil
}

func normalizeLegacyRetry(event sf.Event, sessionID string, retryIDs map[string]string) sf.Event {
	if sf.EventType(event) != "llm/retry" {
		return event
	}
	data := record(event.At("data"), fmt.Sprintf("llm/retry %d data", sf.EventSeq(event)))
	parts := []string{}
	for _, v := range []sf.Value{data.At("turn"), data.At("step"), data.At("provider"), data.At("policyKey")} {
		parts = append(parts, jsonStringifyMember(v))
	}
	chain := strings.Join(parts, "\x00")
	if retryID, ok := data.At("retryId").(string); ok && len(retryID) > 0 {
		retryIDs[chain] = retryID
		return event
	}
	if data.Has("retryId") {
		return event
	}
	migrated, ok := retryIDs[chain]
	if !ok {
		migrated = fmt.Sprintf("legacy-retry:%s:%d", sessionID, sf.EventSeq(event))
	}
	retryIDs[chain] = migrated
	return event.With("data", data.With("retryId", migrated))
}

// jsonStringifyMember mirrors `JSON.stringify(value)` inside Array.join, where
// an undefined result joins as the empty string.
func jsonStringifyMember(v sf.Value) string {
	if undef(v) {
		return ""
	}
	return sf.Stringify(v)
}

func normalizeLegacyCompaction(event sf.Event, sessionID string, state *legacyNormalizationState) sf.Event {
	typ := sf.EventType(event)
	seq := sf.EventSeq(event)
	if typ == "session/end-seed" {
		state.compactionID = nil
		return event
	}
	if typ == "compaction/start" {
		data := record(event.At("data"), fmt.Sprintf("compaction/start %d data", seq))
		if existing, ok := data.At("compactionId").(string); ok && len(existing) > 0 {
			state.compactionID = &existing
			return event
		}
		if data.Has("compactionId") {
			return event
		}
		id := fmt.Sprintf("legacy-compaction:%s:%d", sessionID, seq)
		state.compactionID = &id
		return event.With("data", data.With("compactionId", id))
	}
	if state.compactionID == nil {
		return event
	}
	compactionID := *state.compactionID
	if typ == "compaction/summary" || typ == "compaction/end" {
		normalized := addLegacyCompactionID(event, compactionID)
		if typ == "compaction/end" {
			state.compactionID = nil
		}
		return normalized
	}
	if typ != "user/message" {
		return event
	}
	data := record(event.At("data"), fmt.Sprintf("user/message %d data", seq))
	source, ok := sf.AsObject(data.At("source"))
	if !ok || source.At("kind") != "plugin" || source.At("plugin") != "compact" || source.Has("compactionId") {
		return event
	}
	return event.With("data", data.With("source", source.With("compactionId", compactionID)))
}

func addLegacyCompactionID(event sf.Event, compactionID string) sf.Event {
	data := record(event.At("data"), fmt.Sprintf("%s %d data", sf.EventType(event), sf.EventSeq(event)))
	if data.Has("compactionId") {
		return event
	}
	return event.With("data", data.With("compactionId", compactionID))
}

func normalizeLegacyRequestHeader(event sf.Event, sessionID string) sf.Event {
	if sf.EventType(event) != "request/header" {
		return event
	}
	seq := sf.EventSeq(event)
	data := record(event.At("data"), fmt.Sprintf("request/header %d data", seq))
	header := record(data.At("header"), fmt.Sprintf("request/header %d header", seq))
	if !header.Has("messagePrefix") {
		return event
	}
	if _, ok := sf.AsArray(header.At("messagePrefix")); !ok {
		throwf("session %s contains malformed request/header messagePrefix at seq %d", sf.Stringify(sessionID), seq)
	}
	return event.With("data", data.With("header", header.Without("messagePrefix")))
}

func assertSupportedLegacyType(event sf.Event, sessionID string) {
	typ := sf.EventType(event)
	seq := sf.EventSeq(event)
	if typ == "request/header-delta" || typ == "mode/set" {
		throw(sf.Unsupportedf("session %s contains unsupported legacy %s event at seq %d", sf.Stringify(sessionID), typ, seq))
	}
	if typ == "request/header" {
		data := record(event.At("data"), fmt.Sprintf("request/header %d data", seq))
		if data.At("reason") == "fallback" {
			throw(sf.Unsupportedf("session %s contains unsupported request/header reason \"fallback\" at seq %d", sf.Stringify(sessionID), seq))
		}
	}
}

func normalizeLegacySteering(event sf.Event, sessionID string) sf.Event {
	if sf.EventType(event) != "steering/message" {
		return event
	}
	seq := sf.EventSeq(event)
	label := fmt.Sprintf("steering/message %d data", seq)
	data := record(event.At("data"), label)
	if wrapped := data.At("message"); !undef(wrapped) {
		keys(data, []string{"turn", "message"}, nil, label)
		must(sf.SessionFormatCount(data.At("turn"), fmt.Sprintf("steering/message %d turn", seq)))
		return event.With("type", "user/message", "data", wrapped)
	}
	keys(data, []string{"turn", "content", "source"}, nil, label)
	must(sf.SessionFormatCount(data.At("turn"), fmt.Sprintf("steering/message %d turn", seq)))
	message := data.Without("turn")
	return event.With(
		"type", "user/message",
		"data", message.With("id", legacyMessageID(sessionID, seq), "role", "user"),
	)
}

func normalizeLegacyTurnStart(event sf.Event, sessionID string) sf.Event {
	if sf.EventType(event) != "turn/start" {
		return event
	}
	seq := sf.EventSeq(event)
	data := record(event.At("data"), fmt.Sprintf("turn/start %d data", seq))
	if !data.Has("trigger") {
		return event
	}
	keys(data, []string{"turn", "trigger"}, nil, fmt.Sprintf("turn/start %d data", seq))
	turn := must(sf.SessionFormatCount(data.At("turn"), fmt.Sprintf("turn/start %d turn", seq)))
	trigger := record(data.At("trigger"), fmt.Sprintf("turn/start %d trigger", seq))
	if kind, ok := trigger.At("kind").(string); turn < 1 || !ok || len(kind) == 0 {
		throw(malformedLegacy(sessionID, "turn/start", seq))
	}
	return event.With("data", sf.NewObject("turn", turn))
}

func normalizeLegacyTurnEnd(event sf.Event, sessionID string) sf.Event {
	if sf.EventType(event) != "turn/end" {
		return event
	}
	seq := sf.EventSeq(event)
	data := record(event.At("data"), fmt.Sprintf("turn/end %d data", seq))
	keys(data, []string{"turn", "reason"}, nil, fmt.Sprintf("turn/end %d data", seq))
	turn := must(sf.SessionFormatCount(data.At("turn"), fmt.Sprintf("turn/end %d turn", seq)))
	if turn < 1 {
		throw(malformedLegacy(sessionID, "turn/end", seq))
	}
	reasonLabel := fmt.Sprintf("turn/end %d reason", seq)
	reason := record(data.At("reason"), reasonLabel)
	kind, ok := reason.At("kind").(string)
	if !ok {
		throw(malformedLegacy(sessionID, "turn/end", seq))
	}
	var current *sf.Object
	switch kind {
	case "completed", "blocked", "max-tokens", "interrupted":
		keys(reason, []string{"kind"}, nil, reasonLabel)
		return event
	case "aborted":
		if reason.Has("reason") {
			return event
		}
		keys(reason, []string{"kind"}, nil, reasonLabel)
		current = sf.NewObject("kind", "aborted", "reason", sf.NewObject("kind", "legacy"))
	case "disposed":
		keys(reason, []string{"kind"}, nil, reasonLabel)
		current = sf.NewObject("kind", "aborted", "reason", sf.NewObject("kind", "disposed"))
	case "error":
		if reason.Has("error") {
			return event
		}
		current = normalizeLegacyErrorReason(reason, seq, sessionID)
	default:
		return event
	}
	return event.With("data", data.With("reason", current))
}

func normalizeLegacyErrorReason(reason *sf.Object, seq int, sessionID string) *sf.Object {
	must(sf.SessionFormatCount(reason.At("step"), fmt.Sprintf("turn/end %d error step", seq)))
	reasonLabel := fmt.Sprintf("turn/end %d reason", seq)
	if failure := reason.At("failure"); !undef(failure) {
		keys(reason, []string{"kind", "step", "failure"}, nil, reasonLabel)
		r := record(failure, fmt.Sprintf("turn/end %d failure", seq))
		keys(r, []string{"message", "code"}, []string{"status", "providerRetryAfterMs", "requestId"}, fmt.Sprintf("turn/end %d failure", seq))
		_, messageOK := r.At("message").(string)
		_, codeOK := r.At("code").(string)
		if !messageOK || !codeOK {
			throw(malformedLegacy(sessionID, "turn/end", seq))
		}
		return sf.NewObject("kind", "error", "error", r)
	}
	keys(reason, []string{"kind", "step", "message"}, []string{"code"}, reasonLabel)
	message, messageOK := reason.At("message").(string)
	code, codeOK := reason.At("code").(string)
	if !messageOK || (!undef(reason.At("code")) && !codeOK) {
		throw(malformedLegacy(sessionID, "turn/end", seq))
	}
	if !codeOK {
		code = "UNKNOWN"
	}
	return sf.NewObject("kind", "error", "error", sf.NewObject("message", message, "code", code))
}

func normalizeLegacyMessage(event sf.Event, sessionID string, messageIDs map[int]string) sf.Event {
	typ := sf.EventType(event)
	seq := sf.EventSeq(event)
	data := record(event.At("data"), fmt.Sprintf("%s %d data", typ, seq))
	switch typ {
	case "user/message":
		if data.Has("id") || data.Has("role") || data.Has("message") || !data.Has("content") || !data.Has("source") {
			return event
		}
		return event.With("data", data.With("id", legacyMessageID(sessionID, seq), "role", "user"))
	case "assistant/message":
		if data.Has("message") || !data.Has("content") || !data.Has(legacyAssistantSourceKey) {
			return event
		}
		content := data.At("content")
		eventData := data.Without("content")
		source := record(eventData.At(legacyAssistantSourceKey), fmt.Sprintf("assistant/message %d legacy source", seq))
		eventData.Delete(legacyAssistantSourceKey)
		return event.With("data", eventData.With("message", sf.NewObject(
			"id", legacyMessageID(sessionID, seq),
			"role", "assistant",
			"content", content,
			"source", source.With("kind", "model"),
		)))
	case "tool/result":
		if data.Has("message") || !data.Has("callId") || !data.Has("content") || !data.Has("isError") {
			return event
		}
		callID, callOK := data.At("callId").(string)
		isError, isErrorOK := data.At("isError").(bool)
		content := data.At("content")
		if !callOK || !isErrorOK || undef(content) {
			return event
		}
		eventData := data.Without("callId", "content", "isError")
		var messageID string
		if inheritedID, ok := replacementStart(event); !ok {
			messageID = legacyMessageID(sessionID, seq)
		} else {
			id, known := messageIDs[inheritedID]
			if !known {
				throwf("tool/result %d replacement cites a message without identity", seq)
			}
			messageID = id
		}
		return event.With("data", eventData.With("message", sf.NewObject(
			"id", messageID,
			"role", "user",
			"content", sf.Arr(sf.NewObject("type", "tool-result", "toolCallId", callID, "content", content, "isError", isError)),
			"source", sf.NewObject("kind", "tool", "callId", callID),
		)))
	}
	return event
}

func replacementStart(event sf.Event) (int, bool) {
	operation, ok := sf.AsObject(event.At("surfaceOp"))
	if !ok || operation.At("op") != "replace" {
		return 0, false
	}
	// Source envelope validation admits only non-negative safe replacement endpoints.
	n, _ := sf.AsNumber(operation.At("start"))
	return int(n), true
}

func eventMessageID(event sf.Event) (string, bool) {
	data := record(event.At("data"), fmt.Sprintf("%s %d data", sf.EventType(event), sf.EventSeq(event)))
	var message *sf.Object
	if sf.EventType(event) == "user/message" {
		message = data
	} else if m, ok := sf.AsObject(data.At("message")); ok {
		message = m
	}
	if message == nil {
		return "", false
	}
	id, ok := message.At("id").(string)
	return id, ok
}

func legacyMessageID(sessionID string, seq int) string {
	return fmt.Sprintf("legacy-message:%s:%d", sessionID, seq)
}

func malformedLegacy(sessionID, typ string, seq int) error {
	return sf.Errorf("session %s contains malformed pre-react-loop %s at seq %d", sf.Stringify(sessionID), typ, seq)
}
