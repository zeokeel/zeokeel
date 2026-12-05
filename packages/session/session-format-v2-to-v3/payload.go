// Port of DSH packages/session/session-format-v2-to-v3/src/payload.ts.
//
// Audited V2 migration admission and V3 payload validation, independent of
// installed core Session types.

package sessionformatv2tov3

import (
	"regexp"
	"strconv"
	"strings"

	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
	v0 "github.com/zeokeel/zeokeel/packages/session/session-format-v0-to-v1"
	v1 "github.com/zeokeel/zeokeel/packages/session/session-format-v1-to-v2"
)

// surfaceTypes are the audited surface event names; all other admitted events are log-only.
var surfaceTypes = set("system/message", "user/message", "assistant/message", "tool/result")

var sourceKinds = set("user", "plugin", "model", "tool", "agent-instructions", "session-reference", "team-message", "goal", "skill-invocation", "skill-catalog", "coordinator", "subagent-report", "subagent-settled", "webhook", "agent-message")

// record requires a JSON object at the durable input boundary.
func record(value sf.Value, label string) *sf.Object {
	o, ok := sf.AsObject(value)
	if !ok {
		throw(sf.Errorf("%s must be an object", label))
	}
	return o
}

// keys rejects missing and unaudited members rather than guessing whether they contain coordinates.
func keys(value *sf.Object, required, optional []string, label string) {
	missing := ""
	for _, key := range required {
		if !value.Has(key) {
			missing = key
			break
		}
	}
	unexpected := ""
	found := false
	allowed := set(append(append([]string{}, required...), optional...)...)
	for _, key := range value.Keys() {
		if !allowed[key] {
			unexpected, found = key, true
			break
		}
	}
	if missing != "" {
		throw(sf.Errorf("%s lacks required field %s", label, missing))
	}
	if found {
		throw(sf.Errorf("%s has unexpected field %s", label, unexpected))
	}
}

// assertEvent validates classified payloads before migration, or native V3 system/header payloads.
func assertEvent(event sf.Event, version int) {
	if version == 3 {
		assertV3Event(event, nil)
		return
	}
	typ := eventType(event)
	disposition, classified := v1.ReleasedV2EventDispositions[typ]
	feedback := typ == "feedback/message-put" || typ == "feedback/message-delete"
	if !classified && !feedback {
		throw(sf.Unsupportedf("format v2 to v3 cannot safely transform unclassified event %s", jsString(event.At("type"))))
	}
	surface := surfaceTypes[typ]
	optional := []string{"ignorable"}
	if surface {
		optional = []string{"ignorable", "sourceEventSeqs", "surfaceOp"}
	}
	keys(event, []string{"type", "seq", "time", "data"}, optional, typ)
	seq := must(sf.SessionFormatCount(event.At("seq"), "event seq"))
	must(sf.SessionFormatSafeInteger(event.At("time"), "event time"))
	if v := event.At("ignorable"); !sf.IsUndefined(v) && v != true {
		throw(sf.Errorf("ignorable must be true"))
	}
	if surface {
		check(v0.AssertReleasedSurfaceMetadata(event, seq, typ, "forbid-assistant"))
		if sf.IsUndefined(event.At("surfaceOp")) {
			throw(sf.Errorf("%s requires surfaceOp", typ))
		}
	}
	data := record(event.At("data"), typ+" data")
	if feedback {
		assertFeedback(typ, data)
		return
	}
	keys(data, disposition.Required, disposition.Optional, typ+" data")
	assertOwnedContent(event, data)
	if typ != "assistant/attempt" {
		check(v0.AssertReleasedPayloadSemantics(event, version))
	}
	if typ == "assistant/message" || typ == "assistant/attempt" {
		for _, coordinate := range []string{"turn", "step"} {
			if must(sf.SessionFormatCount(data.At(coordinate), coordinate)) == 0 {
				throw(sf.Errorf("%s must be positive", coordinate))
			}
		}
	}
	if typ == "session/end-seed" {
		if v := data.At("inherited"); !sf.IsUndefined(v) && v != true {
			throw(sf.Errorf("session/end-seed inherited must be true"))
		}
	}
	if typ == "user/message" {
		assertSource(data)
	}
	if typ == "assistant/message" || typ == "tool/result" {
		assertSource(record(data.At("message"), "message"))
	}
	if typ == "tool/result" {
		if errObj, ok := sf.AsObject(data.At("error")); ok && errObj.At("code") == "TOOL_NOT_STARTED" {
			message := record(data.At("message"), "tool result message")
			source := record(message.At("source"), "tool result source")
			if !isRepairIdentity(message.At("id"), source.At("callId")) {
				throw(sf.Errorf("TOOL_NOT_STARTED repair requires its canonical historical message id"))
			}
		}
	}
	if typ == "agent/inbox/spliced" || typ == "session/title-llm-request" {
		key := "messages"
		if typ == "agent/inbox/spliced" {
			key = "inserted"
		}
		messages, _ := sf.AsArray(data.At(key))
		for _, message := range messages {
			m, _ := sf.AsObject(message)
			assertSource(m)
		}
	}
}

var canonicalSuffix = regexp.MustCompile(`^(0|[1-9]\d*)$`)

// isRepairIdentity recognizes stable generated repair IDs without interpreting
// their historical suffix as a current coordinate.
func isRepairIdentity(id, callID sf.Value) bool {
	call, ok := callID.(string)
	if !ok {
		return false
	}
	prefix := "interrupted-tool-result-" + call + "-"
	s, ok := id.(string)
	if !ok || !strings.HasPrefix(s, prefix) {
		return false
	}
	suffix := s[len(prefix):]
	if !canonicalSuffix.MatchString(suffix) {
		return false
	}
	n, err := strconv.ParseFloat(suffix, 64)
	return err == nil && sf.IsSafeInteger(n)
}

func assertSource(message *sf.Object) {
	source := record(message.At("source"), "message source")
	kind, ok := source.At("kind").(string)
	if !ok || !sourceKinds[kind] {
		throw(sf.Unsupportedf("cannot safely transform unclassified message source"))
	}
	if kind == "agent-message" {
		keys(source, []string{"kind", "form", "senderSessionId"}, nil, "agent-message source")
		sender, isString := source.At("senderSessionId").(string)
		if source.At("form") != "relay" || !isString || sender == "" {
			throw(sf.Errorf("agent-message source requires relay form and senderSessionId"))
		}
	}
}

var contentKinds = set("text", "reasoning", "image", "file", "tool-call", "tool-result")

func contentArray(value sf.Value, label string) []sf.Value {
	a, ok := sf.AsArray(value)
	if !ok {
		throw(sf.Errorf("%s: content must be an array", label))
	}
	return a
}

func assertOwnedContent(event sf.Event, data *sf.Object) {
	typ := eventType(event)
	label := "format v2 " + typ + " at seq " + jsString(event.At("seq")) + " data"
	switch typ {
	case "user/message", "tool/code-dispatch":
		assertContentKinds(data.At("content"), label+".content")
	case "assistant/message", "tool/result", "team/message/queued":
		assertContentKinds(record(data.At("message"), label+".message").At("content"), label+".message.content")
	case "agent/inbox/spliced", "session/title-llm-request":
		field := "messages"
		if typ == "agent/inbox/spliced" {
			field = "inserted"
		}
		for index, value := range contentArray(data.At(field), label+"."+field) {
			path := label + "." + field + "[" + strconv.Itoa(index) + "]"
			assertContentKinds(record(value, path).At("content"), path+".content")
		}
	case "compaction/summary":
		assertContentKinds(data.At("summary"), label+".summary")
		if !sf.IsUndefined(data.At("rawOutput")) {
			assertContentKinds(data.At("rawOutput"), label+".rawOutput")
		}
	}
	if typ == "assistant/message" || typ == "assistant/attempt" {
		for index, value := range contentArray(data.At("stream"), label+".stream") {
			path := label + ".stream[" + strconv.Itoa(index) + "]"
			entry := record(value, path)
			if entry.At("type") != "chunk" {
				continue
			}
			chunk := record(entry.At("chunk"), path+".chunk")
			if chunk.At("type") == "block-end" {
				assertContentBlock(chunk.At("block"), path+".chunk.block")
			}
			if chunk.At("type") == "block-start" {
				assertContentKind(chunk.At("blockType"), path+".chunk.blockType")
			}
		}
	}
}

func assertContentKind(kind sf.Value, label string) {
	s, ok := kind.(string)
	if !ok || !contentKinds[s] {
		throw(sf.Unsupportedf("%s: cannot safely transform unclassified message content kind %s", label, jsonStringify(kind)))
	}
}

func assertContentKinds(content sf.Value, label string) {
	for index, value := range contentArray(content, label) {
		assertContentBlock(value, label+"["+strconv.Itoa(index)+"]")
	}
}

func assertContentBlock(value sf.Value, label string) {
	block := record(value, label)
	assertContentKind(block.At("type"), label)
	if block.At("type") == "tool-result" {
		if _, ok := sf.AsArray(block.At("content")); !ok {
			throw(sf.Errorf(`%s.content: invalid message content kind "tool-result": content must be an array`, label))
		}
		assertContentKinds(block.At("content"), label+".content")
	}
	if block.At("type") == "file" {
		keys(block, []string{"type", "attachment"}, nil, label+` kind "file"`)
		attachment := record(block.At("attachment"), label+` kind "file" attachment`)
		keys(attachment, []string{"attachmentId", "name", "bytes"}, nil, label+` kind "file" attachment`)
		id, idOK := attachment.At("attachmentId").(string)
		_, nameOK := attachment.At("name").(string)
		if !idOK || id == "" || !nameOK {
			throw(sf.Errorf(`%s kind "file": file attachment requires attachmentId and name`, label))
		}
		must(sf.SessionFormatCount(attachment.At("bytes"), label+` kind "file" attachment bytes`))
		return
	}
	leaf := block
	if block.At("type") == "tool-result" {
		leaf = block.With("content", []sf.Value{})
	}
	probe := sf.NewObject("type", "user/message", "seq", 0, "time", 0, "data", sf.NewObject(
		"id", "content-admission", "role", "user", "source", sf.NewObject("kind", "user"), "content", []sf.Value{leaf},
	))
	if err := v0.AssertReleasedPayloadSemantics(probe, 2); err != nil {
		throw(sf.Errorf("%s: invalid message content kind %s: %s", label, jsonStringify(block.At("type")), errorString(err)))
	}
}

// assertV3StructuralRow rejects V3 structural payload violations even beyond a
// recoverable physical-row failure.
func assertV3StructuralRow(value sf.Value) {
	row, ok := sf.AsObject(value)
	if !ok {
		return
	}
	switch row.At("type") {
	case "request/header":
		data := record(row.At("data"), "request/header data")
		if record(data.At("header"), "request header").Has("system") {
			throw(sf.Unsupportedf("format v3 request/header rejects retired header.system"))
		}
	case "system/message":
		data := record(row.At("data"), "system/message data")
		assertSystem(sf.NewObject("type", "system/message", "seq", 0, "time", 0, "data", data), data)
	}
}

func assertSystem(event sf.Event, data *sf.Object) {
	keys(data, []string{"turn", "step", "message"}, nil, "system/message data")
	for _, coordinate := range []string{"turn", "step"} {
		if must(sf.SessionFormatCount(data.At(coordinate), coordinate)) == 0 {
			throw(sf.Errorf("%s must be positive", coordinate))
		}
	}
	message := record(data.At("message"), "system message")
	keys(message, []string{"id", "role", "source", "content"}, nil, "system message")
	id, ok := message.At("id").(string)
	if !ok || id == "" || message.At("role") != "system" {
		throw(sf.Errorf("system message requires an id and system role"))
	}
	source := record(message.At("source"), "system source")
	plugin, isString := source.At("plugin").(string)
	if source.At("kind") != "plugin" || !isString || plugin == "" {
		throw(sf.Errorf("system message requires plugin source"))
	}
	check(v0.AssertReleasedPayloadSemantics(event.With("type", "user/message", "data", message.With("role", "user")), 3))
}

func assertFeedback(typ string, data *sf.Object) {
	required := []string{"sessionId", "messageId"}
	if typ == "feedback/message-put" {
		required = []string{"sessionId", "item"}
	}
	keys(data, required, nil, typ)
	if _, ok := data.At("sessionId").(string); !ok {
		throw(sf.Errorf("feedback sessionId must be a string"))
	}
	if typ == "feedback/message-delete" {
		if _, ok := data.At("messageId").(string); !ok {
			throw(sf.Errorf("feedback messageId must be a string"))
		}
		return
	}
	item := record(data.At("item"), "feedback item")
	keys(item, []string{"messageId", "rating", "version", "createdAt", "updatedAt"}, []string{"note"}, "feedback item")
	for _, key := range []string{"messageId", "version"} {
		if _, ok := item.At(key).(string); !ok {
			throw(sf.Errorf("feedback %s must be a string", key))
		}
	}
	if item.At("rating") != "positive" && item.At("rating") != "negative" {
		throw(sf.Errorf("invalid feedback rating"))
	}
	if v := item.At("note"); !sf.IsUndefined(v) {
		if _, ok := v.(string); !ok {
			throw(sf.Errorf("feedback note must be a string"))
		}
	}
	must(sf.SessionFormatCount(item.At("createdAt"), "feedback createdAt"))
	must(sf.SessionFormatCount(item.At("updatedAt"), "feedback updatedAt"))
}

// assertV3Event validates one canonical V3 event without interpreting
// plugin-owned payloads or log relationships.
func assertV3Event(event sf.Event, knownEventTypes map[string]bool) {
	var ev sf.Value = event
	if event == nil {
		ev = nil
	}
	value := record(ev, "format v3 event")
	subject := "format v3 " + jsString(event.At("type")) + " at seq " + jsString(event.At("seq"))
	typ, typeIsString := event.At("type").(string)
	obsolete := typ == "tool/code-dispatch-start" || typ == "tool/code-dispatch"
	_, classified := v1.ReleasedV2EventDispositions[typ]
	known := !obsolete && typeIsString && (surfaceTypes[typ] || classified ||
		typ == "tool/ptc-dispatch-start" || typ == "tool/ptc-dispatch" ||
		typ == "feedback/message-put" || typ == "feedback/message-delete" ||
		knownEventTypes[typ])
	opaque := !known
	optional := []string{"ignorable"}
	if surfaceTypes[typ] || opaque {
		optional = []string{"ignorable", "surfaceOp", "sourceEventSeqs"}
	}
	keys(value, []string{"type", "seq", "time", "data"}, optional, subject)
	if !typeIsString {
		throw(sf.Errorf("%s type must be a string", subject))
	}
	seq := must(sf.SessionFormatCount(event.At("seq"), subject+" seq"))
	must(sf.SessionFormatSafeInteger(event.At("time"), subject+" time"))
	if value.Has("ignorable") && value.At("ignorable") != true {
		throw(sf.Errorf("%s ignorable must be true when present", subject))
	}
	if surfaceTypes[typ] {
		operation := value.At("surfaceOp")
		if sf.IsUndefined(operation) {
			throw(sf.Errorf("%s requires a surfaceOp marker", subject))
		}
		if operation != "append" {
			replace := record(operation, subject+" surfaceOp")
			if replace.Len() != 3 || replace.At("op") != "replace" || !replace.Has("startSeq") || !replace.Has("endSeq") {
				throw(sf.Errorf("%s requires exact replace fields op/startSeq/endSeq", subject))
			}
			for _, key := range []string{"startSeq", "endSeq"} {
				if must(sf.SessionFormatCount(replace.At(key), subject+" surfaceOp "+key)) >= seq {
					throw(sf.Errorf("%s replacement endpoints must reference earlier events", subject))
				}
			}
		}
		sources := value.At("sourceEventSeqs")
		if typ == "assistant/message" && !sf.IsUndefined(sources) {
			throw(sf.Errorf("%s embeds its stream and cannot carry sourceEventSeqs", subject))
		}
		if !sf.IsUndefined(sources) {
			list, ok := sf.AsArray(sources)
			if !ok || len(list) == 0 {
				throw(sf.Errorf("%s sourceEventSeqs must be a non-empty array", subject))
			}
			seen := map[int]bool{}
			for _, source := range list {
				s := must(sf.SessionFormatCount(source, subject+" sourceEventSeqs member"))
				if s >= seq || seen[s] {
					throw(sf.Errorf("%s sourceEventSeqs must be unique earlier seqs", subject))
				}
				seen[s] = true
			}
		}
	}
	assertV3StructuralRow(event)
	assertCanonicalPayload(event)
}

func assertCanonicalPayload(event sf.Event) {
	typ := eventType(event)
	subject := "format v3 " + jsString(event.At("type")) + " at seq " + jsString(event.At("seq"))
	if typ == "request/header" {
		data := record(event.At("data"), subject+" data")
		header := record(data.At("header"), subject+" header")
		tools, toolsArray := sf.AsArray(header.At("tools"))
		defaults, defaultsObject := sf.AsObject(header.At("adapterDefaults"))
		if toolsArray && len(tools) == 0 || defaultsObject && defaults.Len() == 0 {
			throw(sf.Errorf("%s empty optional header fields must be omitted", subject))
		}
	}
	if typ != "tool/result" {
		return
	}
	data := record(event.At("data"), subject+" data")
	if sf.IsUndefined(data.At("error")) {
		return
	}
	message := record(data.At("message"), subject+" message")
	content, ok := sf.AsArray(message.At("content"))
	var first *sf.Object
	if ok && len(content) == 1 {
		first, _ = sf.AsObject(content[0])
	}
	if first == nil || first.At("type") != "tool-result" || first.At("isError") != true {
		throw(sf.Errorf("%s carries error metadata for a non-error tool result", subject))
	}
}

// canonicalizeTransformedEvent canonicalizes structurally transformed events
// without changing their target coordinates.
func canonicalizeTransformedEvent(event sf.Event) sf.Event {
	target := event
	typ := jsString(event.At("type"))
	seq := jsString(event.At("seq"))
	operation := event.At("surfaceOp")
	if !sf.IsUndefined(operation) && operation != "append" {
		replace := record(operation, "format v2 "+typ+" at seq "+seq+" surfaceOp")
		if replace.Len() != 3 || replace.At("op") != "replace" || !replace.Has("start") || !replace.Has("end") {
			throw(sf.Errorf("format v2 %s at seq %s requires exact replace fields op/start/end", typ, seq))
		}
		target = event.With("surfaceOp", sf.NewObject(
			"op", "replace",
			"startSeq", must(sf.SessionFormatCount(replace.At("start"), "format v2 "+typ+" at seq "+seq+" replace start")),
			"endSeq", must(sf.SessionFormatCount(replace.At("end"), "format v2 "+typ+" at seq "+seq+" replace end")),
		))
	}
	if event.At("type") == "request/header" {
		data := record(event.At("data"), "format v2 request/header at seq "+seq+" data")
		header := record(data.At("header"), "format v2 request/header at seq "+seq+" header")
		empty := []string{}
		for _, key := range header.Keys() {
			if key == "tools" {
				if a, ok := sf.AsArray(header.At(key)); ok && len(a) == 0 {
					empty = append(empty, key)
				}
			}
			if key == "adapterDefaults" {
				if o, ok := sf.AsObject(header.At(key)); ok && o.Len() == 0 {
					empty = append(empty, key)
				}
			}
		}
		if len(empty) > 0 {
			target = target.With("data", data.With("header", header.Without(empty...)))
		}
	}
	assertV3Event(target, nil)
	return target
}
