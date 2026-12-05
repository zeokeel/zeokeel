// Port of DSH packages/llm/llm/src/assistant-stream.ts.
//
// Lossless compact representation of one model-stream attempt, plus
// record-level readers that answer common consumer questions without
// materializing members. Readers trust the record; ExpandAssistantStream
// (and ParseAssistantStream for raw JSON) is the validating path for records
// read at a durable boundary.

package llm

import (
	"encoding/json"
	"fmt"
	"strings"
)

// TimedStreamChunk is one model chunk paired with its Session timestamp.
type TimedStreamChunk struct {
	Time  int64       `json:"time"`
	Chunk StreamChunk `json:"chunk"`
}

// Assistant stream record types.
const (
	RecordTextChunks      = "text-chunks"
	RecordReasoningChunks = "reasoning-chunks"
	RecordToolCallChunks  = "tool-call-chunks"
	RecordChunk           = "chunk"
)

// AssistantStreamRecord is one lossless compact record embedded in durable
// Assistant attempt events, tagged by Type:
//
//   - text-chunks / reasoning-chunks: Time0, Index, Dt, Texts
//   - tool-call-chunks: Time0, Index, Dt, ID, Name (nil = absent), Args
//   - chunk: Time, Chunk
type AssistantStreamRecord struct {
	Type  string
	Time0 int64
	Index int
	Dt    []int64
	Texts []string
	ID    ToolCallID
	Name  *string
	Args  []string
	Time  int64
	Chunk *StreamChunk
}

// IsRun reports whether the record is a packed delta run (not a raw chunk).
func (r AssistantStreamRecord) IsRun() bool { return r.Type != RecordChunk }

// MarshalJSON writes the record with DSH's field order.
func (r AssistantStreamRecord) MarshalJSON() ([]byte, error) {
	w := newObjectWriter()
	w.field("type", r.Type)
	dt := r.Dt
	if dt == nil {
		dt = []int64{}
	}
	switch r.Type {
	case RecordTextChunks, RecordReasoningChunks:
		w.field("time0", r.Time0)
		w.field("index", r.Index)
		w.field("dt", dt)
		w.field("texts", r.Texts)
	case RecordToolCallChunks:
		w.field("time0", r.Time0)
		w.field("index", r.Index)
		w.field("dt", dt)
		w.field("id", r.ID)
		if r.Name != nil {
			w.field("name", *r.Name)
		}
		w.field("args", r.Args)
	case RecordChunk:
		w.field("time", r.Time)
		w.field("chunk", r.Chunk)
	default:
		return nil, fmt.Errorf("Unsupported Assistant stream record %s", mustJSON(r.Type))
	}
	return w.bytes()
}

// UnmarshalJSON validates and reads one record (DSH validateRecord, including
// the exact-key checks), so json.Unmarshal of a durable stream is the
// validating path.
func (r *AssistantStreamRecord) UnmarshalJSON(data []byte) error {
	record, err := parseRecord(data)
	if err != nil {
		return err
	}
	*r = record
	return nil
}

// AssistantStreamTypeError mirrors the JavaScript TypeError dsh-llm throws.
type AssistantStreamTypeError struct{ Message string }

func (e *AssistantStreamTypeError) Error() string { return e.Message }

func typeErrorf(format string, args ...any) error {
	return &AssistantStreamTypeError{Message: fmt.Sprintf(format, args...)}
}

func isSafeInt(value int64) bool { return value >= -maxSafeInteger && value <= maxSafeInteger }

func safeTime(value int64) error {
	if !isSafeInt(value) {
		return typeErrorf("Assistant stream time must be a safe integer, got %d", value)
	}
	return nil
}

func safeIndex(value int, label string) error {
	if value < 0 || !isSafeInt(int64(value)) {
		return typeErrorf("%s index must be a non-negative safe integer", label)
	}
	return nil
}

func safeGap(previous, next int64) (int64, bool) {
	gap := next - previous
	return gap, isSafeInt(gap)
}

func cloneChunk(chunk StreamChunk) StreamChunk {
	if chunk.Name != nil {
		name := *chunk.Name
		chunk.Name = &name
	}
	if chunk.Block != nil {
		block := cloneContent([]ContentBlock{*chunk.Block})[0]
		chunk.Block = &block
	}
	if chunk.Usage != nil {
		usage := *chunk.Usage
		chunk.Usage = &usage
	}
	if chunk.Reason != nil {
		reason := *chunk.Reason
		if reason.Failure != nil {
			failure := cloneFailure(*reason.Failure)
			reason.Failure = &failure
		}
		reason.Raw = cloneRaw(reason.Raw)
		chunk.Reason = &reason
	}
	if chunk.ReplayState != nil {
		envelope := ReplayEnvelope{Response: cloneRaw(chunk.ReplayState.Response)}
		if chunk.ReplayState.Blocks != nil {
			envelope.Blocks = make([]json.RawMessage, len(chunk.ReplayState.Blocks))
			for i, entry := range chunk.ReplayState.Blocks {
				envelope.Blocks[i] = cloneRaw(entry)
			}
		}
		chunk.ReplayState = &envelope
	}
	return chunk
}

type mutableRecord struct {
	AssistantStreamRecord
	lastTime int64
}

// AssistantStreamAccumulator incrementally compacts one attempt without
// retaining a second raw-chunk list. Not safe for concurrent use.
type AssistantStreamAccumulator struct {
	records []*mutableRecord
}

// Push adds one timed chunk to the compact attempt stream and returns a
// detached copy for assembly and live publication.
func (a *AssistantStreamAccumulator) Push(value TimedStreamChunk) (TimedStreamChunk, error) {
	if err := safeTime(value.Time); err != nil {
		return TimedStreamChunk{}, err
	}
	chunk := cloneChunk(value.Chunk)
	timed := TimedStreamChunk{Time: value.Time, Chunk: chunk}
	time := value.Time
	var previous *mutableRecord
	if len(a.records) > 0 {
		previous = a.records[len(a.records)-1]
	}
	switch chunk.Type {
	case ChunkTextDelta, ChunkReasoningDelta:
		if err := safeIndex(chunk.Index, chunk.Type); err != nil {
			return TimedStreamChunk{}, err
		}
		typ := RecordTextChunks
		if chunk.Type == ChunkReasoningDelta {
			typ = RecordReasoningChunks
		}
		if previous != nil && previous.Type == typ && previous.Index == chunk.Index {
			if gap, ok := safeGap(previous.lastTime, time); ok {
				previous.Dt = append(previous.Dt, gap)
				previous.Texts = append(previous.Texts, chunk.Text)
				previous.lastTime = time
				return timed, nil
			}
		}
		a.records = append(a.records, &mutableRecord{AssistantStreamRecord{Type: typ, Time0: time, Index: chunk.Index, Dt: []int64{}, Texts: []string{chunk.Text}}, time})
		return timed, nil
	case ChunkToolCallDelta:
		if err := safeIndex(chunk.Index, chunk.Type); err != nil {
			return TimedStreamChunk{}, err
		}
		if chunk.ID == "" || (chunk.Name != nil && *chunk.Name == "") {
			raw := chunk
			a.records = append(a.records, &mutableRecord{AssistantStreamRecord{Type: RecordChunk, Time: time, Chunk: &raw}, 0})
			return timed, nil
		}
		if previous != nil && previous.Type == RecordToolCallChunks && previous.Index == chunk.Index &&
			previous.ID == chunk.ID && sameName(previous.Name, chunk.Name) {
			if gap, ok := safeGap(previous.lastTime, time); ok {
				previous.Dt = append(previous.Dt, gap)
				previous.Args = append(previous.Args, chunk.ArgumentsDelta)
				previous.lastTime = time
				return timed, nil
			}
		}
		a.records = append(a.records, &mutableRecord{AssistantStreamRecord{
			Type: RecordToolCallChunks, Time0: time, Index: chunk.Index, Dt: []int64{}, ID: chunk.ID,
			Name: chunk.Name, Args: []string{chunk.ArgumentsDelta},
		}, time})
		return timed, nil
	case ChunkBlockStart, ChunkBlockEnd, ChunkUsage, ChunkFinish:
		raw := chunk
		a.records = append(a.records, &mutableRecord{AssistantStreamRecord{Type: RecordChunk, Time: time, Chunk: &raw}, 0})
		return timed, nil
	}
	return TimedStreamChunk{}, fmt.Errorf("unreachable variant in AssistantStreamAccumulator.push: %s", mustJSON(chunk.Type))
}

func sameName(a, b *string) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

// Snapshot returns the current compact attempt stream, detached.
func (a *AssistantStreamAccumulator) Snapshot() []AssistantStreamRecord {
	out := make([]AssistantStreamRecord, len(a.records))
	for i, record := range a.records {
		out[i] = cloneRecord(record.AssistantStreamRecord)
	}
	return out
}

func cloneRecord(record AssistantStreamRecord) AssistantStreamRecord {
	if record.Dt != nil {
		record.Dt = append([]int64{}, record.Dt...)
	}
	if record.Texts != nil {
		record.Texts = append([]string{}, record.Texts...)
	}
	if record.Args != nil {
		record.Args = append([]string{}, record.Args...)
	}
	if record.Name != nil {
		name := *record.Name
		record.Name = &name
	}
	if record.Chunk != nil {
		chunk := cloneChunk(*record.Chunk)
		record.Chunk = &chunk
	}
	return record
}

// ExpandAssistantStream expands compact records into the exact timed chunk
// sequence, validating each record.
func ExpandAssistantStream(stream []AssistantStreamRecord) ([]TimedStreamChunk, error) {
	chunks := []TimedStreamChunk{}
	for _, record := range stream {
		if err := validateRecord(record); err != nil {
			return nil, err
		}
		if record.Type == RecordChunk {
			chunks = append(chunks, TimedStreamChunk{Time: record.Time, Chunk: cloneChunk(*record.Chunk)})
			continue
		}
		members := record.Texts
		if record.Type == RecordToolCallChunks {
			members = record.Args
		}
		time := record.Time0
		for index, member := range members {
			if index > 0 {
				time += record.Dt[index-1]
			}
			var chunk StreamChunk
			switch record.Type {
			case RecordTextChunks:
				chunk = TextDeltaChunk(record.Index, member)
			case RecordReasoningChunks:
				chunk = ReasoningDeltaChunk(record.Index, member)
			default:
				var name *string
				if record.Name != nil {
					value := *record.Name
					name = &value
				}
				chunk = ToolCallDeltaChunk(record.Index, record.ID, name, member)
			}
			chunks = append(chunks, TimedStreamChunk{Time: time, Chunk: chunk})
		}
	}
	return chunks, nil
}

// ParseAssistantStream decodes and validates a durable JSON record list.
func ParseAssistantStream(data []byte) ([]AssistantStreamRecord, error) {
	var raws []json.RawMessage
	if err := json.Unmarshal(data, &raws); err != nil {
		return nil, err
	}
	out := make([]AssistantStreamRecord, 0, len(raws))
	for _, raw := range raws {
		record, err := parseRecord(raw)
		if err != nil {
			return nil, err
		}
		out = append(out, record)
	}
	return out, nil
}

func parseRecord(data []byte) (AssistantStreamRecord, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil || fields == nil {
		return AssistantStreamRecord{}, typeErrorf("Assistant stream record must be an object")
	}
	var typ string
	_ = json.Unmarshal(fields["type"], &typ)
	var keys []string
	switch typ {
	case RecordTextChunks, RecordReasoningChunks:
		keys = []string{"type", "time0", "index", "dt", "texts"}
	case RecordToolCallChunks:
		keys = []string{"type", "time0", "index", "dt", "id", "args"}
		if _, ok := fields["name"]; ok {
			keys = []string{"type", "time0", "index", "dt", "id", "name", "args"}
		}
	case RecordChunk:
		keys = []string{"type", "time", "chunk"}
	default:
		rendered := "undefined"
		if raw, ok := fields["type"]; ok {
			rendered = string(raw)
		}
		return AssistantStreamRecord{}, typeErrorf("Unsupported Assistant stream record %s", rendered)
	}
	exact := len(fields) == len(keys)
	for _, key := range keys {
		if _, ok := fields[key]; !ok {
			exact = false
		}
	}
	if !exact {
		label := typ
		return AssistantStreamRecord{}, typeErrorf("%s Assistant stream record must contain exactly %s", label, strings.Join(keys, ", "))
	}
	record := AssistantStreamRecord{Type: typ}
	intField := func(key string, label string) (int64, error) {
		var number float64
		if err := json.Unmarshal(fields[key], &number); err != nil || number != float64(int64(number)) || !isSafeInt(int64(number)) {
			return 0, typeErrorf("%s", label)
		}
		return int64(number), nil
	}
	if typ == RecordChunk {
		time, err := intField("time", fmt.Sprintf("Assistant stream time must be a safe integer, got %s", fields["time"]))
		if err != nil {
			return AssistantStreamRecord{}, err
		}
		var chunk StreamChunk
		trimmed := strings.TrimSpace(string(fields["chunk"]))
		if !strings.HasPrefix(trimmed, "{") {
			return AssistantStreamRecord{}, typeErrorf("Assistant stream raw chunk must be a lossless JSON object")
		}
		if err := json.Unmarshal(fields["chunk"], &chunk); err != nil {
			return AssistantStreamRecord{}, typeErrorf("Assistant stream raw chunk must be a lossless JSON object")
		}
		record.Time, record.Chunk = time, &chunk
		return record, nil
	}
	label := typ
	time0, err := intField("time0", fmt.Sprintf("Assistant stream time must be a safe integer, got %s", fields["time0"]))
	if err != nil {
		return AssistantStreamRecord{}, err
	}
	index, err := intField("index", label+" index must be a non-negative safe integer")
	if err != nil || index < 0 {
		return AssistantStreamRecord{}, typeErrorf("%s index must be a non-negative safe integer", label)
	}
	record.Time0, record.Index = time0, int(index)
	var dt []float64
	if err := json.Unmarshal(fields["dt"], &dt); err != nil || dt == nil {
		return AssistantStreamRecord{}, typeErrorf("%s dt must contain safe integers", label)
	}
	record.Dt = make([]int64, len(dt))
	for i, gap := range dt {
		if gap != float64(int64(gap)) || !isSafeInt(int64(gap)) {
			return AssistantStreamRecord{}, typeErrorf("%s dt must contain safe integers", label)
		}
		record.Dt[i] = int64(gap)
	}
	membersKey, membersLabel := "texts", label+" texts"
	if typ == RecordToolCallChunks {
		membersKey, membersLabel = "args", "tool-call-chunks args"
		if err := json.Unmarshal(fields["id"], &record.ID); err != nil {
			return AssistantStreamRecord{}, typeErrorf("tool-call-chunks id must be a non-empty string")
		}
		if raw, ok := fields["name"]; ok {
			var name string
			if err := json.Unmarshal(raw, &name); err != nil {
				return AssistantStreamRecord{}, typeErrorf("tool-call-chunks name must be a non-empty string")
			}
			record.Name = &name
		}
	}
	var members []string
	if err := json.Unmarshal(fields[membersKey], &members); err != nil || members == nil {
		return AssistantStreamRecord{}, typeErrorf("%s must be a string array", membersLabel)
	}
	if typ == RecordToolCallChunks {
		record.Args = members
	} else {
		record.Texts = members
	}
	return record, validateRecord(record)
}

func validateRecord(record AssistantStreamRecord) error {
	switch record.Type {
	case RecordTextChunks, RecordReasoningChunks:
		if len(record.Texts) == 0 {
			return typeErrorf("%s texts must be non-empty", record.Type)
		}
		return validateRun(record, len(record.Texts), record.Type)
	case RecordToolCallChunks:
		if len(record.Args) == 0 {
			return typeErrorf("tool-call-chunks args must be non-empty")
		}
		if record.ID == "" {
			return typeErrorf("tool-call-chunks id must be a non-empty string")
		}
		if record.Name != nil && *record.Name == "" {
			return typeErrorf("tool-call-chunks name must be a non-empty string")
		}
		return validateRun(record, len(record.Args), record.Type)
	case RecordChunk:
		if err := safeTime(record.Time); err != nil {
			return err
		}
		if record.Chunk == nil {
			return typeErrorf("Assistant stream raw chunk must be a lossless JSON object")
		}
		return nil
	}
	return typeErrorf("Unsupported Assistant stream record %s", mustJSON(record.Type))
}

func validateRun(record AssistantStreamRecord, members int, label string) error {
	if err := safeTime(record.Time0); err != nil {
		return err
	}
	if err := safeIndex(record.Index, label); err != nil {
		return err
	}
	for _, gap := range record.Dt {
		if !isSafeInt(gap) {
			return typeErrorf("%s dt must contain safe integers", label)
		}
	}
	if len(record.Dt) != members-1 {
		return typeErrorf("%s dt length must be one less than its members", label)
	}
	time := record.Time0
	for _, gap := range record.Dt {
		time += gap
		if !isSafeInt(time) {
			return typeErrorf("%s member times must stay safe integers", label)
		}
	}
	return nil
}

func hasNonWhitespace(text string) bool {
	return strings.IndexFunc(text, func(r rune) bool { return !isJSWhitespace(r) }) >= 0
}

func blockIsVisible(block ContentBlock) bool {
	switch block.Type {
	case BlockToolCall:
		return false
	case BlockText, BlockReasoning:
		return hasNonWhitespace(block.Text)
	}
	return true
}

// IsTokenDelta reports whether one chunk carries the model's first output
// token for latency measurement.
func IsTokenDelta(chunk StreamChunk) bool {
	switch chunk.Type {
	case ChunkTextDelta, ChunkReasoningDelta:
		return chunk.Text != ""
	case ChunkToolCallDelta:
		return chunk.ArgumentsDelta != "" || chunk.Name != nil
	}
	return false
}

// IsVisibleChunk reports whether one chunk by itself contributes
// reader-visible transcript content.
func IsVisibleChunk(chunk StreamChunk) bool {
	switch chunk.Type {
	case ChunkTextDelta, ChunkReasoningDelta:
		return hasNonWhitespace(chunk.Text)
	case ChunkBlockStart:
		return chunk.BlockType != BlockText && chunk.BlockType != BlockReasoning && chunk.BlockType != BlockToolCall
	case ChunkBlockEnd:
		return chunk.Block != nil && blockIsVisible(*chunk.Block)
	}
	return false
}

// ChunkHasVisibleText reports whether one chunk carries non-whitespace text.
func ChunkHasVisibleText(chunk StreamChunk) bool {
	if chunk.Type == ChunkTextDelta {
		return hasNonWhitespace(chunk.Text)
	}
	return chunk.Type == ChunkBlockEnd && chunk.Block != nil && chunk.Block.Type == BlockText && hasNonWhitespace(chunk.Block.Text)
}

func firstRunMemberTime(run AssistantStreamRecord, predicate func(string) bool) (int64, bool) {
	fragments := run.Texts
	if run.Type == RecordToolCallChunks {
		fragments = run.Args
	}
	time := run.Time0
	for index, fragment := range fragments {
		if index > 0 {
			time += run.Dt[index-1]
		}
		if predicate(fragment) {
			return time, true
		}
	}
	return 0, false
}

// RunFirstTokenTime is the time of the first member of one packed run that
// IsTokenDelta accepts.
func RunFirstTokenTime(run AssistantStreamRecord) (int64, bool) {
	if run.Type == RecordToolCallChunks && run.Name != nil {
		return run.Time0, true
	}
	return firstRunMemberTime(run, func(fragment string) bool { return fragment != "" })
}

// RunFirstVisibleTime is the time of the first member of one packed run that
// IsVisibleChunk accepts; a tool-call run has none.
func RunFirstVisibleTime(run AssistantStreamRecord) (int64, bool) {
	if run.Type == RecordToolCallChunks {
		return 0, false
	}
	return firstRunMemberTime(run, hasNonWhitespace)
}

// AssistantStreamFirstTokenTime is the time of the first token in one
// compact stream.
func AssistantStreamFirstTokenTime(stream []AssistantStreamRecord) (int64, bool) {
	for _, record := range stream {
		if record.Type == RecordChunk {
			if record.Chunk != nil && IsTokenDelta(*record.Chunk) {
				return record.Time, true
			}
			continue
		}
		if time, ok := RunFirstTokenTime(record); ok {
			return time, true
		}
	}
	return 0, false
}

// AssistantStreamHasVisibleContent reports whether a compact stream carries
// any reader-visible content.
func AssistantStreamHasVisibleContent(stream []AssistantStreamRecord) bool {
	for _, record := range stream {
		if record.Type == RecordChunk {
			if record.Chunk != nil && IsVisibleChunk(*record.Chunk) {
				return true
			}
		} else if _, ok := RunFirstVisibleTime(record); ok {
			return true
		}
	}
	return false
}

// AssistantStreamHasVisibleText reports whether a compact stream carries
// non-whitespace text.
func AssistantStreamHasVisibleText(stream []AssistantStreamRecord) bool {
	for _, record := range stream {
		switch record.Type {
		case RecordTextChunks:
			for _, text := range record.Texts {
				if hasNonWhitespace(text) {
					return true
				}
			}
		case RecordChunk:
			if record.Chunk != nil && ChunkHasVisibleText(*record.Chunk) {
				return true
			}
		}
	}
	return false
}

// LastAssistantStreamChunk returns the last raw chunk of one never-packed
// type (block-start, block-end, usage, finish).
func LastAssistantStreamChunk(stream []AssistantStreamRecord, chunkType string) (StreamChunk, bool) {
	for index := len(stream) - 1; index >= 0; index-- {
		record := stream[index]
		if record.Type == RecordChunk && record.Chunk != nil && record.Chunk.Type == chunkType {
			return *record.Chunk, true
		}
	}
	return StreamChunk{}, false
}

// AssistantStreamChunks returns every raw chunk of one never-packed type.
func AssistantStreamChunks(stream []AssistantStreamRecord, chunkType string) []StreamChunk {
	out := []StreamChunk{}
	for _, record := range stream {
		if record.Type == RecordChunk && record.Chunk != nil && record.Chunk.Type == chunkType {
			out = append(out, *record.Chunk)
		}
	}
	return out
}

// JoinAssistantStreamText joins every streamed text-delta fragment.
func JoinAssistantStreamText(stream []AssistantStreamRecord) string {
	var builder strings.Builder
	for _, record := range stream {
		if record.Type == RecordTextChunks {
			builder.WriteString(strings.Join(record.Texts, ""))
		} else if record.Type == RecordChunk && record.Chunk != nil && record.Chunk.Type == ChunkTextDelta {
			builder.WriteString(record.Chunk.Text)
		}
	}
	return builder.String()
}

// AssembleAssistantStream feeds one compact stream into a BlockAssembler
// (a fresh one when nil) without materializing members.
func AssembleAssistantStream(stream []AssistantStreamRecord, assembler *BlockAssembler) (*BlockAssembler, error) {
	if assembler == nil {
		assembler = NewBlockAssembler()
	}
	for _, record := range stream {
		var err error
		switch record.Type {
		case RecordChunk:
			if record.Chunk != nil {
				err = assembler.Push(*record.Chunk)
			}
		case RecordTextChunks:
			err = assembler.Push(TextDeltaChunk(record.Index, strings.Join(record.Texts, "")))
		case RecordReasoningChunks:
			err = assembler.Push(ReasoningDeltaChunk(record.Index, strings.Join(record.Texts, "")))
		case RecordToolCallChunks:
			err = assembler.Push(ToolCallDeltaChunk(record.Index, record.ID, record.Name, strings.Join(record.Args, "")))
		default:
			err = fmt.Errorf("unreachable variant in assembleAssistantStream: %s", mustJSON(record.Type))
		}
		if err != nil {
			return assembler, err
		}
	}
	return assembler, nil
}
