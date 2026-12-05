// PRIVATE COPY of DSH packages/llm/llm/src/assistant-stream.ts
// (AssistantStreamAccumulator, expandAssistantStream) and
// packages/llm/llm/src/assembler.ts (BlockAssembler), restricted to what the
// released v1-to-v2 migration and its test validator need. @deepseek-ai/dsh-llm
// is not ported yet; when it is, this file should be replaced by imports from
// it. The records and chunks are sf JSON values so key order is preserved.

package sessionformatv1tov2

import (
	"fmt"
	"strings"

	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
)

// typeError mirrors a JavaScript TypeError thrown by dsh-llm.
type typeError struct{ msg string }

func (e *typeError) Error() string { return e.msg }

func typeErrorf(format string, args ...any) error {
	return &typeError{msg: fmt.Sprintf(format, args...)}
}

func safeTime(value sf.Value) (float64, error) {
	if !sf.IsSafeInteger(value) {
		return 0, typeErrorf("Assistant stream time must be a safe integer, got %s", jsString(value))
	}
	n, _ := sf.AsNumber(value)
	return n, nil
}

func safeIndex(value sf.Value, label string) (float64, error) {
	n, _ := sf.AsNumber(value)
	if !sf.IsSafeInteger(value) || n < 0 || sf.IsNegativeZero(value) {
		return 0, typeErrorf("%s index must be a non-negative safe integer", label)
	}
	return n, nil
}

func snapshotChunk(chunk sf.Value) (sf.Value, error) {
	snapshot, ok := sf.CloneJSON(chunk)
	if !ok {
		return nil, typeErrorf("Assistant stream chunk must be losslessly JSON-serializable")
	}
	return snapshot, nil
}

func safeGap(previous, next float64) (float64, bool) {
	gap := next - previous
	if sf.IsSafeInteger(gap) && previous+gap == next {
		return gap, true
	}
	return 0, false
}

// propertyOf mirrors `value.prop` on an arbitrary JSON value, failing like
// JavaScript on null.
func propertyOf(value sf.Value, prop string) (sf.Value, error) {
	if value == nil {
		return nil, typeErrorf("Cannot read properties of null (reading '%s')", prop)
	}
	if o, ok := sf.AsObject(value); ok {
		return o.At(prop), nil
	}
	return sf.Undefined, nil
}

func unreachable(value sf.Value, context string) error {
	rendered := sf.Stringify(value)
	if sf.IsUndefined(value) {
		rendered = "undefined"
	}
	return &typeError{msg: fmt.Sprintf("unreachable variant in %s: %s", context, rendered)}
}

type accumulatorRecord struct {
	typ      string
	time0    float64
	index    float64
	dt       []sf.Value
	texts    []sf.Value // texts or args
	id       sf.Value
	name     sf.Value
	hasName  bool
	lastTime float64
	time     float64
	chunk    sf.Value
}

// assistantStreamAccumulator incrementally compacts one attempt
// (`AssistantStreamAccumulator`).
type assistantStreamAccumulator struct {
	records []*accumulatorRecord
}

// push adds one timed chunk to the compact attempt stream.
func (a *assistantStreamAccumulator) push(timeValue sf.Value, chunkValue sf.Value) error {
	time, err := safeTime(timeValue)
	if err != nil {
		return err
	}
	chunk, err := snapshotChunk(chunkValue)
	if err != nil {
		return err
	}
	var previous *accumulatorRecord
	if len(a.records) > 0 {
		previous = a.records[len(a.records)-1]
	}
	typeValue, err := propertyOf(chunk, "type")
	if err != nil {
		return err
	}
	obj, _ := sf.AsObject(chunk)
	chunkType, _ := typeValue.(string)
	switch chunkType {
	case "text-delta", "reasoning-delta":
		index, err := safeIndex(obj.At("index"), chunkType)
		if err != nil {
			return err
		}
		text, ok := obj.At("text").(string)
		if !ok {
			return typeErrorf("%s text must be a string", chunkType)
		}
		typ := "text-chunks"
		if chunkType == "reasoning-delta" {
			typ = "reasoning-chunks"
		}
		var gap float64
		gapOK := false
		if previous != nil && previous.typ == typ {
			gap, gapOK = safeGap(previous.lastTime, time)
		}
		if previous != nil && previous.typ == typ && previous.index == index && gapOK {
			previous.dt = append(previous.dt, gap)
			previous.texts = append(previous.texts, text)
			previous.lastTime = time
		} else {
			a.records = append(a.records, &accumulatorRecord{typ: typ, time0: time, index: index, dt: []sf.Value{}, texts: []sf.Value{text}, lastTime: time})
		}
		return nil
	case "tool-call-delta":
		index, err := safeIndex(obj.At("index"), chunkType)
		if err != nil {
			return err
		}
		id, ok := obj.At("id").(string)
		if !ok {
			return typeErrorf("tool-call-delta id must be a string")
		}
		hasName := obj.Has("name")
		if hasName {
			if _, ok := obj.At("name").(string); !ok {
				return typeErrorf("tool-call-delta name must be a string")
			}
		}
		argumentsDelta, ok := obj.At("argumentsDelta").(string)
		if !ok {
			return typeErrorf("tool-call-delta argumentsDelta must be a string")
		}
		if id == "" || sf.StrictEqual(obj.At("name"), "") {
			a.records = append(a.records, &accumulatorRecord{typ: "chunk", time: time, chunk: chunk})
			return nil
		}
		var gap float64
		gapOK := false
		if previous != nil && previous.typ == "tool-call-chunks" {
			gap, gapOK = safeGap(previous.lastTime, time)
		}
		sameName := previous != nil && previous.typ == "tool-call-chunks" &&
			previous.hasName == hasName && sf.StrictEqual(previous.name, obj.At("name"))
		if previous != nil && previous.typ == "tool-call-chunks" && previous.index == index &&
			sf.StrictEqual(previous.id, id) && sameName && gapOK {
			previous.dt = append(previous.dt, gap)
			previous.texts = append(previous.texts, argumentsDelta)
			previous.lastTime = time
		} else {
			r := &accumulatorRecord{typ: "tool-call-chunks", time0: time, index: index, dt: []sf.Value{}, id: id, texts: []sf.Value{argumentsDelta}, lastTime: time, name: sf.Undefined}
			if hasName {
				r.hasName = true
				r.name = obj.At("name")
			}
			a.records = append(a.records, r)
		}
		return nil
	case "block-start", "block-end", "usage", "finish":
		a.records = append(a.records, &accumulatorRecord{typ: "chunk", time: time, chunk: chunk})
		return nil
	}
	return unreachable(chunk, "AssistantStreamAccumulator.push")
}

// snapshot returns the current compact attempt stream as detached records.
func (a *assistantStreamAccumulator) snapshot() []*sf.Object {
	out := make([]*sf.Object, 0, len(a.records))
	for _, r := range a.records {
		switch r.typ {
		case "chunk":
			out = append(out, sf.NewObject("type", "chunk", "time", r.time, "chunk", r.chunk))
		case "tool-call-chunks":
			o := sf.NewObject("type", r.typ, "time0", r.time0, "index", r.index, "dt", append([]sf.Value{}, r.dt...), "id", r.id)
			if r.hasName {
				o.Set("name", r.name)
			}
			o.Set("args", append([]sf.Value{}, r.texts...))
			out = append(out, o)
		default:
			out = append(out, sf.NewObject("type", r.typ, "time0", r.time0, "index", r.index, "dt", append([]sf.Value{}, r.dt...), "texts", append([]sf.Value{}, r.texts...)))
		}
	}
	return out
}

// timedStreamChunk is one model chunk paired with its original Session timestamp.
type timedStreamChunk struct {
	time  float64
	chunk sf.Value
}

// expandAssistantStream expands compact records into the exact timed chunk sequence.
func expandAssistantStream(stream sf.Value) ([]timedStreamChunk, error) {
	members, ok := sf.AsArray(stream)
	if !ok {
		return nil, typeErrorf("stream is not iterable")
	}
	chunks := []timedStreamChunk{}
	for _, candidate := range members {
		record, err := validateRecord(candidate)
		if err != nil {
			return nil, err
		}
		typ := record.At("type").(string)
		if typ == "chunk" {
			t, _ := sf.AsNumber(record.At("time"))
			chunks = append(chunks, timedStreamChunk{time: t, chunk: record.At("chunk")})
			continue
		}
		key := "texts"
		if typ == "tool-call-chunks" {
			key = "args"
		}
		values, _ := sf.AsArray(record.At(key))
		dt, _ := sf.AsArray(record.At("dt"))
		t, _ := sf.AsNumber(record.At("time0"))
		for index, member := range values {
			if index > 0 {
				g, _ := sf.AsNumber(dt[index-1])
				t += g
			}
			var chunk *sf.Object
			switch typ {
			case "text-chunks":
				chunk = sf.NewObject("type", "text-delta", "index", record.At("index"), "text", member)
			case "reasoning-chunks":
				chunk = sf.NewObject("type", "reasoning-delta", "index", record.At("index"), "text", member)
			default:
				chunk = sf.NewObject("type", "tool-call-delta", "index", record.At("index"), "id", record.At("id"))
				if record.Has("name") {
					chunk.Set("name", record.At("name"))
				}
				chunk.Set("argumentsDelta", member)
			}
			chunks = append(chunks, timedStreamChunk{time: t, chunk: chunk})
		}
	}
	return chunks, nil
}

func validateRecord(value sf.Value) (*sf.Object, error) {
	record, ok := sf.AsObject(value)
	if !ok {
		return nil, typeErrorf("Assistant stream record must be an object")
	}
	typ := record.At("type")
	switch typ {
	case "text-chunks", "reasoning-chunks":
		label := typ.(string)
		if err := streamExactKeys(record, []string{"type", "time0", "index", "dt", "texts"}, label); err != nil {
			return nil, err
		}
		texts, err := stringArray(record.At("texts"), label+" texts")
		if err != nil {
			return nil, err
		}
		if len(texts) == 0 {
			return nil, typeErrorf("%s texts must be non-empty", label)
		}
		return record, validateRun(record, len(texts), label)
	case "tool-call-chunks":
		keys := []string{"type", "time0", "index", "dt", "id", "args"}
		if record.Has("name") {
			keys = []string{"type", "time0", "index", "dt", "id", "name", "args"}
		}
		if err := streamExactKeys(record, keys, "tool-call-chunks"); err != nil {
			return nil, err
		}
		args, err := stringArray(record.At("args"), "tool-call-chunks args")
		if err != nil {
			return nil, err
		}
		if len(args) == 0 {
			return nil, typeErrorf("tool-call-chunks args must be non-empty")
		}
		if id, ok := record.At("id").(string); !ok || id == "" {
			return nil, typeErrorf("tool-call-chunks id must be a non-empty string")
		}
		if name := record.At("name"); !sf.IsUndefined(name) {
			if s, ok := name.(string); !ok || s == "" {
				return nil, typeErrorf("tool-call-chunks name must be a non-empty string")
			}
		}
		return record, validateRun(record, len(args), "tool-call-chunks")
	case "chunk":
		if err := streamExactKeys(record, []string{"type", "time", "chunk"}, "chunk"); err != nil {
			return nil, err
		}
		t, err := safeTime(record.At("time"))
		if err != nil {
			return nil, err
		}
		if _, ok := sf.AsObject(record.At("chunk")); !ok {
			return nil, typeErrorf("Assistant stream raw chunk must be a lossless JSON object")
		}
		chunk, err := snapshotChunk(record.At("chunk"))
		if err != nil {
			return nil, typeErrorf("Assistant stream raw chunk must be a lossless JSON object")
		}
		return sf.NewObject("type", "chunk", "time", t, "chunk", chunk), nil
	}
	rendered := sf.Stringify(typ)
	if sf.IsUndefined(typ) {
		rendered = "undefined"
	}
	return nil, typeErrorf("Unsupported Assistant stream record %s", rendered)
}

func validateRun(record *sf.Object, members int, label string) error {
	if _, err := safeTime(record.At("time0")); err != nil {
		return err
	}
	if _, err := safeIndex(record.At("index"), label); err != nil {
		return err
	}
	dt, ok := sf.AsArray(record.At("dt"))
	if ok {
		for _, v := range dt {
			if !sf.IsSafeInteger(v) {
				ok = false
				break
			}
		}
	}
	if !ok {
		return typeErrorf("%s dt must contain safe integers", label)
	}
	if len(dt) != members-1 {
		return typeErrorf("%s dt length must be one less than its members", label)
	}
	t, _ := sf.AsNumber(record.At("time0"))
	for _, gap := range dt {
		g, _ := sf.AsNumber(gap)
		t += g
		if !sf.IsSafeInteger(t) {
			return typeErrorf("%s member times must stay safe integers", label)
		}
	}
	return nil
}

func stringArray(value sf.Value, label string) ([]sf.Value, error) {
	values, ok := sf.AsArray(value)
	if ok {
		for _, v := range values {
			if _, isString := v.(string); !isString {
				ok = false
				break
			}
		}
	}
	if !ok {
		return nil, typeErrorf("%s must be a string array", label)
	}
	return values, nil
}

func streamExactKeys(record *sf.Object, keys []string, label string) error {
	ok := record.Len() == len(keys)
	for _, k := range keys {
		if !record.Has(k) {
			ok = false
		}
	}
	if !ok {
		return typeErrorf("%s Assistant stream record must contain exactly %s", label, strings.Join(keys, ", "))
	}
	return nil
}

type partialBlock struct {
	blockType         string
	text              string
	toolCallID        sf.Value
	toolCallName      sf.Value
	toolCallArguments string
	block             sf.Value // nil until closed
	closed            bool
}

// blockAssembler is the private copy of dsh-llm's `BlockAssembler`.
type blockAssembler struct {
	partials    map[float64]*partialBlock
	order       []float64
	usage       sf.Value
	finish      sf.Value
	replayState sf.Value
}

func newBlockAssembler() *blockAssembler {
	return &blockAssembler{partials: map[float64]*partialBlock{}, usage: sf.Undefined, finish: sf.Undefined, replayState: sf.Undefined}
}

func (a *blockAssembler) push(chunkValue sf.Value) error {
	chunk, ok := sf.AsObject(chunkValue)
	if !ok {
		return unreachable(chunkValue, "BlockAssembler.push")
	}
	index, _ := sf.AsNumber(chunk.At("index"))
	switch chunk.At("type") {
	case "block-start":
		if _, ok := a.partials[index]; !ok {
			a.order = append(a.order, index)
			bt, _ := chunk.At("blockType").(string)
			a.partials[index] = &partialBlock{blockType: bt, toolCallID: sf.Undefined, toolCallName: sf.Undefined}
		}
		return nil
	case "text-delta", "reasoning-delta":
		bt := "text"
		if chunk.At("type") == "reasoning-delta" {
			bt = "reasoning"
		}
		partial := a.ensure(index, bt)
		if partial.closed {
			return nil
		}
		text, _ := chunk.At("text").(string)
		partial.text += text
		return nil
	case "tool-call-delta":
		partial := a.ensure(index, "tool-call")
		if partial.closed {
			return nil
		}
		partial.toolCallID = chunk.At("id")
		if name, ok := chunk.At("name").(string); ok && name != "" {
			partial.toolCallName = name
		}
		delta, _ := chunk.At("argumentsDelta").(string)
		partial.toolCallArguments += delta
		return nil
	case "block-end":
		block, err := propertyOf(chunk.At("block"), "type")
		if err != nil {
			return err
		}
		bt, _ := block.(string)
		partial := a.ensure(index, bt)
		if partial.closed {
			return nil
		}
		partial.block = chunk.At("block")
		partial.closed = true
		return nil
	case "usage":
		a.usage = chunk.At("usage")
		return nil
	case "finish":
		a.finish = chunk.At("reason")
		a.replayState = chunk.At("replayState")
		return nil
	}
	return unreachable(chunk, "BlockAssembler.push")
}

func (a *blockAssembler) ensure(index float64, blockType string) *partialBlock {
	partial, ok := a.partials[index]
	if !ok {
		partial = &partialBlock{blockType: blockType, toolCallID: sf.Undefined, toolCallName: sf.Undefined}
		a.partials[index] = partial
		a.order = append(a.order, index)
	}
	return partial
}

func (a *blockAssembler) assemble(partial *partialBlock, index float64) (sf.Value, error) {
	if partial.closed {
		return partial.block, nil
	}
	switch partial.blockType {
	case "text":
		return sf.NewObject("type", "text", "text", partial.text), nil
	case "reasoning":
		return sf.NewObject("type", "reasoning", "text", partial.text), nil
	case "tool-call":
		id := partial.toolCallID
		if sf.IsUndefined(id) {
			id = "call-" + sf.FormatNumber(index)
		}
		name := partial.toolCallName
		if sf.IsUndefined(name) {
			name = ""
		}
		return sf.NewObject("type", "tool-call", "id", id, "name", name, "arguments", partial.toolCallArguments), nil
	}
	return nil, fmt.Errorf("cannot assemble incomplete block of type %q", partial.blockType)
}

func (a *blockAssembler) finishReason() sf.Value {
	if sf.IsUndefined(a.finish) {
		return sf.NewObject("kind", "stop")
	}
	return a.finish
}

func blockType(block sf.Value) sf.Value {
	if o, ok := sf.AsObject(block); ok {
		return o.At("type")
	}
	return sf.Undefined
}

func (a *blockAssembler) assembled() ([]sf.Value, sf.Value, error) {
	all := make([]sf.Value, 0, len(a.order))
	for _, index := range a.order {
		block, err := a.assemble(a.partials[index], index)
		if err != nil {
			return nil, nil, err
		}
		all = append(all, block)
	}
	var kept []bool
	if fr, ok := sf.AsObject(a.finishReason()); ok && fr.At("kind") == "max-tokens" {
		kept = make([]bool, len(all))
		for i, b := range all {
			kept[i] = blockType(b) != "tool-call"
		}
	}
	blocks := all
	if kept != nil {
		blocks = []sf.Value{}
		for i, b := range all {
			if kept[i] {
				blocks = append(blocks, b)
			}
		}
	}
	envelope := a.replayState
	envObj, isObj := sf.AsObject(envelope)
	var envBlocks sf.Value = sf.Undefined
	if isObj {
		envBlocks = envObj.At("blocks")
	}
	if sf.IsUndefined(envBlocks) {
		return blocks, envelope, nil
	}
	eb, _ := sf.AsArray(envBlocks)
	if len(eb) != len(all) {
		return blocks, sf.Undefined, nil
	}
	if kept == nil || len(blocks) == len(all) {
		return blocks, envelope, nil
	}
	filtered := []sf.Value{}
	for i, b := range eb {
		if kept[i] {
			filtered = append(filtered, b)
		}
	}
	return blocks, sf.NewObject("response", envObj.At("response"), "blocks", filtered), nil
}

func (a *blockAssembler) blocks() ([]sf.Value, error) {
	blocks, _, err := a.assembled()
	return blocks, err
}

func (a *blockAssembler) interruptedBlocks() ([]sf.Value, error) {
	out := []sf.Value{}
	for _, index := range a.order {
		partial := a.partials[index]
		typ := sf.Value(partial.blockType)
		if partial.closed {
			typ = blockType(partial.block)
		}
		if typ != "text" && typ != "reasoning" {
			continue
		}
		block, err := a.assemble(partial, index)
		if err != nil {
			return nil, err
		}
		bo, ok := sf.AsObject(block)
		if !ok {
			continue
		}
		bt := bo.At("type")
		text, _ := bo.At("text").(string)
		if (bt == "text" || bt == "reasoning") && strings.TrimSpace(text) != "" {
			out = append(out, block)
		}
	}
	return out, nil
}

func (a *blockAssembler) replay() (sf.Value, error) {
	_, replay, err := a.assembled()
	return replay, err
}

// jsString renders a value like a JavaScript template literal `${value}`.
func jsString(v sf.Value) string {
	switch x := v.(type) {
	case nil:
		return "null"
	case string:
		return x
	case bool:
		if x {
			return "true"
		}
		return "false"
	case float64:
		return sf.FormatNumber(x)
	case []sf.Value:
		parts := make([]string, len(x))
		for i, it := range x {
			if it == nil || sf.IsUndefined(it) {
				continue
			}
			parts[i] = jsString(it)
		}
		return strings.Join(parts, ",")
	case *sf.Object:
		return "[object Object]"
	}
	if sf.IsUndefined(v) {
		return "undefined"
	}
	if n, ok := sf.AsNumber(v); ok {
		return sf.FormatNumber(n)
	}
	return fmt.Sprint(v)
}
