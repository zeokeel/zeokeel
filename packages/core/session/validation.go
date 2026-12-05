// Port of DSH packages/core/session/src/validation.ts.
//
// Session header, seed-event, and inherited-cut validation shared by Session
// construction and log validation.

package session

import (
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"time"

	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
)

var jsonUnmarshal = json.Unmarshal

// isAbsolutePath mirrors node:path isAbsolute for the host platform.
var isAbsolutePath = filepath.IsAbs

// validateSessionHeaderValue validates one header JSON record and decodes it.
func validateSessionHeaderValue(id SessionID, input sf.Value) (SessionHeader, error) {
	header, ok := record(input)
	if !ok {
		return SessionHeader{}, errors.New("session header is not a plain JSON record")
	}
	if header.Has("seedLength") {
		return SessionHeader{}, errors.New(`session header has invalid field "seedLength"`)
	}
	if version, ok := isNumber(header.At("version")); !ok || version != SessionFormatVersion {
		return SessionHeader{}, fmt.Errorf("session header version must be %d, got %s", SessionFormatVersion, jsString(header.At("version")))
	}
	if header.At("id") != string(id) {
		return SessionHeader{}, fmt.Errorf(`session header id "%s" does not match session id "%s"`, jsString(header.At("id")), id)
	}
	createdAt, _ := isNumber(header.At("createdAt"))
	if !isSafeInteger(header.At("createdAt")) || createdAt < 0 {
		return SessionHeader{}, errors.New("session header createdAt must be a non-negative safe integer")
	}
	out := SessionHeader{Version: SessionFormatVersion, ID: id, CreatedAt: int64(createdAt)}
	if cwd := header.At("cwd"); !sf.IsUndefined(cwd) {
		s, ok := isString(cwd)
		if !ok {
			return SessionHeader{}, errors.New("session header cwd must be a string")
		}
		if !isAbsolutePath(s) {
			return SessionHeader{}, fmt.Errorf(`session header cwd must be an absolute path, got "%s"`, s)
		}
		out.Cwd = s
	}
	if parent := header.At("parentSession"); !sf.IsUndefined(parent) {
		s, ok := isString(parent)
		if !ok {
			return SessionHeader{}, errors.New("session header parentSession must be a string")
		}
		out.ParentSession = SessionID(s)
	}
	seeded, ok := header.At("isSeeded").(bool)
	if !ok {
		return SessionHeader{}, errors.New("session header isSeeded must be a boolean")
	}
	out.IsSeeded = seeded
	if origin := header.At("origin"); !sf.IsUndefined(origin) {
		if origin != "subagent" && origin != "side" {
			return SessionHeader{}, errors.New(`session header origin must be "subagent" or "side"`)
		}
		out.Origin = SessionOrigin(origin.(string))
	}
	if depth := header.At("delegationDepth"); !sf.IsUndefined(depth) {
		n, _ := isNumber(depth)
		if !isSafeInteger(depth) || n < 0 {
			return SessionHeader{}, errors.New("session header delegationDepth must be a non-negative safe integer")
		}
		d := int(n)
		out.DelegationDepth = &d
	}
	if preset := header.At("agentPreset"); !sf.IsUndefined(preset) {
		s, ok := isString(preset)
		if !ok {
			return SessionHeader{}, errors.New("session header agentPreset must be a string")
		}
		out.AgentPreset = s
	}
	return out, nil
}

// jsString renders a value like JS String(value).
func jsString(v sf.Value) string {
	if sf.IsUndefined(v) {
		return "undefined"
	}
	switch x := v.(type) {
	case string:
		return x
	case nil:
		return "null"
	case bool, float64, int:
		return sf.Stringify(x)
	case []sf.Value:
		parts := ""
		for i, it := range x {
			if i > 0 {
				parts += ","
			}
			if it != nil && !sf.IsUndefined(it) {
				parts += jsString(it)
			}
		}
		return parts
	}
	return "[object Object]"
}

// ValidateRestoredSessionHeader validates one persistence header (a JSON
// record) for the Session identity id.
func ValidateRestoredSessionHeader(id SessionID, input sf.Value) (SessionHeader, error) {
	return validateSessionHeaderValue(id, input)
}

// validateHeader validates a typed header (snapshot or restore).
func validateHeader(id SessionID, header SessionHeader) (SessionHeader, error) {
	return validateSessionHeaderValue(id, header.ToObject())
}

// snapshotSessionHeader validates the creation metadata published by a
// session; nil synthesizes a minimal current-format header.
func snapshotSessionHeader(id SessionID, source *SessionHeader) (SessionHeader, error) {
	if source == nil {
		return SessionHeader{Version: SessionFormatVersion, ID: id, CreatedAt: time.Now().UnixMilli()}, nil
	}
	return validateHeader(id, *source)
}

// EventFromValue decodes one stored event envelope (a JSON object) into a
// SessionEvent, validating it like a restored seed event without position.
// The original envelope is retained so re-encoding is byte-exact.
func EventFromValue(value sf.Value) (SessionEvent, error) {
	return decodeEnvelope(value, "session event has an invalid event envelope", "session event")
}

func seedEnvelopeError(index int) string {
	return fmt.Sprintf("seed event at index %d has an invalid event envelope", index)
}

// decodeEnvelope validates the fixed event envelope (assertSessionEventEnvelope
// without the data checks) and builds the typed event.
func decodeEnvelope(value sf.Value, invalid string, _ string) (SessionEvent, error) {
	event, ok := record(value)
	if !ok {
		return SessionEvent{}, errors.New(invalid)
	}
	for _, key := range event.Keys() {
		switch key {
		case "type", "seq", "time", "data", "surfaceOp", "sourceEventSeqs", "ignorable":
		default:
			return SessionEvent{}, errors.New(invalid)
		}
	}
	eventType, typeOK := isString(event.At("type"))
	seq, _ := isNumber(event.At("seq"))
	t, _ := isNumber(event.At("time"))
	ignorable := event.At("ignorable")
	if !typeOK || !isEventSeq(event.At("seq")) || !isSafeInteger(event.At("time")) ||
		sf.IsUndefined(event.At("data")) || (!sf.IsUndefined(ignorable) && ignorable != true) {
		return SessionEvent{}, errors.New(invalid)
	}
	out := SessionEvent{Type: eventType, Seq: SessionSeq(seq), Time: int64(t), Data: event.At("data"), Ignorable: ignorable == true, raw: event}
	// Typed surface members for consumers; validation reads the raw values.
	if op := event.At("surfaceOp"); op == "append" {
		out.SurfaceOp = &SurfaceOp{}
	} else if o, ok := record(op); ok && isReplaceOp(o) {
		start, _ := sf.AsNumber(o.At("startSeq"))
		end, _ := sf.AsNumber(o.At("endSeq"))
		r := ReplaceOp(SessionSeq(start), SessionSeq(end))
		out.SurfaceOp = &r
	}
	if list, ok := isArray(event.At("sourceEventSeqs")); ok {
		seqs := make([]SessionSeq, 0, len(list))
		valid := true
		for _, item := range list {
			if !isEventSeq(item) {
				valid = false
				break
			}
			n, _ := sf.AsNumber(item)
			seqs = append(seqs, SessionSeq(n))
		}
		if valid {
			out.SourceEventSeqs = seqs
		}
	}
	return out, nil
}

// assertSessionEventEnvelope validates the envelope plus the local data
// checks of one seed event.
func assertSessionEventEnvelope(event SessionEvent, index int) error {
	if err := ValidateSessionEventData(event.Type, event.Data, fmt.Sprintf("seed %s at index %d", event.Type, index)); err != nil {
		return err
	}
	switch event.Type {
	case EventRequestHeader, EventDeveloperMessage, EventSystemMessage, EventUserMessage,
		EventAssistantAttempt, EventAssistantMessage, EventToolResult:
		return assertCurrentLlmShape(event, index)
	}
	return nil
}

// checkEnvelopeFields validates a constructed (typed) event's envelope values.
func checkEnvelopeFields(event SessionEvent, index int) error {
	if event.Seq < 0 || event.Seq > MaxSafeInteger || event.Time > MaxSafeInteger || event.Time < -MaxSafeInteger ||
		sf.IsUndefined(event.Data) {
		return errors.New(seedEnvelopeError(index))
	}
	return nil
}

func assertCurrentLlmShape(event SessionEvent, index int) error {
	data := event.Data
	if event.Type == EventRequestHeader {
		header := get(data, "header")
		config := get(header, "config")
		if !hasProviderModel(config) {
			return fmt.Errorf("seed request/header at index %d lacks provider/model", index)
		}
		if effort := get(config, "reasoningEffort"); !sf.IsUndefined(effort) {
			if s, ok := isString(effort); !ok || s == "" {
				return fmt.Errorf("seed request/header at index %d has an invalid reasoningEffort", index)
			}
		}
		if err := assertAdapterDefaults(get(header, "adapterDefaults"), config, index); err != nil {
			return err
		}
		reason := get(data, "reason")
		if reason != "initial" && reason != "resume" && reason != "change" && reason != "series" {
			return fmt.Errorf("seed request/header at index %d has an invalid reason", index)
		}
		if starts := get(data, "startsSeries"); !sf.IsUndefined(starts) && starts != true {
			return fmt.Errorf("seed request/header at index %d has an invalid startsSeries marker", index)
		}
	}
	if event.Type == EventAssistantAttempt {
		return assertAssistantSettlementShape(data, event.Type, index)
	}
	if !surfaceEventTypes[event.Type] {
		return nil
	}
	if err := AssertMessageEventShape(event.Type, event.Data, fmt.Sprintf("seed %s at index %d", event.Type, index)); err != nil {
		return err
	}
	if event.Type == EventAssistantMessage {
		return assertAssistantSettlementShape(data, event.Type, index)
	}
	return nil
}

func assertAssistantSettlementShape(data sf.Value, eventType string, index int) error {
	_, streamOK := isArray(get(data, "stream"))
	if !isEventSeq(get(data, "turn")) || !isEventSeq(get(data, "step")) || !streamOK {
		return fmt.Errorf("seed %s at index %d has invalid settlement fields", eventType, index)
	}
	return nil
}

func assertAdapterDefaults(value sf.Value, config sf.Value, index int) error {
	if sf.IsUndefined(value) {
		return nil
	}
	defaults, ok := record(value)
	invalid := fmt.Errorf("seed request/header at index %d has invalid adapterDefaults", index)
	if !ok {
		return invalid
	}
	for _, key := range defaults.Keys() {
		if key != "reasoningEffort" && key != "maxTokens" {
			return invalid
		}
		if defaults.At(key) != true {
			return invalid
		}
	}
	if defaults.At("reasoningEffort") == true && sf.IsUndefined(get(config, "reasoningEffort")) ||
		defaults.At("maxTokens") == true && sf.IsUndefined(get(config, "maxTokens")) {
		return invalid
	}
	return nil
}

var messageRoleByType = map[string]string{
	EventSystemMessage:    "system",
	EventDeveloperMessage: "developer",
	EventUserMessage:      "user",
	EventAssistantMessage: "assistant",
	EventToolResult:       "tool",
}

// assertSystemSectionMetadata validates system-prompt source attribution.
func assertSystemSectionMetadata(source *sf.Object, content sf.Value, subject string) error {
	for _, marker := range []string{"complete", "reset"} {
		if v := source.At(marker); !sf.IsUndefined(v) && v != true {
			return fmt.Errorf("%s has invalid %s system prompt marker", subject, marker)
		}
	}
	sectionsValue := source.At("sections")
	if sf.IsUndefined(sectionsValue) {
		if !sf.IsUndefined(source.At("reset")) {
			return fmt.Errorf("%s requires system section attribution", subject)
		}
		return nil
	}
	invalid := fmt.Errorf("%s has invalid system section attribution", subject)
	sections, sectionsOK := isArray(sectionsValue)
	blocks, contentOK := isArray(content)
	if !sectionsOK || !contentOK {
		return invalid
	}
	for _, block := range blocks {
		b, ok := record(block)
		if !ok || !b.Has("type") || b.At("type") != "text" || !b.Has("text") {
			return invalid
		}
		if _, ok := isString(b.At("text")); !ok {
			return invalid
		}
	}
	names := map[string]bool{}
	indices := map[int]bool{}
	for _, sectionValue := range sections {
		section, ok := record(sectionValue)
		if !ok {
			return invalid
		}
		name, ok := isString(section.At("name"))
		if !ok || name == "" {
			return invalid
		}
		state := section.At("state")
		if state != "active" && state != "retired" {
			return invalid
		}
		if state == "active" {
			n, isNum := isNumber(section.At("order"))
			if !section.Has("order") || !isNum || n != n || n > 1e308 || n < -1e308 {
				return invalid
			}
		}
		contentIndex := section.At("contentIndex")
		if state == "retired" && !sf.IsUndefined(contentIndex) {
			return invalid
		}
		var references []sf.Value
		if state == "active" {
			references = append(references, contentIndex)
		}
		if noticeIndex := section.At("noticeIndex"); !sf.IsUndefined(noticeIndex) {
			notices, ok := isArray(noticeIndex)
			if !ok {
				return invalid
			}
			references = append(references, notices...)
		}
		if names[name] {
			return invalid
		}
		names[name] = true
		for _, reference := range references {
			n, _ := isNumber(reference)
			if !isSafeInteger(reference) || n < 0 || int(n) >= len(blocks) || indices[int(n)] {
				return invalid
			}
			indices[int(n)] = true
		}
	}
	return nil
}

// AssertMessageEventShape validates only the event-specific invariants needed
// to safely replay a message; events that produce no message pass unchecked.
func AssertMessageEventShape(eventType string, data sf.Value, subject string) error {
	expectedRole, ok := messageRoleByType[eventType]
	if !ok {
		return nil
	}
	message := get(data, "message")
	if eventType == EventUserMessage {
		message = data
		if _, ok := record(data); !ok {
			message = sf.Undefined
		}
	}
	messageRecord, ok := record(message)
	if id, idOK := isString(get(message, "id")); !ok || !idOK || id == "" {
		return fmt.Errorf("%s lacks an identified message", subject)
	}
	if messageRecord.At("role") != expectedRole {
		return fmt.Errorf(`%s message must have role "%s"`, subject, expectedRole)
	}
	source, ok := record(messageRecord.At("source"))
	if kind, kindOK := isString(get(source, "kind")); !ok || !kindOK || kind == "" {
		return fmt.Errorf("%s message has invalid source", subject)
	}
	if _, ok := isArray(messageRecord.At("content")); !ok {
		return fmt.Errorf("%s message has invalid content", subject)
	}
	switch eventType {
	case EventSystemMessage:
		if source.At("kind") != "system-prompt" {
			return fmt.Errorf("%s message must have system-prompt source", subject)
		}
		return assertSystemSectionMetadata(source, messageRecord.At("content"), subject)
	case EventAssistantMessage:
		if source.At("kind") != "model" || !hasProviderModel(source) {
			return fmt.Errorf("%s message must have model source", subject)
		}
		return nil
	case EventToolResult:
		callID, ok := isString(source.At("callId"))
		if source.At("kind") != "tool" || !ok || callID == "" {
			return fmt.Errorf("%s message must have tool source", subject)
		}
		if messageRecord.At("toolCallId") != callID {
			return fmt.Errorf("%s message has mismatched tool call ids", subject)
		}
	}
	return nil
}

func hasProviderModel(value sf.Value) bool {
	provider, pok := isString(get(value, "provider"))
	model, mok := isString(get(value, "model"))
	return pok && provider != "" && mok && model != ""
}

// SessionSeedMode is the construction mode: "snapshot" borrows events like
// Session.Create; an event state adopts them like Session.FromRestore.
type SessionSeedMode string

// SeedSnapshot is the borrowing construction mode.
const SeedSnapshot SessionSeedMode = "snapshot"

// validateSeedEvent validates one seed event's lossless JSON form, envelope,
// and position; snapshot mode returns a detached copy.
func validateSeedEvent(source SessionEvent, index int, mode SessionSeedMode) (SessionEvent, error) {
	event := source
	if mode == SeedSnapshot {
		data, ok := ToJSONValue(source.Data)
		if !ok {
			return SessionEvent{}, fmt.Errorf("seed event at index %d is not losslessly JSON-serializable", index)
		}
		event.Data = data
		event.SourceEventSeqs = cloneSeqs(source.SourceEventSeqs)
		if source.SurfaceOp != nil {
			op := *source.SurfaceOp
			event.SurfaceOp = &op
		}
		if source.raw != nil {
			raw, ok := sf.CloneJSON(source.raw)
			if !ok {
				return SessionEvent{}, fmt.Errorf("seed event at index %d is not losslessly JSON-serializable", index)
			}
			event.raw = raw.(*sf.Object)
			event.Data = event.raw.At("data")
		}
	} else if !isPlainJSON(source.Data, 0) {
		// Restored events are decoded JSON; a Go-typed payload is normalized.
		data, ok := ToJSONValue(source.Data)
		if !ok {
			return SessionEvent{}, fmt.Errorf("seed event at index %d is not losslessly JSON-serializable", index)
		}
		event.Data = data
	}
	if err := checkEnvelopeFields(event, index); err != nil {
		return SessionEvent{}, err
	}
	if err := assertSessionEventEnvelope(event, index); err != nil {
		return SessionEvent{}, err
	}
	if int(event.Seq) != index {
		return SessionEvent{}, fmt.Errorf("seed event at index %d has seq %d (expected %d); seed must be contiguous from 0", index, event.Seq, index)
	}
	return event, nil
}

func cloneSeqs(seqs []SessionSeq) []SessionSeq {
	if seqs == nil {
		return nil
	}
	return append([]SessionSeq{}, seqs...)
}

// replaySurfaceEvent admits one validated seed event through the surface transition.
func replaySurfaceEvent(event SessionEvent, index int, surface *SurfaceManager) error {
	if err := surface.ValidateNext(event); err != nil {
		return fmt.Errorf("invalid seed event at index %d: %s", index, err.Error())
	}
	return nil
}

// acceptSeedEvents validates seed events in order and pushes each accepted
// event into log, which surface reads.
func acceptSeedEvents(seed []SessionEvent, mode SessionSeedMode, log *[]SessionEvent, surface *SurfaceManager) error {
	for index, source := range seed {
		event, err := validateSeedEvent(source, index, mode)
		if err != nil {
			return err
		}
		if err := replaySurfaceEvent(event, index, surface); err != nil {
			return err
		}
		*log = append(*log, event)
	}
	return nil
}

func isInheritedSeedMarker(log []SessionEvent, index int) bool {
	if index < 0 || index >= len(log) {
		return false
	}
	event := log[index]
	return event.Type == EventEndSeed && get(event.Data, "inherited") == true
}

// validateInheritedCut validates the inherited cut of a constructed log
// against its validated header.
func validateInheritedCut(header SessionHeader, hasSeed bool, supplied *SessionLogOffset, log []SessionEvent, mode SessionSeedMode) (SessionLogOffset, error) {
	if header.IsSeeded && !hasSeed {
		return 0, errors.New("seeded session requires an explicit constructor seed")
	}
	if header.IsSeeded && supplied == nil {
		return 0, errors.New("seeded session requires an inherited event count")
	}
	var count SessionLogOffset
	if supplied != nil {
		if *supplied < 0 {
			return 0, fmt.Errorf("SessionLogOffset must be a non-negative safe integer, got %d", *supplied)
		}
		count = *supplied
	}
	if !header.IsSeeded && count != 0 {
		return 0, errors.New("unseeded session inherited event count must be 0")
	}
	if int(count) > len(log) {
		return 0, errors.New("session inherited event count exceeds its event log")
	}
	marked := isInheritedSeedMarker(log, int(count))
	if mode == SeedSnapshot && header.IsSeeded && int(count) != len(log) && !marked {
		return 0, errors.New("seeded session constructor seed must equal its inherited prefix or mark its inherited cut")
	}
	if marked {
		for i := int(count) + 1; i < len(log); i++ {
			if isInheritedSeedMarker(log, i) {
				return 0, errors.New("session inherited event count must identify the final inherited marker")
			}
		}
	}
	return count, nil
}

// NeedsInheritedSeedMarker reports whether a fresh fork child must append its
// tagged inherited marker: the header is seeded and the event at the
// inherited cut is not `session/end-seed {inherited: true}`.
func NeedsInheritedSeedMarker(header SessionHeader, events []SessionEvent, inheritedEventCount SessionLogOffset) bool {
	return header.IsSeeded && !isInheritedSeedMarker(events, int(inheritedEventCount))
}

// checkSessionLog validates a header, seed and inherited cut in Session
// construction order. A nil seed means no seed.
func checkSessionLog(
	id SessionID,
	header *SessionHeader,
	seed []SessionEvent,
	inheritedEventCount *SessionLogOffset,
	mode SessionSeedMode,
	log *[]SessionEvent,
	surface *SurfaceManager,
) (SessionHeader, SessionLogOffset, error) {
	var restored *SessionHeader
	if mode != SeedSnapshot {
		if header == nil {
			return SessionHeader{}, 0, errors.New("session header is not a plain JSON record")
		}
		h, err := validateHeader(id, *header)
		if err != nil {
			return SessionHeader{}, 0, err
		}
		restored = &h
	}
	if seed != nil {
		if err := acceptSeedEvents(seed, mode, log, surface); err != nil {
			return SessionHeader{}, 0, err
		}
	}
	checked := SessionHeader{}
	if restored != nil {
		checked = *restored
	} else {
		h, err := snapshotSessionHeader(id, header)
		if err != nil {
			return SessionHeader{}, 0, err
		}
		checked = h
	}
	count, err := validateInheritedCut(checked, seed != nil, inheritedEventCount, *log, mode)
	if err != nil {
		return SessionHeader{}, 0, err
	}
	return checked, count, nil
}

// ValidateSessionLogOptions are the optional inputs of ValidateSessionLog.
type ValidateSessionLogOptions struct {
	// HasEvents distinguishes an empty seed from no seed when Events is empty.
	HasEvents bool
	// InheritedEventCount is required when the header is seeded (nil = omitted).
	InheritedEventCount *SessionLogOffset
	// EventState selects restore validation ("" = snapshot, like Session.Create).
	EventState SessionSeedEventState
	// Projections are message interpreters for plugin-owned events.
	Projections []*SessionMessageProjection
}

// ValidateSessionLog validates a header and event log with every check that
// constructing a Session performs, in the same order and with the same
// errors, without constructing one. Embedded Assistant streams are not
// replayed.
func ValidateSessionLog(header SessionHeader, events []SessionEvent, options ValidateSessionLogOptions) error {
	mode := SeedSnapshot
	if options.EventState != "" {
		mode = SessionSeedMode(options.EventState)
	}
	if events == nil && options.HasEvents {
		events = []SessionEvent{}
	}
	log := []SessionEvent{}
	surface := NewSurfaceManager(func() []SessionEvent { return log }, 0, staticProjections(options.Projections))
	_, _, err := checkSessionLog(header.ID, &header, events, options.InheritedEventCount, mode, &log, surface)
	return err
}

// ValidateSessionLogValues validates a stored header record and event
// envelopes (decoded JSON) the way DSH validateSessionLog does for plain JS
// values: the header id is the Session identity.
func ValidateSessionLogValues(header sf.Value, events []sf.Value, inheritedEventCount *SessionLogOffset, eventState SessionSeedEventState, projections []*SessionMessageProjection) error {
	id, _ := isString(get(header, "id"))
	mode := SeedSnapshot
	if eventState != "" {
		mode = SessionSeedMode(eventState)
	}
	var restored SessionHeader
	var err error
	if mode != SeedSnapshot {
		if restored, err = validateSessionHeaderValue(SessionID(id), header); err != nil {
			return err
		}
	}
	log := []SessionEvent{}
	surface := NewSurfaceManager(func() []SessionEvent { return log }, 0, staticProjections(projections))
	if events != nil {
		for index, value := range events {
			event, err := decodeEnvelope(value, seedEnvelopeError(index), "")
			if err != nil {
				return err
			}
			if err := assertSessionEventEnvelope(event, index); err != nil {
				return err
			}
			if int(event.Seq) != index {
				return fmt.Errorf("seed event at index %d has seq %d (expected %d); seed must be contiguous from 0", index, event.Seq, index)
			}
			if err := replaySurfaceEvent(event, index, surface); err != nil {
				return err
			}
			log = append(log, event)
		}
	}
	if mode == SeedSnapshot {
		if restored, err = validateSessionHeaderValue(SessionID(id), header); err != nil {
			return err
		}
	}
	_, err = validateInheritedCut(restored, events != nil, inheritedEventCount, log, mode)
	return err
}

func staticProjections(projections []*SessionMessageProjection) func() []*SessionMessageProjection {
	return func() []*SessionMessageProjection { return projections }
}

// BuildSessionHeader builds the header of a new Session: the current format
// version, createdAt (now when omitted), isSeeded and the other supplied
// fields. The result is not validated; Session construction validates it.
func BuildSessionHeader(id SessionID, meta *SessionHeaderMeta) SessionHeader {
	header := SessionHeader{Version: SessionFormatVersion, ID: id, CreatedAt: time.Now().UnixMilli()}
	if meta == nil {
		return header
	}
	if meta.CreatedAt != nil {
		header.CreatedAt = *meta.CreatedAt
	}
	header.Cwd = meta.Cwd
	header.ParentSession = meta.ParentSession
	header.IsSeeded = meta.IsSeeded
	header.Origin = meta.Origin
	if meta.DelegationDepth != nil {
		d := *meta.DelegationDepth
		header.DelegationDepth = &d
	}
	header.AgentPreset = meta.AgentPreset
	return header
}
