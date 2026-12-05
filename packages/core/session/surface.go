// Port of DSH packages/core/session/src/surface.ts.
//
// Surface layer on top of the session event log: an ordered view of events
// that produce LLM messages. The append-only log remains the source of truth.

package session

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
)

// SessionMessageProjectionContext is the readonly history immediately before
// a message-projection event.
type SessionMessageProjectionContext struct {
	// Nodes are the current message-producing event sequences in model-visible order.
	Nodes []SessionSeq
	// Events is the contiguous event window; entries at or beyond the
	// candidate seq are not committed inputs.
	Events []SessionEvent
	// BaseSeq is the absolute sequence of the window's first event.
	BaseSeq SessionLogOffset
	// Messages are previously projected messages keyed by original sequence.
	Messages map[SessionSeq]llm.Message
}

// SessionMessageProjection is the pure interpretation of one plugin-owned
// event that changes existing message content. Definitions are identified by
// pointer: register and remove the same *SessionMessageProjection.
type SessionMessageProjection struct {
	// Type is the event interpreted by this definition.
	Type string
	// Project validates the complete durable decision before returning any
	// updates, preserving message identities. It returns changed current
	// messages keyed by their original sequences.
	Project func(event SessionEvent, context SessionMessageProjectionContext) (map[SessionSeq]llm.Message, error)
}

var surfaceEventTypes = map[string]bool{
	EventSystemMessage:    true,
	EventDeveloperMessage: true,
	EventUserMessage:      true,
	EventAssistantMessage: true,
	EventToolResult:       true,
}

// IsSurfaceEligibleType reports whether an event type can join the
// model-visible surface.
func IsSurfaceEligibleType(eventType string) bool { return surfaceEventTypes[eventType] }

// IsSurfaceEvent reports whether both the type and marker identify a surface event.
func IsSurfaceEvent(event SessionEvent) bool {
	return surfaceEventTypes[event.Type] && !sf.IsUndefined(event.surfaceOpValue())
}

// IsAppendSurfaceEvent reports an append-origin surface event: one that
// entered the surface at its own log position and was never a replacement
// copy (the durable source material of a human transcript).
func IsAppendSurfaceEvent(event SessionEvent) bool {
	return IsSurfaceEvent(event) && event.surfaceOpValue() == "append"
}

// IsReplacementSurfaceEvent reports a surface replacement: a node that
// shadowed an existing surface range instead of appending to the tail.
func IsReplacementSurfaceEvent(event SessionEvent) bool {
	return IsSurfaceEvent(event) && event.surfaceOpValue() != "append"
}

// surfaceOpValue returns the surfaceOp member as a JSON value (Undefined when absent).
func (e SessionEvent) surfaceOpValue() sf.Value {
	if e.raw != nil {
		return e.raw.At("surfaceOp")
	}
	if e.SurfaceOp == nil {
		return sf.Undefined
	}
	return e.SurfaceOp.Value()
}

// sourceEventSeqsValue returns the sourceEventSeqs member as a JSON value.
func (e SessionEvent) sourceEventSeqsValue() sf.Value {
	if e.raw != nil {
		return e.raw.At("sourceEventSeqs")
	}
	if e.SourceEventSeqs == nil {
		return sf.Undefined
	}
	return seqValues(e.SourceEventSeqs)
}

// messageValue returns the message member of a message event payload.
func messageValue(event SessionEvent) sf.Value {
	if event.Type == EventUserMessage {
		return event.Data
	}
	return get(event.Data, "message")
}

func decodeMessage(v sf.Value) (llm.Message, error) {
	raw, err := sf.MarshalJS(v)
	if err != nil {
		return llm.Message{}, err
	}
	var m llm.Message
	err = jsonUnmarshal(raw, &m)
	return m, err
}

// DeriveEventMessage projects a single event into the LLM message it derives
// to, or nil when it produces none — a non-surface event or an empty-content
// system, developer, or assistant message. projectedMessages (from FoldSurface
// over the same prefix) takes precedence over the event's own content.
func DeriveEventMessage(event SessionEvent, projectedMessages map[SessionSeq]llm.Message) *llm.Message {
	if projected, ok := projectedMessages[event.Seq]; ok {
		return &projected
	}
	switch event.Type {
	case EventUserMessage, EventToolResult:
	case EventSystemMessage, EventDeveloperMessage, EventAssistantMessage:
		content, _ := isArray(get(messageValue(event), "content"))
		if len(content) == 0 {
			return nil
		}
	default:
		return nil
	}
	message, err := decodeMessage(messageValue(event))
	if err != nil {
		return nil
	}
	return &message
}

// ValidateSessionEventData rejects noncanonical request-header fields,
// developer roles/content, and contradictory tool failure metadata. It does
// not validate complete event payloads or embedded provider streams.
func ValidateSessionEventData(eventType string, data sf.Value, subject string) error {
	if dataRecord, ok := record(data); ok && surfaceEventTypes[eventType] {
		message := sf.Value(dataRecord)
		if eventType != EventUserMessage {
			message = dataRecord.At("message")
		}
		if messageRecord, ok := record(message); ok {
			role := messageRecord.At("role")
			if (eventType == EventDeveloperMessage) != (role == "developer") {
				return fmt.Errorf("%s developer/message and developer role must occur together", subject)
			}
			content, contentIsArray := isArray(messageRecord.At("content"))
			if role != "developer" && contentIsArray {
				for _, block := range content {
					t := get(block, "type")
					if _, isRec := record(block); isRec && (t == "tool-addition" || t == "tool-removal") {
						return fmt.Errorf("%s tool-change blocks require developer role", subject)
					}
				}
			}
			if eventType == EventDeveloperMessage && contentIsArray {
				hasAdditions := false
				for _, block := range content {
					blockRecord, isRec := record(block)
					t := get(block, "type")
					if !isRec || (t != "tool-addition" && t != "tool-removal") {
						continue
					}
					if name, ok := isString(blockRecord.At("toolName")); !ok || name == "" {
						return fmt.Errorf("%s %v requires a nonempty toolName", subject, t)
					}
					if t == "tool-addition" {
						hasAdditions = true
						if blockRecord.Has("tool") {
							return fmt.Errorf("%s tool-addition must omit inline tool definitions", subject)
						}
					}
				}
				invalid := dataRecord.Has("headerSeq")
				if hasAdditions {
					invalid = !isEventSeq(dataRecord.At("headerSeq"))
				}
				if invalid {
					return fmt.Errorf("%s requires headerSeq exactly when tool additions are present", subject)
				}
			}
		}
	}
	switch eventType {
	case EventRequestHeader:
		dataRecord, ok := record(data)
		if !ok {
			return fmt.Errorf("%s data must be an object", subject)
		}
		header, ok := record(dataRecord.At("header"))
		if !ok {
			return fmt.Errorf("%s header must be an object", subject)
		}
		if header.Has("system") {
			return fmt.Errorf("%s must omit header.system; use system/message", subject)
		}
		if tools, ok := isArray(header.At("tools")); ok && len(tools) == 0 {
			return fmt.Errorf("%s must omit empty tools", subject)
		}
		if defaults, ok := record(header.At("adapterDefaults")); ok && defaults.Len() == 0 {
			return fmt.Errorf("%s must omit empty adapterDefaults", subject)
		}
	case EventToolResult:
		dataRecord, ok := record(data)
		if !ok {
			return fmt.Errorf("%s data must be an object", subject)
		}
		if sf.IsUndefined(dataRecord.At("error")) {
			return nil
		}
		if get(dataRecord.At("message"), "isError") != true {
			return fmt.Errorf("%s error requires message.isError === true", subject)
		}
	}
	return nil
}

// SurfaceFoldReplacement is one replacement operation observed while folding
// a session surface.
type SurfaceFoldReplacement struct {
	// Seq of the event that replaced the prior surface range.
	Seq SessionSeq
	// Start and End are the declared inclusive replaced range.
	Start SessionSeq
	End   SessionSeq
	// ShadowedSeqs are the actual surface entries removed, in surface order.
	ShadowedSeqs []SessionSeq
}

// SurfaceFoldResult is the complete result of replaying the surface
// operations in a session log.
type SurfaceFoldResult struct {
	Nodes             []SessionSeq
	Replacements      []SurfaceFoldReplacement
	ProjectedMessages map[SessionSeq]llm.Message
}

// SystemSurfaceNode is one system node on the current surface, including an
// empty head.
type SystemSurfaceNode struct {
	Seq SessionSeq
	// IsEmpty reports whether the logged content array has no blocks.
	IsEmpty bool
}

// SessionSurface is the readonly live projection of the message-producing
// session events.
type SessionSurface interface {
	// Nodes returns the current surface event sequences in model-visible order.
	Nodes() []SessionSeq
	// SystemNodes returns the current system nodes in surface order.
	SystemNodes() []SystemSurfaceNode
	// ReplaceGeneration is the monotonic count of committed positional replacements.
	ReplaceGeneration() int
	// ContentGeneration is the monotonic count of committed replacements and
	// plugin-owned message changes.
	ContentGeneration() int
}

type surfaceFoldState struct {
	nodes             []SessionSeq
	replaceGeneration int
	contentGeneration int
	projectedMessages map[SessionSeq]llm.Message
	projections       []*SessionMessageProjection
}

func newFoldState() *surfaceFoldState {
	return &surfaceFoldState{nodes: []SessionSeq{}, projectedMessages: map[SessionSeq]llm.Message{}}
}

func (s *surfaceFoldState) clone() *surfaceFoldState {
	out := &surfaceFoldState{
		nodes:             slices.Clone(s.nodes),
		replaceGeneration: s.replaceGeneration,
		contentGeneration: s.contentGeneration,
		projectedMessages: make(map[SessionSeq]llm.Message, len(s.projectedMessages)),
		projections:       slices.Clone(s.projections),
	}
	for k, v := range s.projectedMessages {
		out.projectedMessages[k] = v
	}
	return out
}

type planKind int

const (
	planAppend planKind = iota + 1
	planReplace
	planProject
)

type surfacePlan struct {
	kind       planKind
	seq        SessionSeq
	start, end SessionSeq
	startIdx   int
	endIdx     int
	shadowed   []SessionSeq
	projection *SessionMessageProjection
	messages   map[SessionSeq]llm.Message
}

func isReplaceOp(op *sf.Object) bool {
	return op.Len() == 3 && op.Has("op") && op.Has("startSeq") && op.Has("endSeq") &&
		op.At("op") == "replace" && isEventSeq(op.At("startSeq")) && isEventSeq(op.At("endSeq"))
}

// surfaceOpOf validates event-local surface eligibility and returns its
// operation (nil for none).
func surfaceOpOf(event SessionEvent) (*SurfaceOp, error) {
	rawOp := event.surfaceOpValue()
	if !IsSurfaceEligibleType(event.Type) {
		if !KnownSessionEventTypes[event.Type] && event.Ignorable {
			return nil, nil
		}
		if !sf.IsUndefined(rawOp) {
			return nil, fmt.Errorf("session event %q is not surface-eligible and cannot carry surfaceOp", event.Type)
		}
		if !sf.IsUndefined(event.sourceEventSeqsValue()) {
			return nil, fmt.Errorf("session event %q is not surface-eligible and cannot carry sourceEventSeqs", event.Type)
		}
		return nil, nil
	}
	if sf.IsUndefined(rawOp) {
		return nil, fmt.Errorf("session event %q is surface-eligible and requires a surfaceOp marker", event.Type)
	}
	if rawOp == "append" {
		return &SurfaceOp{}, nil
	}
	op, ok := record(rawOp)
	if !ok {
		return nil, fmt.Errorf("session event %q carries an invalid surfaceOp", event.Type)
	}
	if !isReplaceOp(op) {
		return nil, fmt.Errorf("session event %q carries an invalid replace surfaceOp", event.Type)
	}
	start, _ := sf.AsNumber(op.At("startSeq"))
	end, _ := sf.AsNumber(op.At("endSeq"))
	result := ReplaceOp(SessionSeq(start), SessionSeq(end))
	return &result, nil
}

// assertSourceEventReferences validates cited source-event seqs against prior
// log entries and the replacement range.
func assertSourceEventReferences(event SessionEvent, shadowed []SessionSeq) error {
	raw := event.sourceEventSeqsValue()
	if event.Type == EventAssistantMessage && !sf.IsUndefined(raw) {
		return errors.New("assistant/message embeds its source stream and cannot carry sourceEventSeqs")
	}
	sources := map[SessionSeq]bool{}
	if !sf.IsUndefined(raw) {
		list, ok := isArray(raw)
		if !ok {
			return fmt.Errorf("sourceEventSeqs on event at seq %d must be an array when present", event.Seq)
		}
		if len(list) == 0 {
			return errors.New("sourceEventSeqs must not be empty")
		}
		nonEarlier := -1
		for _, source := range list {
			if !isEventSeq(source) {
				return fmt.Errorf("session event %q sourceEventSeqs must densely contain non-negative safe integers", event.Type)
			}
			n, _ := sf.AsNumber(source)
			seq := SessionSeq(n)
			sources[seq] = true
			if nonEarlier < 0 && seq >= event.Seq {
				nonEarlier = int(seq)
			}
		}
		if len(sources) != len(list) {
			return errors.New("sourceEventSeqs must not contain duplicates")
		}
		if nonEarlier >= 0 {
			return fmt.Errorf("sourceEventSeqs must reference earlier events: %d >= current seq %d", nonEarlier, event.Seq)
		}
	}
	var missing []string
	for _, seq := range shadowed {
		if !sources[seq] {
			missing = append(missing, fmt.Sprint(seq))
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("surface replace: sourceEventSeqs must include every shadowed surface node; missing %s", strings.Join(missing, ", "))
	}
	return nil
}

type eventReader func(seq int) (SessionEvent, bool)

// assertDeveloperHeader resolves tool additions against their immutable
// historical request header.
func assertDeveloperHeader(event SessionEvent, read eventReader) error {
	if event.Type != EventDeveloperMessage {
		return nil
	}
	if err := ValidateSessionEventData(event.Type, event.Data, fmt.Sprintf("developer/message at seq %d", event.Seq)); err != nil {
		return err
	}
	headerSeqValue := get(event.Data, "headerSeq")
	if sf.IsUndefined(headerSeqValue) {
		return nil
	}
	n, _ := sf.AsNumber(headerSeqValue)
	headerSeq := int(n)
	headerEvent, ok := read(headerSeq)
	if headerSeq >= int(event.Seq) || !ok || headerEvent.Type != EventRequestHeader {
		return errors.New("developer/message headerSeq must reference an earlier request/header")
	}
	content, _ := isArray(get(get(event.Data, "message"), "content"))
	tools, _ := isArray(get(get(headerEvent.Data, "header"), "tools"))
	for _, block := range content {
		if get(block, "type") != "tool-addition" {
			continue
		}
		toolName := get(block, "toolName")
		var definitions []sf.Value
		for _, tool := range tools {
			if get(tool, "name") == toolName {
				definitions = append(definitions, tool)
			}
		}
		if len(definitions) != 1 {
			return fmt.Errorf("developer/message tool-addition %q must name exactly one tool in headerSeq %d", toolName, headerSeq)
		}
		definition := definitions[0]
		_, descriptionOK := isString(get(definition, "description"))
		_, parametersOK := record(get(definition, "parameters"))
		if !descriptionOK || !parametersOK {
			return fmt.Errorf("developer/message tool-addition %q requires a complete tool definition in headerSeq %d", toolName, headerSeq)
		}
		if has(definition, "deferLoading") && get(definition, "deferLoading") != true {
			return errors.New("developer/message referenced tool deferLoading must be true when present")
		}
	}
	return nil
}

// ValidateSurfaceMetadata validates one event's surface metadata without
// checking membership in a log or surface. It returns the validated
// operation, or nil for a log-only or unknown ignorable event.
func ValidateSurfaceMetadata(event SessionEvent) (*SurfaceOp, error) {
	op, err := surfaceOpOf(event)
	if err != nil {
		return nil, err
	}
	if op != nil && op.Replace && (op.StartSeq >= event.Seq || op.EndSeq >= event.Seq) {
		return nil, fmt.Errorf("surface replace at seq %d: startSeq and endSeq must reference earlier events", event.Seq)
	}
	if op != nil {
		if err := assertSourceEventReferences(event, nil); err != nil {
			return nil, err
		}
	}
	return op, nil
}

func replacementRange(state *surfaceFoldState, op SurfaceOp) (startIdx, endIdx int, shadowed []SessionSeq, err error) {
	startIdx = slices.Index(state.nodes, op.StartSeq)
	if startIdx == -1 {
		return 0, 0, nil, fmt.Errorf("surface replace: start seq %d not found in surface", op.StartSeq)
	}
	endIdx = slices.Index(state.nodes, op.EndSeq)
	if endIdx == -1 {
		return 0, 0, nil, fmt.Errorf("surface replace: end seq %d not found in surface", op.EndSeq)
	}
	if startIdx > endIdx {
		return 0, 0, nil, fmt.Errorf("surface replace: start seq %d (index %d) is after end seq %d (index %d)", op.StartSeq, startIdx, op.EndSeq, endIdx)
	}
	return startIdx, endIdx, slices.Clone(state.nodes[startIdx : endIdx+1]), nil
}

// withNullContent returns the tool-result payload with message.content set
// to null, for the content-only rewrite comparison.
func withNullContent(data sf.Value) sf.Value {
	dataRecord, ok := record(data)
	if !ok {
		return data
	}
	out := dataRecord.Clone()
	message := sf.NewObject()
	if m, ok := record(dataRecord.At("message")); ok {
		message = m.Clone()
	}
	message.Set("content", nil)
	out.Set("message", message)
	return out
}

func assertToolResultRewrite(event SessionEvent, shadowed []SessionSeq, read eventReader) error {
	if event.Type != EventToolResult {
		return nil
	}
	if len(shadowed) != 1 {
		return errors.New("tool/result surface replacement must rewrite exactly one current node")
	}
	for _, originalSeq := range shadowed {
		original, ok := read(int(originalSeq))
		if !ok || original.Type != EventToolResult {
			return errors.New("tool/result surface replacement must target a current tool/result")
		}
		if !sf.DeepEqual(withNullContent(original.Data), withNullContent(event.Data)) {
			return errors.New("tool/result surface replacement may change only content")
		}
	}
	return nil
}

func assertSystemHeadRewrite(event SessionEvent, state *surfaceFoldState, startIdx int, shadowed []SessionSeq, read eventReader) error {
	if startIdx != 0 {
		return nil
	}
	head, ok := read(int(state.nodes[0]))
	if !ok || head.Type != EventSystemMessage {
		return nil
	}
	if event.Type != EventSystemMessage || len(shadowed) != 1 {
		return errors.New("surface replace: node 0 holds the system prompt and may be rewritten only by a system/message over exactly that node")
	}
	return nil
}

func findProjection(projections []*SessionMessageProjection, eventType string) *SessionMessageProjection {
	for _, p := range projections {
		if p.Type == eventType {
			return p
		}
	}
	return nil
}

// planSurfaceEvent validates one event at its replay boundary and prepares
// its atomic fold transition (nil for no transition).
func planSurfaceEvent(
	state *surfaceFoldState,
	event SessionEvent,
	expectedSeq SessionSeq,
	events []SessionEvent,
	baseSeq SessionLogOffset,
	projections []*SessionMessageProjection,
	candidates []SessionEvent,
) (*surfacePlan, error) {
	if event.Seq != expectedSeq {
		return nil, fmt.Errorf("session event seq %d is not contiguous; expected %d", event.Seq, expectedSeq)
	}
	surfaceOp, err := ValidateSurfaceMetadata(event)
	if err != nil {
		return nil, err
	}
	read := func(seq int) (SessionEvent, bool) {
		index := seq - int(baseSeq)
		if index < 0 {
			return SessionEvent{}, false
		}
		if index < len(events) {
			return events[index], true
		}
		index -= len(events)
		if index < len(candidates) {
			return candidates[index], true
		}
		return SessionEvent{}, false
	}
	if err := assertDeveloperHeader(event, read); err != nil {
		return nil, err
	}
	if projection := findProjection(projections, event.Type); projection != nil {
		window := events
		if candidates != nil {
			window = append(slices.Clone(events), candidates...)
		}
		messages, err := projection.Project(event, SessionMessageProjectionContext{
			Nodes:    state.nodes,
			Events:   window,
			BaseSeq:  baseSeq,
			Messages: state.projectedMessages,
		})
		if err != nil {
			return nil, err
		}
		return &surfacePlan{kind: planProject, projection: projection, messages: messages}, nil
	}
	if MessageProjectionEventTypes[event.Type] {
		return nil, fmt.Errorf("session event %q requires a message projection; load its owning plugin or supply its projection definition", event.Type)
	}
	if surfaceOp == nil {
		return nil, nil
	}
	if !surfaceOp.Replace {
		return &surfacePlan{kind: planAppend, seq: event.Seq}, nil
	}
	startIdx, endIdx, shadowed, err := replacementRange(state, *surfaceOp)
	if err != nil {
		return nil, err
	}
	if err := assertSourceEventReferences(event, shadowed); err != nil {
		return nil, err
	}
	if err := assertToolResultRewrite(event, shadowed, read); err != nil {
		return nil, err
	}
	if err := assertSystemHeadRewrite(event, state, startIdx, shadowed, read); err != nil {
		return nil, err
	}
	return &surfacePlan{
		kind: planReplace, seq: event.Seq, start: surfaceOp.StartSeq, end: surfaceOp.EndSeq,
		startIdx: startIdx, endIdx: endIdx, shadowed: shadowed,
	}, nil
}

// applySurfacePlan commits one previously validated surface transition and
// returns replacement metadata only when one occurred.
func applySurfacePlan(state *surfaceFoldState, plan *surfacePlan) *SurfaceFoldReplacement {
	if plan == nil {
		return nil
	}
	switch plan.kind {
	case planAppend:
		state.nodes = append(state.nodes, plan.seq)
	case planReplace:
		state.nodes = slices.Replace(state.nodes, plan.startIdx, plan.endIdx+1, plan.seq)
		state.replaceGeneration++
		state.contentGeneration++
		return &SurfaceFoldReplacement{Seq: plan.seq, Start: plan.start, End: plan.end, ShadowedSeqs: plan.shadowed}
	case planProject:
		for seq, message := range plan.messages {
			state.projectedMessages[seq] = message
		}
		if !slices.Contains(state.projections, plan.projection) {
			state.projections = append(state.projections, plan.projection)
		}
		state.contentGeneration++
	}
	return nil
}

// FoldSurface replays a complete session log through the canonical surface
// fold. Required projection definitions must be supplied.
func FoldSurface(events []SessionEvent, projections []*SessionMessageProjection) (SurfaceFoldResult, error) {
	state := newFoldState()
	replacements := []SurfaceFoldReplacement{}
	for index, event := range events {
		plan, err := planSurfaceEvent(state, event, SessionSeq(index), events, 0, projections, nil)
		if err != nil {
			return SurfaceFoldResult{}, err
		}
		if replacement := applySurfacePlan(state, plan); replacement != nil {
			replacements = append(replacements, *replacement)
		}
	}
	projected := make(map[SessionSeq]llm.Message, len(state.projectedMessages))
	for k, v := range state.projectedMessages {
		projected[k] = v
	}
	return SurfaceFoldResult{Nodes: slices.Clone(state.nodes), Replacements: replacements, ProjectedMessages: projected}, nil
}

type pendingPlan struct {
	expectedSeq SessionSeq
	plan        *surfacePlan
	valid       bool
}

// SurfaceManager is the incremental ordered surface view and append-boundary
// validator over a contiguous log (or loaded event window). It is not
// goroutine-safe; Session serializes access.
type SurfaceManager struct {
	state            *surfaceFoldState
	lastProcessedSeq SessionSeqCursor
	pending          pendingPlan
	log              func() []SessionEvent
	baseSeq          SessionLogOffset
	projections      func() []*SessionMessageProjection
}

// NewSurfaceManager creates a surface over log (read through the accessor on
// each use), whose first event has absolute sequence baseSeq. projections
// returns the live borrowed definitions; removing a used definition
// invalidates further reads.
func NewSurfaceManager(log func() []SessionEvent, baseSeq SessionLogOffset, projections func() []*SessionMessageProjection) *SurfaceManager {
	if projections == nil {
		projections = func() []*SessionMessageProjection { return nil }
	}
	last := -1
	if baseSeq != 0 {
		last = int(baseSeq) - 1
	}
	return &SurfaceManager{state: newFoldState(), lastProcessedSeq: last, log: log, baseSeq: baseSeq, projections: projections}
}

func (m *SurfaceManager) tail() int { return int(m.baseSeq) + len(m.log()) - 1 }

func (m *SurfaceManager) catchUp() error {
	if err := m.assertProjections(); err != nil {
		return err
	}
	if m.lastProcessedSeq < m.tail() {
		return m.processDelta()
	}
	return nil
}

// ValidateNext validates the next candidate without mutating the committed surface.
func (m *SurfaceManager) ValidateNext(event SessionEvent) error {
	if err := m.catchUp(); err != nil {
		return err
	}
	log := m.log()
	expected := SessionSeq(int(m.baseSeq) + len(log))
	plan, err := planSurfaceEvent(m.state, event, expected, log, m.baseSeq, m.projections(), nil)
	if err != nil {
		return err
	}
	m.pending = pendingPlan{expectedSeq: expected, plan: plan, valid: true}
	return nil
}

// PrepareBatch validates consecutive candidates against an isolated surface
// fold and returns a callback adopting the validated fold after all
// candidates enter the log.
func (m *SurfaceManager) PrepareBatch(events []SessionEvent) (func(), error) {
	if err := m.catchUp(); err != nil {
		return nil, err
	}
	log := m.log()
	projections := m.projections()
	last := int(m.baseSeq) + len(log) + len(events) - 1
	simple := true
	for _, event := range events {
		if (event.SurfaceOp != nil && event.SurfaceOp.Replace) || findProjection(projections, event.Type) != nil {
			simple = false
			break
		}
	}
	state := m.state
	if !simple {
		state = m.state.clone()
	}
	plans := make([]*surfacePlan, len(events))
	for index, event := range events {
		plan, err := planSurfaceEvent(state, event, SessionSeq(int(m.baseSeq)+len(log)+index), log, m.baseSeq, projections, events)
		if err != nil {
			return nil, err
		}
		if !simple {
			applySurfacePlan(state, plan)
		}
		plans[index] = plan
	}
	return func() {
		for _, plan := range plans {
			applySurfacePlan(m.state, plan)
		}
		m.lastProcessedSeq = last
		m.pending = pendingPlan{}
	}, nil
}

// ResetPending discards a validated-but-not-committed candidate plan, so a
// refused append (a pre-commit veto) leaves no stale plan behind.
func (m *SurfaceManager) ResetPending() { m.pending = pendingPlan{} }

// ReplaceGeneration is the monotonic count of folded positional replacements.
func (m *SurfaceManager) ReplaceGeneration() int {
	m.mustCatchUp()
	return m.state.replaceGeneration
}

// ContentGeneration is the monotonic count of committed changes to existing
// model-visible content.
func (m *SurfaceManager) ContentGeneration() int {
	m.mustCatchUp()
	return m.state.contentGeneration
}

// DeriveEventMessage projects one message with every committed message
// projection applied.
func (m *SurfaceManager) DeriveEventMessage(event SessionEvent) (*llm.Message, error) {
	if err := m.catchUp(); err != nil {
		return nil, err
	}
	return DeriveEventMessage(event, m.state.projectedMessages), nil
}

// Nodes returns the surface event sequences in model-visible order.
func (m *SurfaceManager) Nodes() []SessionSeq {
	m.mustCatchUp()
	return slices.Clone(m.state.nodes)
}

// SystemNodes returns system nodes in surface order, including nodes whose
// content array is empty.
func (m *SurfaceManager) SystemNodes() []SystemSurfaceNode {
	nodes := m.Nodes()
	log := m.log()
	systems := []SystemSurfaceNode{}
	for _, seq := range nodes {
		index := int(seq) - int(m.baseSeq)
		if index < 0 || index >= len(log) || log[index].Type != EventSystemMessage {
			continue
		}
		content, _ := isArray(get(get(log[index].Data, "message"), "content"))
		systems = append(systems, SystemSurfaceNode{Seq: seq, IsEmpty: len(content) == 0})
	}
	return systems
}

// mustCatchUp mirrors DSH getters, which throw when a used projection was
// removed; Go getters panic with the same error.
func (m *SurfaceManager) mustCatchUp() {
	if err := m.catchUp(); err != nil {
		panic(err)
	}
}

func (m *SurfaceManager) processDelta() error {
	log := m.log()
	tail := int(m.baseSeq) + len(log) - 1
	for seq := m.lastProcessedSeq + 1; seq <= tail; seq++ {
		event := log[seq-int(m.baseSeq)]
		pending := m.pending
		if pending.valid && int(pending.expectedSeq) == seq {
			applySurfacePlan(m.state, pending.plan)
		} else {
			plan, err := planSurfaceEvent(m.state, event, SessionSeq(seq), log, m.baseSeq, m.projections(), nil)
			if err != nil {
				return err
			}
			applySurfacePlan(m.state, plan)
		}
		if pending.valid && int(pending.expectedSeq) <= seq {
			m.pending = pendingPlan{}
		}
		m.lastProcessedSeq = seq
	}
	return nil
}

func (m *SurfaceManager) assertProjections() error {
	required := m.state.projections
	if m.pending.valid && m.pending.plan != nil && m.pending.plan.kind == planProject &&
		int(m.pending.expectedSeq)-int(m.baseSeq) < len(m.log()) {
		required = append(slices.Clone(required), m.pending.plan.projection)
	}
	live := m.projections()
	for _, projection := range required {
		if !slices.Contains(live, projection) {
			return fmt.Errorf("session message projection %q was removed or replaced; restore the session with its owning plugin", projection.Type)
		}
	}
	return nil
}
