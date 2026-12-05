// Port of DSH packages/session/session-format-v0-to-v1/src/relationships.ts.

package sessionformatv0tov1

import (
	"fmt"
	"strings"

	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
)

var surfaceTypes = map[string]bool{"user/message": true, "assistant/message": true, "tool/result": true}

type compactionState struct {
	id              sf.Value
	sourceCommandID sf.Value // Undefined when absent
	turn            sf.Value // nil or number
	startSeq        int
	summarized      bool
}

type ptcStart struct {
	root, parent, name sf.Value
	arguments          sf.Value
	settled            bool
}

type toolLifecycle struct {
	name, arguments sf.Value
	state           string
}

// orderedLifecycles mirrors a JavaScript Map (insertion-ordered).
type orderedLifecycles struct {
	keys []string
	m    map[string]*toolLifecycle
}

func (o *orderedLifecycles) get(k string) *toolLifecycle { return o.m[k] }
func (o *orderedLifecycles) has(k string) bool           { _, ok := o.m[k]; return ok }
func (o *orderedLifecycles) set(k string, v *toolLifecycle) {
	if _, ok := o.m[k]; !ok {
		o.keys = append(o.keys, k)
	}
	o.m[k] = v
}
func (o *orderedLifecycles) delete(k string) {
	if _, ok := o.m[k]; !ok {
		return
	}
	delete(o.m, k)
	for i, key := range o.keys {
		if key == k {
			o.keys = append(o.keys[:i:i], o.keys[i+1:]...)
			return
		}
	}
}
func (o *orderedLifecycles) clear() { o.keys = nil; o.m = map[string]*toolLifecycle{} }

// ReleasedRelationshipExtensions are relationship roles added by a later format
// while reusing the released validator.
type ReleasedRelationshipExtensions struct {
	// StepEvents are event types that must occur inside the current open step.
	StepEvents map[string]bool
	// PreservedSourceTitleRequestText: title-request model input was
	// source-validated and preserved across sequence remapping.
	PreservedSourceTitleRequestText bool
	// LegacyInterruptedTurnRestart admits the released resume pattern whose
	// next-turn inbox insert omitted the prior turn/end.
	LegacyInterruptedTurnRestart bool
}

// AssertReleasedArtifactRelationships validates cross-event relationships
// required to construct one current Session safely.
func AssertReleasedArtifactRelationships(artifact *sf.Artifact, extensions ReleasedRelationshipExtensions) (err error) {
	defer catch(&err)
	assertReleasedArtifactRelationships(artifact, extensions)
	return nil
}

func num(v sf.Value) float64 { n, _ := sf.AsNumber(v); return n }

func asStr(v sf.Value) string { s, _ := v.(string); return s }

func assertReleasedArtifactRelationships(artifact *sf.Artifact, extensions ReleasedRelationshipExtensions) {
	var openTurn sf.Value // nil or number
	var openStep sf.Value
	var openStepProvider sf.Value = sf.Undefined
	nextTurn := 1.0
	nextStep := 1.0
	var surface []int
	var openCompaction *compactionState
	staleCompactionStarts := inheritedOrphanCompactionStarts(artifact.Events)
	var retries []sf.Event
	retryStarts := map[string]bool{}
	ptcRoots := map[string]string{}
	ptcStarts := map[string]*ptcStart{}
	toolLifecycles := &orderedLifecycles{m: map[string]*toolLifecycle{}}
	commandRuns := map[string]bool{}

	for _, event := range artifact.Events {
		typ := sf.EventType(event)
		seq := sf.EventSeq(event)
		extensionStepEvent := extensions.StepEvents[typ]
		if _, known := ReleasedV0EventDispositions[typ]; !known && !extensionStepEvent {
			continue
		}
		data := record(event.At("data"), fmt.Sprintf("%s %d data", typ, seq))
		if surfaceTypes[typ] {
			surface = applySurface(surface, event)
		}
		if (typ == "turn/start" || typ == "turn/end") && openCompaction != nil && !staleCompactionStarts[openCompaction.startSeq] {
			throwf("%s crosses an open compaction", typ)
		}
		if extensionStepEvent {
			requireOpenStep(event, data, openTurn, openStep)
			continue
		}
		at := data.At
		switch typ {
		case "turn/start":
			var previous sf.Event
			if seq-1 >= 0 && seq-1 < len(artifact.Events) {
				previous = artifact.Events[seq-1]
			}
			if extensions.LegacyInterruptedTurnRestart && openTurn != nil && openStep == nil &&
				sf.StrictEqual(at("turn"), num(openTurn)+1) && nextTurn == num(openTurn) &&
				previous != nil && sf.EventType(previous) == "agent/inbox/spliced" {
				splice := record(previous.At("data"), fmt.Sprintf("agent/inbox/spliced %d data", sf.EventSeq(previous)))
				if inserted, ok := sf.AsArray(splice.At("inserted")); splice.At("target") == "next-turn" && ok && len(inserted) > 0 {
					openTurn = nil
					nextTurn++
				}
			}
			if openTurn != nil || !sf.StrictEqual(at("turn"), nextTurn) {
				throwf("turn/start %s does not open expected turn %s", sf.Stringify(at("turn")), sf.FormatNumber(nextTurn))
			}
			openTurn = at("turn")
			openStep = nil
			toolLifecycles.clear()
			nextStep = 1
		case "turn/end":
			if !sf.StrictEqual(openTurn, at("turn")) {
				throwf("turn/end %s has no matching open turn", sf.Stringify(at("turn")))
			}
			assertNoUnresolvedTools(toolLifecycles, "turn/end")
			if openStep != nil {
				throwf("turn/end %s crosses an open step", sf.Stringify(at("turn")))
			}
			openTurn = nil
			nextTurn++
		case "step/start":
			if !sf.StrictEqual(openTurn, at("turn")) || openStep != nil || !sf.StrictEqual(at("step"), nextStep) {
				throwf("%s does not match the open turn and next step", typ)
			}
			openStep = at("step")
		case "step/end":
			requireOpenStep(event, data, openTurn, openStep)
			assertNoUnresolvedTools(toolLifecycles, "step/end")
			toolLifecycles.clear()
			openStep = nil
			nextStep++
		case "assistant/chunk":
			requireOpenStep(event, data, openTurn, openStep)
		case "assistant/message":
			requireOpenStep(event, data, openTurn, openStep)
			message := record(at("message"), fmt.Sprintf("assistant/message %d message", seq))
			content, _ := sf.AsArray(message.At("content"))
			for _, item := range content {
				block, _ := sf.AsObject(item)
				if block.At("type") != "tool-call" {
					continue
				}
				callID := asStr(block.At("id"))
				if toolLifecycles.has(callID) {
					throwf("assistant/message repeats advertised tool call %s", callID)
				}
				toolLifecycles.set(callID, &toolLifecycle{name: block.At("name"), arguments: block.At("arguments"), state: "advertised"})
			}
		case "tool/call":
			requireOpenStep(event, data, openTurn, openStep)
			callID := asStr(at("callId"))
			lifecycle := toolLifecycles.get(callID)
			if lifecycle == nil || lifecycle.state != "advertised" ||
				!sf.StrictEqual(lifecycle.name, at("name")) || !sf.StrictEqual(lifecycle.arguments, at("arguments")) {
				throwf("tool/call %s does not match one advertised tool call", callID)
			}
			lifecycle.state = "started"
		case "tool/result":
			if event.At("surfaceOp") == "append" {
				requireOpenStep(event, data, openTurn, openStep)
				message := record(at("message"), fmt.Sprintf("tool/result %d message", seq))
				source := record(message.At("source"), fmt.Sprintf("tool/result %d source", seq))
				callID := asStr(source.At("callId"))
				content, _ := sf.AsArray(message.At("content"))
				var errRecord *sf.Object
				if !undef(at("error")) {
					errRecord = record(at("error"), fmt.Sprintf("tool/result %d error", seq))
				}
				lifecycle := toolLifecycles.get(callID)
				if lifecycle == nil {
					throwf("tool/result %s has no advertised tool lifecycle", callID)
				}
				if lifecycle.state == "advertised" && !isExactToolNotStartedRepair(event, content, errRecord) {
					throwf("tool/result %s is not the exact TOOL_NOT_STARTED repair", callID)
				}
				toolLifecycles.delete(callID)
			} else if openTurn == nil {
				throwf("tool/result replacement is outside an open turn")
			}
		case "request/header":
			if openTurn == nil {
				throwf("%s is outside an open turn", typ)
			}
			header, _ := sf.AsObject(at("header"))
			config, _ := sf.AsObject(header.At("config"))
			openStepProvider = config.At("provider")
		case "request/context":
			if openTurn == nil {
				throwf("%s is outside an open turn", typ)
			}
		case "tool/code-dispatch-start", "tool/code-dispatch":
			if openTurn == nil {
				throwf("%s is outside an open turn", typ)
			}
			root := asStr(at("rootCallId"))
			parent := asStr(at("parentCallId"))
			child := asStr(at("subCallId"))
			if known, ok := ptcRoots[child]; ok && known != root {
				throwf("%s changes its rootCallId", typ)
			}
			if parent != root {
				if r, ok := ptcRoots[parent]; !ok || r != root {
					throwf("%s parentCallId does not belong to rootCallId", typ)
				}
			}
			if typ == "tool/code-dispatch-start" {
				if _, ok := ptcStarts[child]; ok {
					throwf("tool/code-dispatch-start repeats subCallId")
				}
				ptcStarts[child] = &ptcStart{root: root, parent: parent, name: at("name"), arguments: at("arguments")}
			} else {
				start := ptcStarts[child]
				if start == nil || start.settled {
					throwf("tool/code-dispatch has no unique start")
				}
				if start.root != root || start.parent != parent || !sf.StrictEqual(start.name, at("name")) ||
					!sf.DeepEqual(start.arguments, at("arguments")) {
					throwf("tool/code-dispatch does not match its start")
				}
				start.settled = true
			}
			ptcRoots[child] = root
		case "llm/retry":
			var currentStep sf.Value = nextStep - 1
			if openStep != nil {
				currentStep = openStep
			}
			if !sf.StrictEqual(openTurn, at("turn")) || !sf.StrictEqual(at("step"), currentStep) || openTurn == nil {
				throwf("llm/retry does not match the current turn and step")
			}
			if !sf.StrictEqual(at("provider"), openStepProvider) {
				throwf("llm/retry provider does not match the open request/header")
			}
			assertRetryChain(retries, data)
			retries = append(retries, event)
		case "llm/retry-started":
			var scheduled *sf.Object
			for _, candidate := range retries {
				prior, _ := sf.AsObject(candidate.At("data"))
				if sf.StrictEqual(prior.At("retryId"), at("retryId")) && sf.StrictEqual(prior.At("retry"), at("retry")) {
					scheduled = prior
					break
				}
			}
			if scheduled == nil {
				throwf("llm/retry-started pairs no prior scheduled attempt")
			}
			if !sf.StrictEqual(scheduled.At("turn"), at("turn")) || !sf.StrictEqual(scheduled.At("step"), at("step")) {
				throwf("llm/retry-started does not match its scheduled turn and step")
			}
			key := sf.Stringify(at("retryId")) + "\x00" + sf.Stringify(at("retry"))
			if retryStarts[key] {
				throwf("llm/retry-started repeats one scheduled attempt")
			}
			retryStarts[key] = true
		case "session/title", "session/title-llm-request":
			assertTitleSources(artifact.Events, event, data, !extensions.PreservedSourceTitleRequestText)
		case "command/run":
			id := asStr(at("commandId"))
			if commandRuns[id] {
				throwf("command/run repeats commandId %s", id)
			}
			commandRuns[id] = true
		case "command/done":
			id := asStr(at("commandId"))
			if !commandRuns[id] {
				throwf("command/done %s has no prior command/run", id)
			}
			if sourceSeq := at("sourceEventSeq"); !undef(sourceSeq) {
				var source sf.Event
				if i := int(num(sourceSeq)); i >= 0 && i < len(artifact.Events) {
					source = artifact.Events[i]
				}
				if at("kind") != "success" || source != nil && (sf.EventType(source) == "command/run" || sf.EventType(source) == "command/done") {
					throwf("command/done %s has invalid sourceEventSeq", id)
				}
			}
		case "session-log-deepseek/delivery-accepted":
			acceptedVersion := at("sessionFormatVersion")
			if undef(acceptedVersion) || acceptedVersion == nil {
				acceptedVersion = 0.0
			}
			if sf.StrictEqual(acceptedVersion, artifact.Header.At("version")) {
				inherited := !undef(artifact.Header.At("parentSession")) && seq < artifact.InheritedEventCount
				if !inherited && !sf.StrictEqual(at("sessionId"), artifact.Header.At("id")) {
					throwf("current-generation delivery marker names the wrong Session")
				}
			}
		case "compaction/start":
			if openCompaction != nil {
				throwf("compaction/start overlaps an open compaction")
			}
			assertCompactionTurn(at("turn"), openTurn, "compaction/start")
			openCompaction = &compactionState{
				id: at("compactionId"), sourceCommandID: at("sourceCommandId"),
				turn: at("turn"), startSeq: seq,
			}
		case "compaction/summary":
			assertCompactionOwner(openCompaction, data, "compaction/summary")
			assertCompactionTurn(openCompaction.turn, openTurn, "compaction/summary")
			if openCompaction.summarized {
				throwf("compaction/summary repeats")
			}
			assertCurrentSurfaceSpan(surface, data, "compaction/summary")
			copied := *openCompaction
			copied.summarized = true
			openCompaction = &copied
		case "compaction/end":
			assertCompactionOwner(openCompaction, data, "compaction/end")
			if !sf.StrictEqual(at("turn"), openCompaction.turn) {
				throwf("compaction/end changes its owner turn")
			}
			assertCompactionTurn(openCompaction.turn, openTurn, "compaction/end")
			if undef(at("error")) && !openCompaction.summarized {
				throwf("successful compaction/end requires one summary")
			}
			openCompaction = nil
		case "compaction/prune":
			assertCurrentSurfaceSpan(surface, data, "compaction/prune")
		case "user/message":
			source := record(at("source"), fmt.Sprintf("user/message %d source", seq))
			if event.At("surfaceOp") != "append" && source.At("kind") == "plugin" && source.At("plugin") == "compact" {
				assertCompactionOwner(openCompaction, source, fmt.Sprintf("compaction checkpoint at seq %d", seq))
			}
		case "session/end-seed":
			// An unmatched inherited transaction belongs to the ended source lifecycle.
			openCompaction = nil
		}
	}
}

func inheritedOrphanCompactionStarts(events []sf.Event) map[int]bool {
	stale := map[int]bool{}
	open := -1
	for _, event := range events {
		switch sf.EventType(event) {
		case "compaction/start":
			open = sf.EventSeq(event)
		case "compaction/end":
			open = -1
		case "session/end-seed":
			if open >= 0 {
				stale[open] = true
			}
			open = -1
		}
	}
	return stale
}

func assertRetryChain(retries []sf.Event, data *sf.Object) {
	var prior *sf.Object
	for i := len(retries) - 1; i >= 0; i-- {
		value, _ := sf.AsObject(retries[i].At("data"))
		if sf.StrictEqual(value.At("turn"), data.At("turn")) && sf.StrictEqual(value.At("step"), data.At("step")) &&
			sf.StrictEqual(value.At("provider"), data.At("provider")) && sf.StrictEqual(value.At("policyKey"), data.At("policyKey")) {
			prior = value
			break
		}
	}
	expected := 1.0
	if prior != nil {
		if n, ok := sf.AsNumber(prior.At("retry")); ok {
			expected = n + 1
		}
	}
	if !sf.StrictEqual(data.At("retry"), expected) {
		throwf("llm/retry must use retry %s", sf.FormatNumber(expected))
	}
	if prior != nil && !sf.StrictEqual(prior.At("retryId"), data.At("retryId")) {
		throwf("llm/retry must preserve retryId across one policy chain")
	}
	if prior == nil {
		for _, candidate := range retries {
			value, _ := sf.AsObject(candidate.At("data"))
			if sf.StrictEqual(value.At("retryId"), data.At("retryId")) {
				throwf("llm/retry reuses retryId %s across policy chains", sf.Stringify(data.At("retryId")))
			}
		}
	}
}

func requireOpenStep(event sf.Event, data *sf.Object, openTurn, openStep sf.Value) {
	if !sf.StrictEqual(data.At("turn"), openTurn) || !sf.StrictEqual(data.At("step"), openStep) || openTurn == nil || openStep == nil {
		throwf("%s does not match an open turn and step", sf.EventType(event))
	}
}

func assertNoUnresolvedTools(lifecycles *orderedLifecycles, boundary string) {
	if len(lifecycles.keys) > 0 {
		throwf("%s leaves unresolved tool call %s", boundary, lifecycles.keys[0])
	}
}

func isExactToolNotStartedRepair(event sf.Event, content []sf.Value, errRecord *sf.Object) bool {
	data, _ := sf.AsObject(event.At("data"))
	message, _ := sf.AsObject(data.At("message"))
	source, _ := sf.AsObject(message.At("source"))
	callID := asStr(source.At("callId"))
	var block *sf.Object
	if len(content) > 0 {
		block, _ = sf.AsObject(content[0])
	}
	if errRecord == nil || errRecord.At("name") != "ToolNotStartedError" || errRecord.At("code") != "TOOL_NOT_STARTED" {
		return false
	}
	if !undef(event.At("sourceEventSeqs")) {
		return false
	}
	if message.At("id") != fmt.Sprintf("interrupted-tool-result-%s-%d", callID, sf.EventSeq(event)) {
		return false
	}
	if block == nil || block.At("isError") != true {
		return false
	}
	repairContent, ok := sf.AsArray(block.At("content"))
	if !ok || len(repairContent) != 1 {
		return false
	}
	first, _ := sf.AsObject(repairContent[0])
	return first != nil && first.At("type") == "text" &&
		first.At("text") == "The tool call was interrupted before the Harness recorded it as started. Retry it if it is still needed."
}

func indexOf(surface []int, v sf.Value) int {
	n, ok := sf.AsNumber(v)
	if !ok {
		return -1
	}
	for i, s := range surface {
		if float64(s) == n {
			return i
		}
	}
	return -1
}

func applySurface(surface []int, event sf.Event) []int {
	operation := event.At("surfaceOp")
	if undef(operation) {
		throwf("%s requires a surfaceOp marker", sf.EventType(event))
	}
	if operation == "append" {
		return append(append([]int(nil), surface...), sf.EventSeq(event))
	}
	replace, _ := sf.AsObject(operation)
	start := indexOf(surface, replace.At("start"))
	end := indexOf(surface, replace.At("end"))
	if start < 0 || end < start {
		throwf("%s replacement range is not on the current surface", sf.EventType(event))
	}
	shadowed := surface[start : end+1]
	sources := map[float64]bool{}
	if arr, ok := sf.AsArray(event.At("sourceEventSeqs")); ok {
		for _, s := range arr {
			if n, ok := sf.AsNumber(s); ok {
				sources[n] = true
			}
		}
	}
	for _, s := range shadowed {
		if !sources[float64(s)] {
			throwf("%s replacement sourceEventSeqs omit a shadowed surface node", sf.EventType(event))
		}
	}
	out := append([]int(nil), surface[:start]...)
	out = append(out, sf.EventSeq(event))
	return append(out, surface[end+1:]...)
}

func assertTitleSources(events []sf.Event, event sf.Event, data *sf.Object, validateFramedText bool) {
	typ := sf.EventType(event)
	seq := sf.EventSeq(event)
	seqs, _ := sf.AsArray(data.At("messageSeqs"))
	if typ == "session/title" {
		titleSource := record(data.At("source"), fmt.Sprintf("session/title %d source", seq))
		if (len(seqs) == 0) != (titleSource.At("kind") == "user") {
			throwf("session/title %d messageSeqs must be empty exactly for a user title", seq)
		}
	}
	selected := []sf.Value{}
	for _, s := range seqs {
		index := int(num(s))
		var source sf.Event
		if index >= 0 && index < len(events) {
			source = events[index]
		}
		if source == nil || sf.EventType(source) != "user/message" {
			throwf("%s %d messageSeqs must cite earlier human user/message events", typ, seq)
		}
		sourceData := record(source.At("data"), fmt.Sprintf("%s %d data", sf.EventType(source), index))
		messageSource := record(sourceData.At("source"), fmt.Sprintf("%s %d source", sf.EventType(source), index))
		if messageSource.At("kind") != "user" {
			throwf("%s %d messageSeqs must cite earlier human user/message events", typ, seq)
		}
		content, _ := sf.AsArray(sourceData.At("content"))
		var texts []string
		for _, item := range content {
			block, _ := sf.AsObject(item)
			if text, ok := block.At("text").(string); block.At("type") == "text" && ok {
				texts = append(texts, text)
			}
		}
		selected = append(selected, sf.NewObject("seq", s, "text", strings.Join(texts, "\n")))
	}
	if typ == "session/title-llm-request" {
		messages, _ := sf.AsArray(data.At("messages"))
		expected := "Generate the session title from this JSON array of human messages:\n" + sf.Stringify(selected)
		var message *sf.Object
		if len(messages) > 0 {
			message, _ = sf.AsObject(messages[0])
		}
		var content []sf.Value
		contentOK := false
		var source *sf.Object
		if message != nil {
			content, contentOK = sf.AsArray(message.At("content"))
			source = record(message.At("source"), "session/title-llm-request message source")
		}
		if len(messages) != 1 || message.At("role") != "user" || !contentOK || len(content) != 1 ||
			source == nil || source.At("kind") != "plugin" || source.At("plugin") != "dsh-session-title-llm" {
			throwf("session/title-llm-request messages do not represent messageSeqs")
		}
		framed, _ := sf.AsObject(content[0])
		if framed == nil || framed.At("type") != "text" || validateFramedText && framed.At("text") != expected {
			throwf("session/title-llm-request messages do not represent messageSeqs")
		}
	}
}

func assertCompactionOwner(open *compactionState, data *sf.Object, typ string) {
	if open == nil || !sf.StrictEqual(data.At("compactionId"), open.id) || !sf.StrictEqual(data.At("sourceCommandId"), open.sourceCommandID) {
		throwf("%s has no matching compaction/start", typ)
	}
}

func assertCompactionTurn(owner, openTurn sf.Value, typ string) {
	mismatch := false
	if owner == nil {
		mismatch = openTurn != nil
	} else {
		mismatch = !sf.StrictEqual(owner, openTurn)
	}
	if mismatch {
		throwf("%s does not match the open turn", typ)
	}
}

func assertCurrentSurfaceSpan(surface []int, data *sf.Object, typ string) {
	rng, _ := sf.AsObject(data.At("shadowedRange"))
	seqs, _ := sf.AsArray(data.At("shadowedSeqs"))
	start := indexOf(surface, rng.At("start"))
	end := indexOf(surface, rng.At("end"))
	var expected []int
	if !(start < 0 || end < start) {
		expected = surface[start : end+1]
	}
	if len(expected) != len(seqs) {
		throwf("%s shadowedSeqs do not name an exact current surface span", typ)
	}
	for i, s := range expected {
		if !sf.StrictEqual(float64(s), seqs[i]) {
			throwf("%s shadowedSeqs do not name an exact current surface span", typ)
		}
	}
}
