// Port of DSH packages/session/session-format-v0-to-v1/src/codec.ts.

package sessionformatv0tov1

import (
	"fmt"
	"iter"

	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
)

var (
	physicalHeaderRequired = []string{"type", "version", "id", "createdAt", "delegationDepth"}
	physicalHeaderOptional = []string{"cwd", "parentSession", "seedLength", "origin", "agentPreset"}
	packedTags             = map[string]bool{"text-chunks": true, "reasoning-chunks": true, "tool-call-chunks": true}
)

// ReleasedAssistantChunkRun is a released packed Assistant row retained until
// v1-to-v2 embeds its compact stream (runType "released-assistant-chunks").
type ReleasedAssistantChunkRun struct {
	First    int
	Count    int
	Turn     int
	Step     int
	LastSeq  int
	LastTime int
	Stream   *sf.Object
}

// RunType returns "released-assistant-chunks".
func (r *ReleasedAssistantChunkRun) RunType() string { return "released-assistant-chunks" }

// FirstSeq returns the first event seq.
func (r *ReleasedAssistantChunkRun) FirstSeq() int { return r.First }

// EventCount returns the number of events the run expands to.
func (r *ReleasedAssistantChunkRun) EventCount() int { return r.Count }

// Expand expands the run into assistant/chunk events.
func (r *ReleasedAssistantChunkRun) Expand() iter.Seq[sf.Event] { return expandAssistantChunkRun(r) }

// IsReleasedAssistantChunkRun tests whether a compact migration item is a
// released packed Assistant row.
func IsReleasedAssistantChunkRun(run sf.EventRun) (*ReleasedAssistantChunkRun, bool) {
	r, ok := run.(*ReleasedAssistantChunkRun)
	return r, ok && run.RunType() == "released-assistant-chunks"
}

// ReleasedCodec is the frozen physical JSON codec for released v0 or v1.
type ReleasedCodec struct{ version int }

// ReleasedV0SessionFormatCodec is the frozen physical JSON codec for the released v0 layout.
var ReleasedV0SessionFormatCodec sf.Codec = &ReleasedCodec{version: 0}

// ReleasedV1SessionFormatCodec is the frozen physical JSON codec for the shared-layout released v1 format.
var ReleasedV1SessionFormatCodec sf.Codec = &ReleasedCodec{version: 1}

// Version returns the codec's format version.
func (c *ReleasedCodec) Version() int { return c.version }

// DecodeHeader decodes one physical header into logical metadata.
func (c *ReleasedCodec) DecodeHeader(value sf.Value) (sf.Header, error) {
	header, _, err := decodePhysicalHeader(value, c.version)
	return header, err
}

// CreateDecoder creates one row-at-a-time decoder.
func (c *ReleasedCodec) CreateDecoder(headerValue sf.Value, recovery sf.Recovery) (sf.ArtifactDecoder, error) {
	header, inherited, err := decodePhysicalHeader(headerValue, c.version)
	if err != nil {
		return nil, err
	}
	return &releasedDecoder{header: header, inherited: inherited, scanner: rowScanner{recoverable: recovery == sf.RecoveryRecoverable}}, nil
}

type releasedDecoder struct {
	header    sf.Header
	inherited int
	scanner   rowScanner
}

func (d *releasedDecoder) Header() sf.Header { return d.header }
func (d *releasedDecoder) HeaderInheritedEventCount() sf.OptionalCount {
	return sf.Count(d.inherited)
}
func (d *releasedDecoder) DecodeRow(rowValue sf.Value, context sf.MigrationContext) error {
	return d.scanner.decodeRow(rowValue, context)
}
func (d *releasedDecoder) Finish(_ sf.MigrationContext) (int, error) {
	if err := d.scanner.finish(d.inherited); err != nil {
		return 0, err
	}
	return d.inherited, nil
}

type rowScanner struct {
	recoverable bool
	rowIndex    int
	eventCount  int
	issue       error
}

func (s *rowScanner) decodeRow(rowValue sf.Value, context sf.MigrationContext) error {
	currentRow := s.rowIndex
	s.rowIndex++
	packed := false
	var event sf.Event
	var run *ReleasedAssistantChunkRun
	err := func() (err error) {
		defer catch(&err)
		r := record(rowValue, fmt.Sprintf("released Session row %d", currentRow))
		if typ, ok := r.At("type").(string); ok && packedTags[typ] {
			packed = true
			run = must(decodePackedRun(r, typ, currentRow))
		} else {
			event = must(decodeEvent(r, currentRow))
		}
		return nil
	}()
	if err != nil {
		current := err
		if !sf.IsSessionFormatError(err) {
			current = &sf.Error{Message: fmt.Sprintf("released Session row %d is malformed", currentRow), Cause: err}
		}
		if !s.recoverable {
			return current
		}
		if s.issue == nil {
			s.issue = current
		}
		return nil
	}
	if s.issue != nil {
		if !packed && sf.EventType(event) == "turn/end" {
			return s.issue
		}
		return nil
	}
	var seq sf.Value
	if packed {
		seq = float64(run.First)
	} else {
		seq = event.At("seq")
	}
	if !sf.StrictEqual(seq, s.eventCount) {
		gap := sf.Errorf("released Session row %d has seq gap (expected %d, got %s)", currentRow, s.eventCount, jsString(seq))
		if !s.recoverable {
			return gap
		}
		s.issue = gap
		if !packed && sf.EventType(event) == "turn/end" {
			return gap
		}
		return nil
	}
	if packed {
		s.eventCount += run.Count
		return context.EmitRun(run)
	}
	s.eventCount++
	return context.EmitEvent(event)
}

func (s *rowScanner) finish(inheritedEventCount int) error {
	if inheritedEventCount > s.eventCount {
		return sf.Errorf("Session inheritedEventCount exceeds its event count")
	}
	return nil
}

func decodePhysicalHeader(value sf.Value, version int) (header sf.Header, inherited int, err error) {
	defer catch(&err)
	label := fmt.Sprintf("released v%d physical header", version)
	source := must(sf.SnapshotSessionFormatJson(value, label))
	r := record(source, label)
	keys(r, physicalHeaderRequired, physicalHeaderOptional, label)
	if r.At("type") != "session" || !sf.StrictEqual(r.At("version"), version) {
		throwf("expected released v%d physical Session header", version)
	}
	if _, ok := r.At("id").(string); !ok {
		throwf("released v%d header id must be a string", version)
	}
	createdAt := must(sf.SessionFormatCount(r.At("createdAt"), fmt.Sprintf("released v%d header createdAt", version)))
	delegationDepth := must(sf.SessionFormatCount(r.At("delegationDepth"), fmt.Sprintf("released v%d header delegationDepth", version)))
	seedLength := 0
	if !undef(r.At("seedLength")) {
		seedLength = must(sf.SessionFormatCount(r.At("seedLength"), fmt.Sprintf("released v%d header seedLength", version)))
	}
	for _, key := range []string{"cwd", "parentSession", "agentPreset"} {
		if v := r.At(key); !undef(v) {
			if _, ok := v.(string); !ok {
				throwf("released v%d header %s must be a string", version, key)
			}
		}
	}
	if origin := r.At("origin"); !undef(origin) && origin != "subagent" {
		throwf("released v%d header origin must be \"subagent\"", version)
	}
	header = sf.NewObject(
		"version", version,
		"id", r.At("id"),
		"createdAt", createdAt,
		"cwd", r.At("cwd"),
		"parentSession", r.At("parentSession"),
		"isSeeded", !undef(r.At("seedLength")),
		"origin", r.At("origin"),
		"delegationDepth", delegationDepth,
		"agentPreset", r.At("agentPreset"),
	)
	check(AssertReleasedSessionFormatHeader(header, version))
	return header, seedLength, nil
}

func decodeEvent(r *sf.Object, rowIndex int) (sf.Event, error) {
	if !undef(r.At("sourceEventSeqs")) {
		seq, err := sf.SessionFormatCount(r.At("seq"), fmt.Sprintf("released Session row %d seq", rowIndex))
		if err != nil {
			return nil, err
		}
		ranges, err := decodeSeqRanges(r.At("sourceEventSeqs"), seq)
		if err != nil {
			return nil, err
		}
		return r.With("sourceEventSeqs", ranges), nil
	}
	return r, nil
}

func decodePackedRun(row *sf.Object, typ string, rowIndex int) (run *ReleasedAssistantChunkRun, err error) {
	defer catch(&err)
	label := fmt.Sprintf("released %s row %d", typ, rowIndex)
	keys(row, []string{"type", "seq0", "time0", "data"}, nil, label)
	seq0 := must(sf.SessionFormatCount(row.At("seq0"), label+" seq0"))
	time0 := must(sf.SessionFormatSafeInteger(row.At("time0"), label+" time0"))
	data := record(row.At("data"), label+" data")
	isTool := typ == "tool-call-chunks"
	if isTool {
		keys(data, []string{"turn", "step", "index", "id", "dt", "args"}, []string{"name"}, label+" data")
	} else {
		keys(data, []string{"turn", "step", "index", "dt", "texts"}, nil, label+" data")
	}
	payloadKey := "texts"
	if isTool {
		payloadKey = "args"
	}
	payload, ok := sf.AsArray(data.At(payloadKey))
	if !ok || len(payload) == 0 || !allStrings(payload) {
		throwf("%s payload must be a non-empty string array", label)
	}
	gaps, ok := sf.AsArray(data.At("dt"))
	if !ok || len(gaps) != len(payload)-1 {
		throwf("%s dt length must match its payload", label)
	}
	lastTime := time0
	for _, gap := range gaps {
		validGap := must(sf.SessionFormatSafeInteger(gap, label+" dt member"))
		lastTime = must(sf.SessionFormatSafeInteger(float64(lastTime)+float64(validGap), label+" member time"))
	}
	turn := must(sf.SessionFormatCount(data.At("turn"), label+" turn"))
	step := must(sf.SessionFormatCount(data.At("step"), label+" step"))
	chunkIndex := must(sf.SessionFormatCount(data.At("index"), label+" index"))
	if isTool {
		id, idOK := data.At("id").(string)
		_, nameOK := data.At("name").(string)
		if !idOK || len(id) == 0 || (!undef(data.At("name")) && !nameOK) {
			throwf("%s id and optional name must be strings", label)
		}
	}
	lastSeq := must(sf.SessionFormatCount(float64(seq0+len(payload)-1), label+" final seq"))
	var stream *sf.Object
	if isTool {
		stream = sf.NewObject(
			"type", typ, "time0", time0, "index", chunkIndex, "dt", gaps, "id", data.At("id"),
			"name", data.At("name"), "args", payload,
		)
	} else {
		stream = sf.NewObject("type", typ, "time0", time0, "index", chunkIndex, "dt", gaps, "texts", payload)
	}
	return &ReleasedAssistantChunkRun{
		First: seq0, Count: len(payload), Turn: turn, Step: step,
		LastSeq: lastSeq, LastTime: lastTime, Stream: stream,
	}, nil
}

func allStrings(values []sf.Value) bool {
	for _, v := range values {
		if _, ok := v.(string); !ok {
			return false
		}
	}
	return true
}

func expandAssistantChunkRun(run *ReleasedAssistantChunkRun) iter.Seq[sf.Event] {
	return func(yield func(sf.Event) bool) {
		stream := run.Stream
		gaps, _ := sf.AsArray(stream.At("dt"))
		var members []sf.Value
		if stream.At("type") == "tool-call-chunks" {
			members, _ = sf.AsArray(stream.At("args"))
		} else {
			members, _ = sf.AsArray(stream.At("texts"))
		}
		t, _ := sf.AsNumber(stream.At("time0"))
		for index, member := range members {
			if index > 0 {
				gap, _ := sf.AsNumber(gaps[index-1])
				t += gap
			}
			var chunk *sf.Object
			switch stream.At("type") {
			case "text-chunks":
				chunk = sf.NewObject("type", "text-delta", "index", stream.At("index"), "text", member)
			case "reasoning-chunks":
				chunk = sf.NewObject("type", "reasoning-delta", "index", stream.At("index"), "text", member)
			default:
				chunk = sf.NewObject(
					"type", "tool-call-delta", "index", stream.At("index"), "id", stream.At("id"),
					"name", stream.At("name"), "argumentsDelta", member,
				)
			}
			event := sf.NewObject(
				"type", "assistant/chunk",
				"seq", run.First+index,
				"time", t,
				"data", sf.NewObject("turn", run.Turn, "step", run.Step, "chunk", chunk),
			)
			if !yield(event) {
				return
			}
		}
	}
}

func decodeSeqRanges(value sf.Value, maxEntries int) ([]sf.Value, error) {
	list, ok := sf.AsArray(value)
	if !ok {
		return nil, sf.Errorf("sourceEventSeqs must be an array")
	}
	output := []int{}
	hasRange := false
	for _, entry := range list {
		if _, isNumber := entry.(float64); isNumber {
			if len(output) >= maxEntries {
				return nil, sf.Errorf("sourceEventSeqs exceeds its event seq")
			}
			n, err := sf.SessionFormatCount(entry, "sourceEventSeqs member")
			if err != nil {
				return nil, err
			}
			output = append(output, n)
			continue
		}
		pair, ok := sf.AsArray(entry)
		if !ok || len(pair) != 2 {
			return nil, sf.Errorf("sourceEventSeqs range must be a [start, end] pair")
		}
		start, err := sf.SessionFormatCount(pair[0], "sourceEventSeqs range start")
		if err != nil {
			return nil, err
		}
		end, err := sf.SessionFormatCount(pair[1], "sourceEventSeqs range end")
		if err != nil {
			return nil, err
		}
		if end < start || end-start+1 > maxEntries-len(output) {
			return nil, sf.Errorf("sourceEventSeqs range exceeds its event seq")
		}
		for seq := start; seq <= end; seq++ {
			output = append(output, seq)
		}
		hasRange = true
	}
	if hasRange {
		for i := 1; i < len(output); i++ {
			if output[i] <= output[i-1] {
				return nil, sf.Errorf("sourceEventSeqs ranges must be strictly increasing")
			}
		}
	}
	out := make([]sf.Value, len(output))
	for i, n := range output {
		out[i] = float64(n)
	}
	return out, nil
}
