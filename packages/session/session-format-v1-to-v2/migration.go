// Port of DSH packages/session/session-format-v1-to-v2/src/migration.ts.

package sessionformatv1tov2

import (
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
	v0 "github.com/zeokeel/zeokeel/packages/session/session-format-v0-to-v1"
)

var (
	chunkEventRequired = []string{"type", "seq", "time", "data"}
	chunkEventOptional = []string{"ignorable", "sourceEventSeqs", "surfaceOp"}
	chunkEventKeys     = set(append(append([]string{}, chunkEventRequired...), chunkEventOptional...)...)
)

type chunkSpan struct {
	firstSeq   float64
	eventCount float64
}

type streamEntry struct {
	record   *sf.Object
	lastTime float64
}

type attemptGroup struct {
	turn          float64
	step          float64
	spans         []*chunkSpan
	stream        []*streamEntry
	accumulator   *assistantStreamAccumulator
	chunkCount    float64
	lastChunkSeq  float64
	lastChunkTime float64
	terminal      bool
}

// SessionFormatV1ToV2 is the adjacent migration that embeds released-v1
// top-level Assistant chunks into v2 attempt events.
var SessionFormatV1ToV2 = sf.MustDefineSessionFormatMigration(&sf.Migration{
	Name:        "@deepseek-ai/dsh-session-format-v1-to-v2",
	FromVersion: 1,
	ToVersion:   2,
	MigrateHeader: func(header sf.Header) (sf.Header, error) {
		if err := v0.AssertReleasedV1Header(header); err != nil {
			return nil, err
		}
		return header.With("version", 2), nil
	},
	CreateStage: func(input sf.MigrationStageInput) (stage sf.MigrationStage, err error) {
		defer catch(&err)
		return newReleasedV1ToV2Stage(input, input.SourceKind == "decoded"), nil
	},
	ValidateTargetHeader: AssertReleasedV2Header,
})

type releasedV1ToV2Stage struct {
	state   *releasedV1ToV2State
	decoded bool
}

func newReleasedV1ToV2Stage(input sf.MigrationStageInput, decoded bool) *releasedV1ToV2Stage {
	check(v0.AssertReleasedV1Header(input.SourceHeader))
	seeded := input.SourceHeader.At("isSeeded") == true
	state := &releasedV1ToV2State{
		sourceHeader: input.SourceHeader,
		sourceCut:    float64(must(sf.SessionFormatCount(input.SourceInheritedEventCount.AsValue(), "format v1 inherited event count"))),
		mapping:      map[float64]float64{},
		legacyTurns:  &legacyTurnState{},
		lastTime:     num(input.SourceHeader.At("createdAt")),
	}
	if !seeded {
		state.targetCut = sf.Count(0)
	}
	return &releasedV1ToV2Stage{state: state, decoded: decoded}
}

func (s *releasedV1ToV2Stage) HeaderInheritedEventCount() sf.OptionalCount { return sf.UnknownCount }

func (s *releasedV1ToV2Stage) TransformEvent(event sf.Event, context sf.MigrationContext) (err error) {
	defer catch(&err)
	if s.decoded {
		typ, _ := event.At("type").(string)
		if _, known := v0.ReleasedV0EventDispositions[typ]; typ != "assistant/chunk" && known {
			check(v0.AssertReleasedEventPayload(event, 1))
		}
	}
	transformReleasedEvent(s.state, event, context)
	return nil
}

func (s *releasedV1ToV2Stage) TransformRun(run sf.EventRun, context sf.MigrationContext) (err error) {
	defer catch(&err)
	transformReleasedRun(s.state, run, context)
	return nil
}

func (s *releasedV1ToV2Stage) Finish(context sf.MigrationContext) (n int, err error) {
	defer catch(&err)
	return finishMigration(s.state, context), nil
}

type streamingAttempt struct {
	group          *attemptGroup
	afterLastChunk []sf.Event
}

type releasedV1ToV2State struct {
	sourceHeader sf.Header
	sourceCut    float64
	mapping      map[float64]float64
	legacyTurns  *legacyTurnState
	pending      *streamingAttempt
	targetSeq    float64
	targetCut    sf.OptionalCount
	lastTime     float64
}

func emit(context sf.MigrationContext, event sf.Event) { check(context.EmitEvent(event)) }

func eventTypeOf(event sf.Event) string { t, _ := event.At("type").(string); return t }

func transformReleasedEvent(state *releasedV1ToV2State, event sf.Event, context sf.MigrationContext) {
	typ := eventTypeOf(event)
	if typ == "assistant/chunk" {
		assertChunkEnvelope(event)
	}
	if _, known := v0.ReleasedV0EventDispositions[typ]; !known {
		throw(refusal("format v1 contains unknown event type %s at seq %s", sf.Stringify(event.At("type")), jsString(event.At("seq"))))
	}
	interrupted := legacyInterruptedTurn(state.legacyTurns, event)
	if typ == "turn/start" && state.legacyTurns.openTurn.Known && interrupted == nil {
		throw(refusal("turn/start %s does not close the prior turn", sf.Stringify(rec(event.At("data")).At("turn"))))
	}
	assertSourceDeliveryMarker(state, event)
	observeLegacyTurn(state.legacyTurns, event)
	state.lastTime = num(event.At("time"))
	if interrupted != nil {
		finishAttempt(state, context)
		emitGenerated(state, num(event.At("seq")), interrupted, context)
	}
	if change, message, ok := splitLegacyGoalChange(event); ok {
		emitGenerated(state, num(event.At("seq")), change, context)
		emitSource(state, message, context)
		return
	}
	switch {
	case typ == "assistant/chunk":
		transformChunk(state, event, context)
		return
	case typ == "assistant/message":
		transformMessage(state, event, context)
		return
	case closesAttempt(typ):
		finishAttempt(state, context)
		emitSource(state, event, context)
		return
	}
	if state.pending != nil {
		state.pending.afterLastChunk = append(state.pending.afterLastChunk, event)
		return
	}
	emitSource(state, event, context)
}

func assertChunkEnvelope(event sf.Event) {
	seq := jsString(event.At("seq"))
	for _, key := range event.Keys() {
		if !chunkEventKeys[key] {
			throw(refusal("assistant/chunk %s has unexpected member %s", seq, key))
		}
	}
	for _, key := range chunkEventRequired {
		if !event.Has(key) {
			throw(refusal("assistant/chunk %s lacks required member %s", seq, key))
		}
	}
	if v := event.At("ignorable"); !sf.IsUndefined(v) && v != true {
		throw(refusal("assistant/chunk %s ignorable must be true when present", seq))
	}
}

func assertSourceDeliveryMarker(state *releasedV1ToV2State, event sf.Event) {
	if eventTypeOf(event) != "session-log-deepseek/delivery-accepted" {
		return
	}
	data := rec(event.At("data"))
	inherited := !sf.IsUndefined(state.sourceHeader.At("parentSession")) && num(event.At("seq")) < state.sourceCut
	if sf.StrictEqual(data.At("sessionFormatVersion"), 1) && !inherited && !sf.StrictEqual(data.At("sessionId"), state.sourceHeader.At("id")) {
		throw(refusal("current-generation delivery marker names the wrong Session"))
	}
}

func transformReleasedRun(state *releasedV1ToV2State, run sf.EventRun, context sf.MigrationContext) {
	packed, ok := v0.IsReleasedAssistantChunkRun(run)
	if !ok {
		for event := range run.Expand() {
			transformReleasedEvent(state, event, context)
		}
		return
	}
	state.legacyTurns.previous = nil
	state.lastTime = float64(packed.LastTime)
	turn, step := float64(packed.Turn), float64(packed.Step)
	if state.pending != nil && (state.pending.group.terminal || state.pending.group.turn != turn || state.pending.group.step != step) {
		finishAttempt(state, context)
	} else if state.pending != nil {
		flushBuffered(state, state.pending, context)
	}
	if state.pending == nil {
		state.pending = &streamingAttempt{group: newAttemptGroup(turn, step)}
	}
	assertAttemptRange(state, float64(packed.First), float64(packed.LastSeq))
	flushAccumulator(state.pending.group)
	appendStreamRecord(state.pending.group, packed.Stream, float64(packed.LastTime))
	recordChunkSpan(state.pending.group, float64(packed.First), float64(packed.Count), float64(packed.LastTime))
}

func finishMigration(state *releasedV1ToV2State, context sf.MigrationContext) int {
	finishAttempt(state, context)
	if state.sourceHeader.At("isSeeded") == true && !state.targetCut.Known {
		state.targetCut = sf.Count(int(state.targetSeq))
		emit(context, sf.NewObject("type", "session/end-seed", "seq", state.targetSeq, "time", state.lastTime, "data", sf.NewObject("inherited", true)))
		state.targetSeq++
	}
	return state.targetCut.Value
}

func transformChunk(state *releasedV1ToV2State, event sf.Event, context sf.MigrationContext) {
	data := rec(event.At("data"))
	turn := num(data.At("turn"))
	step := num(data.At("step"))
	chunk := rec(data.At("chunk"))
	if state.pending != nil && (state.pending.group.terminal || state.pending.group.turn != turn || state.pending.group.step != step) {
		finishAttempt(state, context)
	} else if state.pending != nil {
		flushBuffered(state, state.pending, context)
	}
	if state.pending == nil {
		state.pending = &streamingAttempt{group: newAttemptGroup(turn, step)}
	}
	seq := num(event.At("seq"))
	assertAttemptCut(state, state.pending.group, seq)
	if state.pending.group.accumulator == nil {
		state.pending.group.accumulator = &assistantStreamAccumulator{}
	}
	check(state.pending.group.accumulator.push(event.At("time"), data.At("chunk")))
	recordChunkSpan(state.pending.group, seq, 1, num(event.At("time")))
	if chunk.At("type") == "finish" {
		state.pending.group.terminal = true
	}
}

func transformMessage(state *releasedV1ToV2State, event sf.Event, context sf.MigrationContext) {
	data := rec(event.At("data"))
	turn := num(data.At("turn"))
	step := num(data.At("step"))
	sourcesValue := event.At("sourceEventSeqs")
	pending := state.pending
	seq := jsString(event.At("seq"))
	if pending != nil && (pending.group.turn != turn || pending.group.step != step) {
		finishAttempt(state, context)
		emitSource(state, messageEvent(event, newAttemptGroup(turn, step)), context)
		return
	}
	sources, isArray := sf.AsArray(sourcesValue)
	if !isArray {
		if pending != nil {
			throw(refusal("assistant/message %s does not cite its complete v1 chunk attempt", seq))
		}
		emitSource(state, messageEvent(event, newAttemptGroup(turn, step)), context)
		return
	}
	if len(sources) == 0 {
		finishAttempt(state, context)
		emitSource(state, messageEvent(event, newAttemptGroup(turn, step)), context)
		return
	}
	if pending == nil || !matchesChunkSources(pending.group, sources) {
		throw(refusal("assistant/message %s chunk references are not one complete ordered attempt", seq))
	}
	assertAttemptCut(state, pending.group, num(event.At("seq")))
	pending.group.terminal = true
	flushBuffered(state, pending, context)
	emitSource(state, messageEvent(event, pending.group), context)
	state.pending = nil
}

func finishAttempt(state *releasedV1ToV2State, context sf.MigrationContext) {
	pending := state.pending
	if pending == nil {
		return
	}
	emitGenerated(state, pending.group.lastChunkSeq, attemptEvent(pending.group), context)
	flushBuffered(state, pending, context)
	state.pending = nil
}

func flushBuffered(state *releasedV1ToV2State, pending *streamingAttempt, context sf.MigrationContext) {
	buffered := pending.afterLastChunk
	pending.afterLastChunk = nil
	for _, event := range buffered {
		emitSource(state, event, context)
	}
}

func emitSource(state *releasedV1ToV2State, event sf.Event, context sf.MigrationContext) {
	source := event
	seq := num(event.At("seq"))
	if state.sourceHeader.At("isSeeded") == true && seq == state.sourceCut && eventTypeOf(event) == "session/end-seed" {
		source = event.With("data", sf.NewObject("inherited", true))
	}
	ensureTargetCut(state, seq, num(event.At("time")), eventTypeOf(source), context)
	state.mapping[seq] = state.targetSeq
	emit(context, remapReferences(source, state.targetSeq, state.mapping))
	state.targetSeq++
}

func emitGenerated(state *releasedV1ToV2State, origin float64, event sf.Event, context sf.MigrationContext) {
	ensureTargetCut(state, origin, num(event.At("time")), eventTypeOf(event), context)
	emit(context, remapReferences(event, state.targetSeq, state.mapping))
	state.targetSeq++
}

func ensureTargetCut(state *releasedV1ToV2State, origin, time float64, typ string, context sf.MigrationContext) {
	if state.sourceHeader.At("isSeeded") != true || state.targetCut.Known || origin < state.sourceCut {
		return
	}
	state.targetCut = sf.Count(int(state.targetSeq))
	if origin == state.sourceCut && typ == "session/end-seed" {
		return
	}
	emit(context, sf.NewObject("type", "session/end-seed", "seq", state.targetSeq, "time", time, "data", sf.NewObject("inherited", true)))
	state.targetSeq++
}

func assertAttemptCut(state *releasedV1ToV2State, group *attemptGroup, member float64) {
	first := member
	if len(group.spans) > 0 {
		first = group.spans[0].firstSeq
	}
	if (first < state.sourceCut) != (member < state.sourceCut) {
		throw(refusal("inherited Session cut %s splits one Assistant attempt", sf.FormatNumber(state.sourceCut)))
	}
}

func assertAttemptRange(state *releasedV1ToV2State, first, last float64) {
	if (first < state.sourceCut) != (last < state.sourceCut) {
		throw(refusal("inherited Session cut %s splits one Assistant attempt", sf.FormatNumber(state.sourceCut)))
	}
}

type legacyTurnState struct {
	openTurn sf.OptionalCount
	openStep sf.OptionalCount
	previous sf.Event
}

func legacyInterruptedTurn(state *legacyTurnState, event sf.Event) sf.Event {
	if eventTypeOf(event) != "turn/start" || !state.openTurn.Known || state.openStep.Known ||
		num(rec(event.At("data")).At("turn")) != float64(state.openTurn.Value+1) ||
		state.previous == nil || eventTypeOf(state.previous) != "agent/inbox/spliced" {
		return nil
	}
	splice := rec(state.previous.At("data"))
	inserted, ok := sf.AsArray(splice.At("inserted"))
	if splice.At("target") != "next-turn" || !ok || len(inserted) == 0 {
		return nil
	}
	return sf.NewObject(
		"type", "turn/end",
		"seq", event.At("seq"),
		"time", event.At("time"),
		"data", sf.NewObject("turn", state.openTurn.Value, "reason", sf.NewObject("kind", "interrupted")),
	)
}

func observeLegacyTurn(state *legacyTurnState, event sf.Event) {
	data := rec(event.At("data"))
	switch eventTypeOf(event) {
	case "turn/start":
		state.openTurn = sf.Count(int(num(data.At("turn"))))
		state.openStep = sf.UnknownCount
	case "turn/end":
		state.openTurn = sf.UnknownCount
		state.openStep = sf.UnknownCount
	case "step/start":
		state.openStep = sf.Count(int(num(data.At("step"))))
	case "step/end":
		state.openStep = sf.UnknownCount
	}
	state.previous = event
}

func splitLegacyGoalChange(event sf.Event) (change, message sf.Event, ok bool) {
	if eventTypeOf(event) != "user/message" {
		return nil, nil, false
	}
	data := rec(event.At("data"))
	source := rec(data.At("source"))
	if source.At("kind") != "goal" || sf.IsUndefined(source.At("change")) {
		return nil, nil, false
	}
	change = sf.NewObject("type", "goal/change", "seq", event.At("seq"), "time", event.At("time"), "data", source.At("change"))
	message = event.With("data", data.With("source", sf.NewObject("kind", "plugin", "plugin", "goal")))
	return change, message, true
}

func closesAttempt(typ string) bool {
	return typ == "turn/end" || typ == "step/end" || typ == "llm/retry" || typ == "llm/retry-started"
}

func newAttemptGroup(turn, step float64) *attemptGroup {
	return &attemptGroup{turn: turn, step: step}
}

func recordChunkSpan(group *attemptGroup, firstSeq, eventCount, lastTime float64) {
	if n := len(group.spans); n > 0 && group.spans[n-1].firstSeq+group.spans[n-1].eventCount == firstSeq {
		group.spans[n-1].eventCount += eventCount
	} else {
		group.spans = append(group.spans, &chunkSpan{firstSeq: firstSeq, eventCount: eventCount})
	}
	group.chunkCount += eventCount
	group.lastChunkSeq = firstSeq + eventCount - 1
	group.lastChunkTime = lastTime
}

func matchesChunkSources(group *attemptGroup, sources []sf.Value) bool {
	if float64(len(sources)) != group.chunkCount {
		return false
	}
	index := 0
	for _, span := range group.spans {
		for offset := 0.0; offset < span.eventCount; offset++ {
			if !sf.StrictEqual(sources[index], span.firstSeq+offset) {
				return false
			}
			index++
		}
	}
	return true
}

func recordLastTime(record *sf.Object) float64 {
	if record.At("type") == "chunk" {
		return num(record.At("time"))
	}
	time := num(record.At("time0"))
	dt, _ := sf.AsArray(record.At("dt"))
	for _, gap := range dt {
		time += num(gap)
	}
	return time
}

// mutableRecord detaches a record whose dt/members arrays may be appended to.
func mutableRecord(record *sf.Object) *sf.Object {
	if record.At("type") == "chunk" {
		return record
	}
	out := record.Clone()
	dt, _ := sf.AsArray(record.At("dt"))
	out.Set("dt", append([]sf.Value{}, dt...))
	key := "texts"
	if record.At("type") == "tool-call-chunks" {
		key = "args"
	}
	members, _ := sf.AsArray(record.At(key))
	out.Set(key, append([]sf.Value{}, members...))
	return out
}

// appendStreamRecord merges a compatible record into the attempt stream. The
// Go port always detaches the appended record (DSH mutates an owned packed run
// in place); the emitted values are identical.
func appendStreamRecord(group *attemptGroup, source *sf.Object, lastTime float64) {
	var previous *streamEntry
	if n := len(group.stream); n > 0 {
		previous = group.stream[n-1]
	}
	sourceType := source.At("type")
	if previous == nil || sourceType == "chunk" || previous.record.At("type") != sourceType {
		group.stream = append(group.stream, &streamEntry{record: mutableRecord(source), lastTime: lastTime})
		return
	}
	gap := num(source.At("time0")) - previous.lastTime
	if !sf.StrictEqual(previous.record.At("index"), source.At("index")) || !sf.IsSafeInteger(gap) {
		group.stream = append(group.stream, &streamEntry{record: mutableRecord(source), lastTime: lastTime})
		return
	}
	key := "texts"
	if sourceType == "tool-call-chunks" {
		key = "args"
		if !sf.StrictEqual(previous.record.At("id"), source.At("id")) || !sf.StrictEqual(previous.record.At("name"), source.At("name")) {
			group.stream = append(group.stream, &streamEntry{record: mutableRecord(source), lastTime: lastTime})
			return
		}
	}
	targetDt, _ := sf.AsArray(previous.record.At("dt"))
	sourceDt, _ := sf.AsArray(source.At("dt"))
	targetDt = append(append(targetDt, gap), sourceDt...)
	previous.record.Set("dt", targetDt)
	targetMembers, _ := sf.AsArray(previous.record.At(key))
	sourceMembers, _ := sf.AsArray(source.At(key))
	previous.record.Set(key, append(targetMembers, sourceMembers...))
	previous.lastTime = lastTime
}

func flushAccumulator(group *attemptGroup) {
	accumulator := group.accumulator
	if accumulator == nil {
		return
	}
	for _, record := range accumulator.snapshot() {
		appendStreamRecord(group, record, recordLastTime(record))
	}
	group.accumulator = nil
}

func streamOf(group *attemptGroup) []sf.Value {
	flushAccumulator(group)
	out := make([]sf.Value, len(group.stream))
	for i, entry := range group.stream {
		out[i] = entry.record
	}
	return out
}

func messageEvent(source sf.Event, group *attemptGroup) sf.Event {
	data := rec(source.At("data"))
	return source.Without("sourceEventSeqs").With("data", data.With("stream", streamOf(group)))
}

func attemptEvent(group *attemptGroup) sf.Event {
	return sf.NewObject(
		"type", "assistant/attempt",
		"seq", group.lastChunkSeq,
		"time", group.lastChunkTime,
		"data", sf.NewObject("turn", group.turn, "step", group.step, "stream", streamOf(group)),
	)
}

func remapReferences(source sf.Event, targetSeq float64, mapping map[float64]float64) sf.Event {
	label := eventTypeOf(source) + " " + jsString(source.At("seq"))
	sourceEventSeqs := source.At("sourceEventSeqs")
	surfaceOp := source.At("surfaceOp")
	event := source.Without("sourceEventSeqs", "surfaceOp")
	operation := surfaceOp
	if !sf.IsUndefined(surfaceOp) && surfaceOp != "append" {
		replacement := rec(surfaceOp)
		operation = sf.NewObject(
			"op", "replace",
			"start", mapOne(num(replacement.At("start")), mapping, label+" surface start"),
			"end", mapOne(num(replacement.At("end")), mapping, label+" surface end"),
		)
	}
	out := event.With("seq", targetSeq, "data", remapPayloadReferences(source, mapping))
	if !sf.IsUndefined(sourceEventSeqs) {
		values, _ := sf.AsArray(sourceEventSeqs)
		out.Set("sourceEventSeqs", mapList(values, mapping, label+" sources"))
	}
	if !sf.IsUndefined(operation) {
		out.Set("surfaceOp", operation)
	}
	return out
}

func remapPayloadReferences(event sf.Event, mapping map[float64]float64) sf.Value {
	data := rec(event.At("data"))
	label := eventTypeOf(event) + " " + jsString(event.At("seq"))
	switch eventTypeOf(event) {
	case "command/done":
		if sf.IsUndefined(data.At("sourceEventSeq")) {
			return data
		}
		return data.With("sourceEventSeq", mapOne(num(data.At("sourceEventSeq")), mapping, "command/done "+jsString(event.At("seq"))+" sourceEventSeq"))
	case "compaction/prune", "compaction/summary":
		r := rec(data.At("shadowedRange"))
		seqs, _ := sf.AsArray(data.At("shadowedSeqs"))
		return data.With(
			"shadowedRange", sf.NewObject(
				"start", mapOne(num(r.At("start")), mapping, label+" shadowedRange start"),
				"end", mapOne(num(r.At("end")), mapping, label+" shadowedRange end"),
			),
			"shadowedSeqs", mapList(seqs, mapping, label+" shadowedSeqs"),
		)
	case "session/title", "session/title-llm-request":
		seqs, _ := sf.AsArray(data.At("messageSeqs"))
		return data.With("messageSeqs", mapList(seqs, mapping, label+" messageSeqs"))
	}
	if data == nil {
		return event.At("data")
	}
	return data
}

func mapList(values []sf.Value, mapping map[float64]float64, label string) []sf.Value {
	out := make([]sf.Value, len(values))
	for i, v := range values {
		out[i] = mapOne(num(v), mapping, label)
	}
	return out
}

func mapOne(value float64, mapping map[float64]float64, label string) float64 {
	mapped, ok := mapping[value]
	if !ok {
		throw(refusal("%s targets consumed assistant/chunk %s", label, sf.FormatNumber(value)))
	}
	return mapped
}

func refusal(format string, args ...any) error { return sf.Unsupportedf(format, args...) }
