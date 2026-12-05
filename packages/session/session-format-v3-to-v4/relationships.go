// Port of DSH packages/session/session-format-v3-to-v4/src/relationships.ts.
//
// Mandatory native V4 relationships; incomplete tails retain their open transactions.

package sessionformatv3tov4

import (
	"fmt"
	"slices"
	"strings"

	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
)

var relationshipSurfaceTypes = map[string]bool{
	"system/message": true, "user/message": true, "developer/message": true, "assistant/message": true, "tool/result": true,
}

var relationshipStepEventTypes = map[string]bool{"system/message": true, "developer/message": true, "assistant/attempt": true}

var relationshipTypes = func() map[string]bool {
	out := map[string]bool{}
	for k := range relationshipSurfaceTypes {
		out[k] = true
	}
	for k := range relationshipStepEventTypes {
		out[k] = true
	}
	for _, k := range []string{
		"turn/start", "turn/end", "step/start", "step/end",
		"tool/call", "request/header", "request/context", "tool/ptc-dispatch-start", "tool/ptc-dispatch",
		"llm/retry", "llm/retry-started", "session/title", "session/title-llm-request", "command/run",
		"command/done", "compaction/start", "compaction/summary", "compaction/end", "compaction/prune", "session/end-seed",
	} {
		out[k] = true
	}
	return out
}()

func relRecord(value sf.Value, subject string) (*sf.Object, error) {
	o, ok := sf.AsObject(value)
	if !ok {
		return nil, sf.Errorf("%s requires an object", subject)
	}
	return o, nil
}

func relText(value sf.Value, subject string) (string, error) {
	s, ok := value.(string)
	if !ok || s == "" {
		return "", sf.Errorf("%s requires a nonempty string", subject)
	}
	return s, nil
}

func relArray(value sf.Value, subject string) ([]sf.Value, error) {
	a, ok := sf.AsArray(value)
	if !ok {
		return nil, sf.Errorf("%s requires an array", subject)
	}
	return a, nil
}

func relEarlier(value sf.Value, seq int, subject string) (int, error) {
	coordinate, err := sf.SessionFormatCount(value, subject)
	if err != nil {
		return 0, err
	}
	if coordinate >= seq {
		return 0, sf.Errorf("%s must name an earlier event", subject)
	}
	return coordinate, nil
}

type toolState struct {
	name      sf.Value
	arguments sf.Value
	started   bool
}

type compactionState struct {
	id         string
	command    sf.Value
	turn       *int
	seq        int
	summarized bool
}

type dispatchState struct {
	data    *sf.Object
	settled bool
}

// relationships is one native artifact's lifecycle state; no state survives between reads.
type relationships struct {
	artifact        *sf.Artifact
	knownEventTypes map[string]bool
	turn            *int
	step            *int
	nextTurn        int
	nextStep        int
	provider        sf.Value
	surface         []int
	protectedHead   *int
	compaction      *compactionState
	toolOrder       []string
	tools           map[string]*toolState
	dispatches      map[string]*dispatchState
	retries         []*sf.Object
	startedRetries  map[string]bool
	commands        map[string]bool
	orphans         map[int]bool
}

func newRelationships(artifact *sf.Artifact, knownEventTypes map[string]bool) *relationships {
	r := &relationships{
		artifact: artifact, knownEventTypes: knownEventTypes, nextTurn: 1, nextStep: 1,
		provider: sf.Undefined, tools: map[string]*toolState{}, dispatches: map[string]*dispatchState{},
		startedRetries: map[string]bool{}, commands: map[string]bool{}, orphans: map[int]bool{},
	}
	var start *int
	for _, event := range artifact.Events {
		typ := sf.EventType(event)
		if !knownEventTypes[typ] {
			continue
		}
		if typ == "compaction/start" {
			start = intPtr(sf.EventSeq(event))
		}
		if typ == "compaction/end" {
			start = nil
		}
		if typ == "session/end-seed" {
			if start != nil {
				r.orphans[*start] = true
			}
			start = nil
		}
	}
	return r
}

func (r *relationships) requireTurn(typ string) error {
	if r.turn == nil {
		return sf.Errorf("%s is outside an open turn", typ)
	}
	return nil
}

func (r *relationships) requireStep(event sf.Event, data *sf.Object) error {
	if r.turn == nil || r.step == nil || !numEq(data.At("turn"), *r.turn) || !numEq(data.At("step"), *r.step) {
		return sf.Errorf("%s does not match an open turn and step", sf.EventType(event))
	}
	return nil
}

func (r *relationships) setTool(id string, state *toolState) {
	if _, ok := r.tools[id]; !ok {
		r.toolOrder = append(r.toolOrder, id)
	}
	r.tools[id] = state
}

func (r *relationships) deleteTool(id string) {
	if _, ok := r.tools[id]; !ok {
		return
	}
	delete(r.tools, id)
	r.toolOrder = slices.DeleteFunc(r.toolOrder, func(s string) bool { return s == id })
}

func (r *relationships) clearTools() {
	r.tools = map[string]*toolState{}
	r.toolOrder = nil
}

func (r *relationships) closeTools(typ string) error {
	if len(r.tools) != 0 {
		return sf.Errorf("%s leaves unresolved tool call %s", typ, r.toolOrder[0])
	}
	r.clearTools()
	return nil
}

func (r *relationships) developer(event sf.Event, data *sf.Object) error {
	if sf.IsUndefined(data.At("headerSeq")) {
		return nil
	}
	headerSeq, err := relEarlier(data.At("headerSeq"), sf.EventSeq(event), "developer/message headerSeq")
	if err != nil {
		return err
	}
	var headerEvent sf.Event
	if headerSeq < len(r.artifact.Events) {
		headerEvent = r.artifact.Events[headerSeq]
	}
	if headerEvent == nil || sf.EventType(headerEvent) != "request/header" {
		return sf.Errorf("developer/message headerSeq must reference an earlier request/header")
	}
	if !r.knownEventTypes[sf.EventType(headerEvent)] {
		return sf.Errorf("developer/message headerSeq must reference a known request/header")
	}
	headerData, err := relRecord(headerEvent.At("data"), "request/header data")
	if err != nil {
		return err
	}
	requestHeader, err := relRecord(headerData.At("header"), "request header")
	if err != nil {
		return err
	}
	tools := requestHeader.At("tools")
	message, err := relRecord(data.At("message"), "developer message")
	if err != nil {
		return err
	}
	content, err := relArray(message.At("content"), "developer content")
	if err != nil {
		return err
	}
	for _, value := range content {
		block, ok := sf.AsObject(value)
		if !ok || block.At("type") != "tool-addition" {
			continue
		}
		toolName := block.At("toolName")
		var definitions []*sf.Object
		if list, ok := sf.AsArray(tools); ok {
			for _, tool := range list {
				if t, ok := sf.AsObject(tool); ok && sf.StrictEqual(t.At("name"), toolName) {
					definitions = append(definitions, t)
				}
			}
		}
		if len(definitions) != 1 {
			return sf.Errorf("developer/message tool-addition \"%s\" must name exactly one tool in headerSeq %d", jsString(toolName), headerSeq)
		}
		definition := definitions[0]
		if sf.TypeOf(definition.At("description")) != "string" || !isObject(definition.At("parameters")) {
			return sf.Errorf("developer/message tool-addition \"%s\" requires a complete tool definition in headerSeq %d", jsString(toolName), headerSeq)
		}
	}
	return nil
}

func (r *relationships) foldSurface(event sf.Event) error {
	typ := sf.EventType(event)
	seq := sf.EventSeq(event)
	if !relationshipSurfaceTypes[typ] {
		return nil
	}
	if typ == "system/message" && len(r.surface) > 0 && r.protectedHead == nil {
		return sf.Errorf("system/message requires a protected first surface head")
	}
	if event.At("surfaceOp") == "append" {
		if typ == "system/message" && len(r.surface) == 0 {
			r.protectedHead = intPtr(seq)
		}
		r.surface = append(r.surface, seq)
		return nil
	}
	operation, err := relRecord(event.At("surfaceOp"), typ+" surfaceOp")
	if err != nil {
		return err
	}
	startSeq, err := relEarlier(operation.At("startSeq"), seq, "replacement start")
	if err != nil {
		return err
	}
	first := slices.Index(r.surface, startSeq)
	endSeq, err := relEarlier(operation.At("endSeq"), seq, "replacement end")
	if err != nil {
		return err
	}
	last := slices.Index(r.surface, endSeq)
	if first < 0 || last < first {
		return sf.Errorf("%s replacement range is not on the current surface", typ)
	}
	removed := slices.Clone(r.surface[first : last+1])
	sources, err := relArray(event.At("sourceEventSeqs"), "replacement sourceEventSeqs")
	if err != nil {
		return err
	}
	for _, s := range removed {
		if !includesValue(sources, float64(s)) {
			return sf.Errorf("replacement sourceEventSeqs omit a shadowed surface node")
		}
	}
	if r.protectedHead != nil && slices.Contains(removed, *r.protectedHead) {
		if typ != "system/message" || len(removed) != 1 {
			return sf.Errorf("surface replacement cannot shadow the protected system head")
		}
		r.protectedHead = intPtr(seq)
	}
	r.surface = slices.Replace(r.surface, first, first+len(removed), seq)
	return nil
}

func (r *relationships) tool(event sf.Event, data *sf.Object) error {
	typ := sf.EventType(event)
	if typ == "tool/result" && event.At("surfaceOp") != "append" {
		return r.requireTurn(typ)
	}
	if err := r.requireStep(event, data); err != nil {
		return err
	}
	if typ == "assistant/message" {
		message, err := relRecord(data.At("message"), "assistant message")
		if err != nil {
			return err
		}
		content, err := relArray(message.At("content"), "assistant content")
		if err != nil {
			return err
		}
		for _, value := range content {
			block, err := relRecord(value, "assistant content block")
			if err != nil {
				return err
			}
			if block.At("type") != "tool-call" {
				continue
			}
			id, err := relText(block.At("id"), "tool call id")
			if err != nil {
				return err
			}
			if _, ok := r.tools[id]; ok {
				return sf.Errorf("assistant/message repeats advertised tool call %s", id)
			}
			r.setTool(id, &toolState{name: block.At("name"), arguments: block.At("arguments")})
		}
		return nil
	}
	var message *sf.Object
	if typ == "tool/result" {
		var err error
		if message, err = relRecord(data.At("message"), "tool result message"); err != nil {
			return err
		}
	}
	idValue := data.At("callId")
	if message != nil {
		idValue = message.At("toolCallId")
	}
	id, err := relText(idValue, "tool call id")
	if err != nil {
		return err
	}
	pending, ok := r.tools[id]
	if !ok {
		return sf.Errorf("%s %s has no advertised tool lifecycle", typ, id)
	}
	if message == nil {
		if pending.started || !sf.StrictEqual(pending.name, data.At("name")) || !sf.StrictEqual(pending.arguments, data.At("arguments")) {
			return sf.Errorf("tool/call %s does not match one advertised tool call", id)
		}
		pending.started = true
	} else {
		if !pending.started {
			repaired, err := notStartedRepair(event, data, message, id)
			if err != nil {
				return err
			}
			if !repaired {
				return sf.Errorf("tool/result %s is not the exact TOOL_NOT_STARTED repair", id)
			}
		}
		r.deleteTool(id)
	}
	return nil
}

func (r *relationships) dispatch(event sf.Event, data *sf.Object) error {
	typ := sf.EventType(event)
	if err := r.requireTurn(typ); err != nil {
		return err
	}
	id, err := relText(data.At("subCallId"), "PTC subCallId")
	if err != nil {
		return err
	}
	root, err := relText(data.At("rootCallId"), "PTC rootCallId")
	if err != nil {
		return err
	}
	parent, err := relText(data.At("parentCallId"), "PTC parentCallId")
	if err != nil {
		return err
	}
	existing := r.dispatches[id]
	if existing != nil && existing.data.At("rootCallId") != root {
		return sf.Errorf("PTC dispatch changes its rootCallId")
	}
	if parent != root {
		p := r.dispatches[parent]
		if p == nil || p.data.At("rootCallId") != root {
			return sf.Errorf("PTC parentCallId does not belong to rootCallId")
		}
	}
	if typ == "tool/ptc-dispatch-start" {
		if existing != nil {
			return sf.Errorf("PTC dispatch repeats subCallId")
		}
		r.dispatches[id] = &dispatchState{data: data}
		return nil
	}
	if existing == nil || existing.settled {
		return sf.Errorf("PTC dispatch has no unique start")
	}
	for _, key := range []string{"rootCallId", "parentCallId", "name", "arguments"} {
		if !sf.DeepEqual(existing.data.At(key), data.At(key)) {
			return sf.Errorf("PTC dispatch does not match its start")
		}
	}
	existing.settled = true
	return nil
}

func (r *relationships) retry(event sf.Event, data *sf.Object) error {
	id, err := relText(data.At("retryId"), "retryId")
	if err != nil {
		return err
	}
	attempt, err := sf.SessionFormatCount(data.At("retry"), "retry")
	if err != nil {
		return err
	}
	if sf.EventType(event) == "llm/retry-started" {
		var scheduled *sf.Object
		for _, item := range r.retries {
			if item.At("retryId") == id && numEq(item.At("retry"), attempt) {
				scheduled = item
				break
			}
		}
		if scheduled == nil {
			return sf.Errorf("llm/retry-started pairs no prior scheduled attempt")
		}
		if !sf.StrictEqual(scheduled.At("turn"), data.At("turn")) || !sf.StrictEqual(scheduled.At("step"), data.At("step")) {
			return sf.Errorf("llm/retry-started changes scheduled coordinates")
		}
		key := sf.Stringify(sf.Arr(id, attempt))
		if r.startedRetries[key] {
			return sf.Errorf("llm/retry-started repeats one scheduled attempt")
		}
		r.startedRetries[key] = true
		return nil
	}
	step := r.nextStep - 1
	if r.step != nil {
		step = *r.step
	}
	if r.turn == nil || !numEq(data.At("turn"), *r.turn) || !numEq(data.At("step"), step) {
		return sf.Errorf("llm/retry does not match the current turn and step")
	}
	if !sf.StrictEqual(data.At("provider"), r.provider) {
		return sf.Errorf("llm/retry provider does not match the open request/header")
	}
	var prior *sf.Object
	for i := len(r.retries) - 1; i >= 0; i-- {
		item := r.retries[i]
		match := true
		for _, key := range []string{"turn", "step", "provider", "policyKey"} {
			if !sf.StrictEqual(item.At(key), data.At(key)) {
				match = false
				break
			}
		}
		if match {
			prior = item
			break
		}
	}
	expected := 1
	if prior != nil {
		priorRetry, err := sf.SessionFormatCount(prior.At("retry"), "prior retry")
		if err != nil {
			return err
		}
		expected = priorRetry + 1
	}
	if attempt != expected {
		return sf.Errorf("llm/retry skips its policy attempt sequence")
	}
	if prior == nil {
		for _, item := range r.retries {
			if item.At("retryId") == id {
				return sf.Errorf("llm/retry must keep one retryId per policy chain")
			}
		}
	} else if prior.At("retryId") != id {
		return sf.Errorf("llm/retry must keep one retryId per policy chain")
	}
	r.retries = append(r.retries, data)
	return nil
}

func (r *relationships) compact(event sf.Event, data *sf.Object) error {
	typ := sf.EventType(event)
	if typ == "compaction/prune" || typ == "compaction/summary" {
		if err := r.span(event, data); err != nil {
			return err
		}
	}
	if typ == "compaction/prune" {
		return nil
	}
	if typ == "compaction/start" {
		if r.compaction != nil {
			return sf.Errorf("compaction/start overlaps an open compaction")
		}
		var owner *int
		if data.At("turn") != nil {
			n, err := sf.SessionFormatCount(data.At("turn"), "compaction turn")
			if err != nil {
				return err
			}
			owner = intPtr(n)
		}
		if !intPtrEq(owner, r.turn) {
			return sf.Errorf("compaction/start does not match the open turn")
		}
		id, err := relText(data.At("compactionId"), "compactionId")
		if err != nil {
			return err
		}
		r.compaction = &compactionState{id: id, command: data.At("sourceCommandId"), turn: owner, seq: sf.EventSeq(event)}
		return nil
	}
	current, err := r.compactionOwner(data, typ)
	if err != nil {
		return err
	}
	if !intPtrEq(current.turn, r.turn) {
		return sf.Errorf("%s does not match the open turn", typ)
	}
	if typ == "compaction/summary" {
		if current.summarized {
			return sf.Errorf("compaction/summary repeats")
		}
		current.summarized = true
	} else {
		if !sf.StrictEqual(data.At("turn"), intPtrValue(current.turn)) {
			return sf.Errorf("compaction/end changes its owner turn")
		}
		if sf.IsUndefined(data.At("error")) && !current.summarized {
			return sf.Errorf("successful compaction/end requires one summary")
		}
		r.compaction = nil
	}
	return nil
}

func (r *relationships) compactionOwner(data *sf.Object, subject string) (*compactionState, error) {
	if r.compaction == nil || data.At("compactionId") != r.compaction.id || !sf.StrictEqual(r.compaction.command, data.At("sourceCommandId")) {
		return nil, sf.Errorf("%s has no matching compaction/start", subject)
	}
	return r.compaction, nil
}

func (r *relationships) span(event sf.Event, data *sf.Object) error {
	seq := sf.EventSeq(event)
	rng, err := relRecord(data.At("shadowedRange"), "compaction shadowedRange")
	if err != nil {
		return err
	}
	startSeq, err := relEarlier(rng.At("start"), seq, "compaction range start")
	if err != nil {
		return err
	}
	start := slices.Index(r.surface, startSeq)
	endSeq, err := relEarlier(rng.At("end"), seq, "compaction range end")
	if err != nil {
		return err
	}
	end := slices.Index(r.surface, endSeq)
	seqs, err := relArray(data.At("shadowedSeqs"), "compaction shadowedSeqs")
	if err != nil {
		return err
	}
	if start < 0 || end < start || !surfaceEqual(r.surface[start:end+1], seqs) {
		return sf.Errorf("%s shadowedSeqs do not name an exact current surface span", sf.EventType(event))
	}
	if r.protectedHead != nil && includesValue(seqs, float64(*r.protectedHead)) {
		return sf.Errorf("compaction cannot shadow the protected system head")
	}
	return nil
}

func surfaceEqual(surface []int, seqs []sf.Value) bool {
	if len(surface) != len(seqs) {
		return false
	}
	for i, s := range surface {
		if !numEq(seqs[i], s) {
			return false
		}
	}
	return true
}

func (r *relationships) accept(event sf.Event) error {
	typ := sf.EventType(event)
	if !r.knownEventTypes[typ] || !relationshipTypes[typ] {
		return nil
	}
	data, err := relRecord(event.At("data"), typ)
	if err != nil {
		return err
	}
	if relationshipStepEventTypes[typ] {
		if err := r.requireStep(event, data); err != nil {
			return err
		}
	}
	if strings.HasPrefix(typ, "turn/") && r.compaction != nil && !r.orphans[r.compaction.seq] {
		return sf.Errorf("%s crosses an open compaction", typ)
	}
	if err := r.foldSurface(event); err != nil {
		return err
	}
	switch typ {
	case "turn/start":
		if r.turn != nil || !numEq(data.At("turn"), r.nextTurn) {
			return sf.Errorf("turn/start does not open the expected turn")
		}
		r.turn = intPtr(r.nextTurn)
		r.nextStep = 1
		r.clearTools()
	case "turn/end":
		if r.turn == nil || !numEq(data.At("turn"), *r.turn) || r.step != nil {
			return sf.Errorf("turn/end does not match the open turn with no open step")
		}
		if err := r.closeTools(typ); err != nil {
			return err
		}
		r.turn = nil
		r.nextTurn++
	case "step/start":
		if r.turn == nil || !numEq(data.At("turn"), *r.turn) || r.step != nil || !numEq(data.At("step"), r.nextStep) {
			return sf.Errorf("step/start does not match the open turn and next step")
		}
		r.step = intPtr(r.nextStep)
	case "step/end":
		if err := r.requireStep(event, data); err != nil {
			return err
		}
		if err := r.closeTools(typ); err != nil {
			return err
		}
		r.step = nil
		r.nextStep++
	case "assistant/message", "tool/call", "tool/result":
		return r.tool(event, data)
	case "developer/message":
		return r.developer(event, data)
	case "request/header":
		if err := r.requireTurn(typ); err != nil {
			return err
		}
		header, err := relRecord(data.At("header"), "request header")
		if err != nil {
			return err
		}
		config, err := relRecord(header.At("config"), "request config")
		if err != nil {
			return err
		}
		r.provider = config.At("provider")
	case "request/context":
		return r.requireTurn(typ)
	case "tool/ptc-dispatch-start", "tool/ptc-dispatch":
		return r.dispatch(event, data)
	case "llm/retry", "llm/retry-started":
		return r.retry(event, data)
	case "session/title", "session/title-llm-request":
		return titleSources(r.artifact.Events, event, data, r.knownEventTypes)
	case "command/run":
		id, err := relText(data.At("commandId"), "commandId")
		if err != nil {
			return err
		}
		if r.commands[id] {
			return sf.Errorf("command/run repeats commandId %s", id)
		}
		r.commands[id] = true
	case "command/done":
		id, err := relText(data.At("commandId"), "commandId")
		if err != nil {
			return err
		}
		if !r.commands[id] {
			return sf.Errorf("command/done has no prior command/run")
		}
		if !sf.IsUndefined(data.At("sourceEventSeq")) {
			index, err := relEarlier(data.At("sourceEventSeq"), sf.EventSeq(event), "command sourceEventSeq")
			if err != nil {
				return err
			}
			sourceType := ""
			if index < len(r.artifact.Events) {
				sourceType = sf.EventType(r.artifact.Events[index])
			}
			if data.At("kind") != "success" || sourceType == "command/run" || sourceType == "command/done" {
				return sf.Errorf("command/done has invalid sourceEventSeq")
			}
		}
	case "compaction/start", "compaction/summary", "compaction/end", "compaction/prune":
		return r.compact(event, data)
	case "user/message":
		source, err := relRecord(data.At("source"), "user message source")
		if err != nil {
			return err
		}
		if event.At("surfaceOp") != "append" && source.At("kind") == "compact-checkpoint" {
			if _, err := r.compactionOwner(source, "compaction checkpoint"); err != nil {
				return err
			}
		}
	case "session/end-seed":
		r.compaction = nil
	}
	return nil
}

const interruptedToolText = "The tool call was interrupted before the Harness recorded it as started. Retry it if it is still needed."

func notStartedRepair(event sf.Event, data, message *sf.Object, callID string) (bool, error) {
	errorValue, err := relRecord(data.At("error"), "not-started error")
	if err != nil {
		return false, err
	}
	if errorValue.At("name") != "ToolNotStartedError" || errorValue.At("code") != "TOOL_NOT_STARTED" ||
		message.At("isError") != true || !sf.IsUndefined(event.At("sourceEventSeqs")) {
		return false, nil
	}
	id, err := relText(message.At("id"), "not-started message id")
	if err != nil {
		return false, err
	}
	// Fork-specific fields and identity are checked by assertV4ForkResult before relationships.
	if strings.HasPrefix(id, fmt.Sprintf("forked-tool-result-%s-", callID)) {
		return true, nil
	}
	prefix := fmt.Sprintf("interrupted-tool-result-%s-", callID)
	suffix := ""
	if len(id) > len(prefix) {
		suffix = id[len(prefix):]
	}
	content, err := relArray(message.At("content"), "not-started content")
	if err != nil {
		return false, err
	}
	if !strings.HasPrefix(id, prefix) {
		return false, nil
	}
	if _, ok := safeDecimal(suffix); !ok {
		return false, nil
	}
	if len(content) != 1 {
		return false, nil
	}
	block, ok := sf.AsObject(content[0])
	return ok && block.At("type") == "text" && block.At("text") == interruptedToolText, nil
}

func titleSources(events []sf.Event, event sf.Event, data *sf.Object, knownEventTypes map[string]bool) error {
	typ := sf.EventType(event)
	references, err := relArray(data.At("messageSeqs"), "title messageSeqs")
	if err != nil {
		return err
	}
	if typ == "session/title" {
		source, err := relRecord(data.At("source"), "title source")
		if err != nil {
			return err
		}
		if (len(references) == 0) != (source.At("kind") == "user") {
			return sf.Errorf("session/title messageSeqs must be empty exactly for a user title")
		}
	}
	seen := map[int]bool{}
	for _, value := range references {
		seq, err := relEarlier(value, sf.EventSeq(event), "title messageSeqs")
		if err != nil {
			return err
		}
		invalid := seen[seq] || seq >= len(events)
		if !invalid {
			source := events[seq]
			invalid = sf.EventType(source) != "user/message" || !knownEventTypes[sf.EventType(source)]
			if !invalid {
				input, err := relRecord(source.At("data"), "title input")
				if err != nil {
					return err
				}
				inputSource, err := relRecord(input.At("source"), "title input source")
				if err != nil {
					return err
				}
				invalid = inputSource.At("kind") != "user"
			}
		}
		if invalid {
			return sf.Errorf("%s messageSeqs must cite distinct earlier human user/message events", typ)
		}
		seen[seq] = true
	}
	if typ != "session/title-llm-request" {
		return nil
	}
	messages, err := relArray(data.At("messages"), "title messages")
	if err != nil {
		return err
	}
	var first sf.Value = sf.Undefined
	if len(messages) > 0 {
		first = messages[0]
	}
	message, err := relRecord(first, "title message")
	if err != nil {
		return err
	}
	content, err := relArray(message.At("content"), "title content")
	if err != nil {
		return err
	}
	var block sf.Value = sf.Undefined
	if len(content) > 0 {
		block = content[0]
	}
	if len(references) == 0 || len(messages) != 1 || message.At("role") != "user" {
		return sf.Errorf("session/title-llm-request messages do not represent messageSeqs")
	}
	titleSource, err := relRecord(message.At("source"), "title source")
	if err != nil {
		return err
	}
	b, ok := sf.AsObject(block)
	if titleSource.At("kind") != "dsh-session-title-llm" || len(content) != 1 || !ok || b.At("type") != "text" {
		return sf.Errorf("session/title-llm-request messages do not represent messageSeqs")
	}
	return nil
}

// AssertV4LifecycleRelationships validates native V4 lifecycle and ownership
// facts without rewriting any event.
func AssertV4LifecycleRelationships(artifact *sf.Artifact, knownEventTypes map[string]bool) error {
	state := newRelationships(artifact, knownEventTypes)
	for _, event := range artifact.Events {
		if err := state.accept(event); err != nil {
			return err
		}
	}
	return nil
}
