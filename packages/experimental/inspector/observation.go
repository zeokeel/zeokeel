// Port of DSH packages/experimental/inspector/src/shared/bridge/messages/observation.ts.
//
// Versioned source lifecycle, observation, and extension frames shared by both
// carriers. Frames are rebuilt into ordered objects on the way out so the
// encoded member order is DSH's object-literal order.
//
// Client Runtime/Console/Source frames (the `client-*` discriminants) are
// recognised by their `t` only: the Host carrier rejects them exactly as DSH
// does, and the Client ingest transport is not ported yet (see PARITY).

package inspector

import (
	"fmt"

	sessionformat "github.com/zeokeel/zeokeel/packages/session/session-format"
)

// InspectorProtocolVersion is the current Inspector wire version. Pre-release
// peers reject every other version.
const InspectorProtocolVersion = 0

// Source kinds.
const (
	// SourceKindHost is the Host execution context.
	SourceKindHost = "host"
	// SourceKindClient is a browser Client execution context.
	SourceKindClient = "client"
)

// SourceDescriptor is one logical source and connection generation.
type SourceDescriptor struct {
	// SourceID is the producer identity retained across transport reconnects.
	SourceID string
	// Generation is one transport admission, replaced on every reconnect.
	Generation string
	// Kind is "host" or "client".
	Kind string
	// Label is the human-readable execution-context label.
	Label string
	// TimeOriginMs is the source clock's time origin.
	TimeOriginMs float64
	// Capabilities are the optional protocols this generation implements.
	Capabilities []sessionformat.Value
	// Parsed holds the decoded Client capability payloads.
	Parsed SourceCapabilitySet
}

// SourceCapabilitySet is the decoded Client capability declaration of one
// source generation.
type SourceCapabilitySet struct {
	// Runtime is the synthetic execution-context capability.
	Runtime *ClientRuntimeCapability
	// Console reports Console event forwarding.
	Console bool
	// Sources reports the read-only script catalog.
	Sources bool
}

// Object renders the descriptor in DSH field order.
func (d SourceDescriptor) Object() *sessionformat.Object {
	capabilities := make([]sessionformat.Value, len(d.Capabilities))
	copy(capabilities, d.Capabilities)
	return sessionformat.NewObject(
		"sourceId", d.SourceID,
		"generation", d.Generation,
		"kind", d.Kind,
		"label", d.Label,
		"timeOriginMs", d.TimeOriginMs,
		"capabilities", capabilities,
	)
}

// RecordInput is one domain-owned observation before its sequence is assigned.
type RecordInput struct {
	// MonotonicMs is the source-clock timestamp.
	MonotonicMs float64
	// Topic is the declared domain topic.
	Topic string
	// Payload is the lossless JSON payload.
	Payload sessionformat.Value
}

// Object renders the record in DSH field order.
func (r RecordInput) Object() *sessionformat.Object {
	return sessionformat.NewObject("monotonicMs", r.MonotonicMs, "topic", r.Topic, "payload", r.Payload)
}

// SourceOpenFrame is the initial source handshake.
type SourceOpenFrame struct {
	// Source describes the admitted generation.
	Source SourceDescriptor
	// Topics are the topics the source may publish.
	Topics []string
}

// Object renders the frame in DSH field order.
func (f SourceOpenFrame) Object() *sessionformat.Object {
	topics := make([]sessionformat.Value, len(f.Topics))
	for index, topic := range f.Topics {
		topics[index] = topic
	}
	return sessionformat.NewObject(
		"v", InspectorProtocolVersion,
		"t", "source/open",
		"source", f.Source.Object(),
		"topics", topics,
	)
}

// SourceReplaceFrame replaces one source's current state.
type SourceReplaceFrame struct {
	// SourceID is the logical source identity.
	SourceID string
	// Generation is the current transport generation.
	Generation string
	// NextSequence is the first sequence the Worker may expect next.
	NextSequence int64
	// Records are the complete retained state.
	Records []RecordInput
}

// Object renders the frame in DSH field order.
func (f SourceReplaceFrame) Object() *sessionformat.Object {
	return sessionformat.NewObject(
		"v", InspectorProtocolVersion,
		"t", "source/replace",
		"sourceId", f.SourceID,
		"generation", f.Generation,
		"nextSequence", f.NextSequence,
		"records", recordObjects(f.Records),
	)
}

// SourceAppendFrame appends one contiguous observation batch.
type SourceAppendFrame struct {
	// SourceID is the logical source identity.
	SourceID string
	// Generation is the current transport generation.
	Generation string
	// FirstSequence is the sequence of the first appended record.
	FirstSequence int64
	// DroppedBefore counts observations dropped since the previous batch.
	DroppedBefore int64
	// Records are the contiguous batch.
	Records []RecordInput
}

// Object renders the frame in DSH field order.
func (f SourceAppendFrame) Object() *sessionformat.Object {
	return sessionformat.NewObject(
		"v", InspectorProtocolVersion,
		"t", "source/append",
		"sourceId", f.SourceID,
		"generation", f.Generation,
		"firstSequence", f.FirstSequence,
		"droppedBefore", f.DroppedBefore,
		"records", recordObjects(f.Records),
	)
}

// SourceCloseFrame is a clean source closure.
type SourceCloseFrame struct {
	// SourceID is the logical source identity.
	SourceID string
	// Generation is the closing transport generation.
	Generation string
}

// Object renders the frame in DSH field order.
func (f SourceCloseFrame) Object() *sessionformat.Object {
	return sessionformat.NewObject(
		"v", InspectorProtocolVersion,
		"t", "source/close",
		"sourceId", f.SourceID,
		"generation", f.Generation,
	)
}

// SourceAcceptedFrame is the Worker's acceptance of one source generation.
type SourceAcceptedFrame struct {
	// SourceID is the logical source identity.
	SourceID string
	// Generation is the accepted transport generation.
	Generation string
}

// Object renders the frame in DSH field order.
func (f SourceAcceptedFrame) Object() *sessionformat.Object {
	return sessionformat.NewObject(
		"v", InspectorProtocolVersion,
		"t", "source/accepted",
		"sourceId", f.SourceID,
		"generation", f.Generation,
	)
}

// SourceAppendAcknowledgedFrame releases one Host batch credit.
type SourceAppendAcknowledgedFrame struct {
	// SourceID is the logical source identity.
	SourceID string
	// Generation is the acknowledged transport generation.
	Generation string
	// NextSequence is the first sequence the Worker expects next.
	NextSequence int64
}

// Object renders the frame in DSH field order.
func (f SourceAppendAcknowledgedFrame) Object() *sessionformat.Object {
	return sessionformat.NewObject(
		"v", InspectorProtocolVersion,
		"t", "source/append-acknowledged",
		"sourceId", f.SourceID,
		"generation", f.Generation,
		"nextSequence", f.NextSequence,
	)
}

// SourceResnapshotFrame asks for a complete source-state replacement.
type SourceResnapshotFrame struct {
	// SourceID is the logical source identity.
	SourceID string
	// Generation is the current transport generation.
	Generation string
	// ExpectedSequence is the sequence the Worker was expecting.
	ExpectedSequence int64
	// Reason is the diagnostic recorded by the Worker.
	Reason string
}

// Object renders the frame in DSH field order.
func (f SourceResnapshotFrame) Object() *sessionformat.Object {
	return sessionformat.NewObject(
		"v", InspectorProtocolVersion,
		"t", "source/resnapshot",
		"sourceId", f.SourceID,
		"generation", f.Generation,
		"expectedSequence", f.ExpectedSequence,
		"reason", f.Reason,
	)
}

// Source rejection codes.
const (
	// SourceRejectedInvalidFrame is a malformed frame.
	SourceRejectedInvalidFrame = "invalid-frame"
	// SourceRejectedVersionMismatch is an incompatible wire version.
	SourceRejectedVersionMismatch = "version-mismatch"
	// SourceRejectedUnauthorized is a refused credential.
	SourceRejectedUnauthorized = "unauthorized"
)

// SourceRejectedFrame rejects one malformed or incompatible connection.
type SourceRejectedFrame struct {
	// Code is one of the SourceRejected* codes.
	Code string
	// Message is the human-readable reason.
	Message string
}

// Object renders the frame in DSH field order.
func (f SourceRejectedFrame) Object() *sessionformat.Object {
	return sessionformat.NewObject(
		"v", InspectorProtocolVersion,
		"t", "source/rejected",
		"code", f.Code,
		"message", f.Message,
	)
}

func recordObjects(records []RecordInput) []sessionformat.Value {
	items := make([]sessionformat.Value, len(records))
	for index, record := range records {
		items[index] = record.Object()
	}
	return items
}

// WorkerToSourceFrame is one decoded Worker-to-source control frame. Exactly
// one field is meaningful, selected by Type (DSH's `t` discriminant).
type WorkerToSourceFrame struct {
	// Type is the wire discriminant.
	Type string
	// Accepted is set for `source/accepted`.
	Accepted *SourceAcceptedFrame
	// Acknowledged is set for `source/append-acknowledged`.
	Acknowledged *SourceAppendAcknowledgedFrame
	// Resnapshot is set for `source/resnapshot`.
	Resnapshot *SourceResnapshotFrame
	// Rejected is set for `source/rejected`.
	Rejected *SourceRejectedFrame
	// ClientFrame is the rendered Client extension frame (Runtime, Console or
	// source catalog) for every `client-*` discriminant.
	ClientFrame *sessionformat.Object
	// SourceID and Generation are carried by accepted, acknowledged, and
	// resnapshot frames.
	SourceID   string
	Generation string
}

// Object renders the frame in DSH field order.
func (f WorkerToSourceFrame) Object() *sessionformat.Object {
	switch {
	case f.Accepted != nil:
		return f.Accepted.Object()
	case f.Acknowledged != nil:
		return f.Acknowledged.Object()
	case f.Resnapshot != nil:
		return f.Resnapshot.Object()
	case f.Rejected != nil:
		return f.Rejected.Object()
	case f.ClientFrame != nil:
		return f.ClientFrame
	}
	return sessionformat.NewObject()
}

// ParseWorkerSourceFrame parses and rebuilds one Worker control frame received
// by a source. Client-only frames are recognised by discriminant and returned
// with only Type set; the Host carrier rejects them.
func ParseWorkerSourceFrame(value sessionformat.Value) (WorkerToSourceFrame, error) {
	object, ok := plainObject(value)
	if !ok || !IsJSONValue(value) {
		return WorkerToSourceFrame{}, protocolError("invalid Worker source frame")
	}
	version, hasVersion := object.Get("v")
	discriminant, hasType := object.Get("t")
	typeName, typeOK := discriminant.(string)
	if !hasVersion || version != float64(InspectorProtocolVersion) || !hasType || !typeOK {
		return WorkerToSourceFrame{}, protocolError("invalid Worker source frame")
	}
	switch {
	case typeName == "source/rejected":
		if err := ExactKeys(object, []string{"v", "t", "code", "message"}, "source/rejected frame"); err != nil {
			return WorkerToSourceFrame{}, err
		}
		code, _ := object.Get("code")
		codeText, codeOK := code.(string)
		message, _ := object.Get("message")
		messageText, messageOK := message.(string)
		if !codeOK || !messageOK ||
			(codeText != SourceRejectedInvalidFrame && codeText != SourceRejectedVersionMismatch && codeText != SourceRejectedUnauthorized) {
			return WorkerToSourceFrame{}, protocolError("invalid source/rejected frame")
		}
		return WorkerToSourceFrame{
			Type:     typeName,
			Rejected: &SourceRejectedFrame{Code: codeText, Message: messageText},
		}, nil
	case isClientFrameType(typeName):
		return WorkerToSourceFrame{Type: typeName}, nil
	}
	sourceID, generation, err := sourceIdentity(object)
	if err != nil {
		return WorkerToSourceFrame{}, err
	}
	frame := WorkerToSourceFrame{Type: typeName, SourceID: sourceID, Generation: generation}
	switch typeName {
	case "source/accepted":
		if err := ExactKeys(object, []string{"v", "t", "sourceId", "generation"}, "source/accepted frame"); err != nil {
			return WorkerToSourceFrame{}, err
		}
		frame.Accepted = &SourceAcceptedFrame{SourceID: sourceID, Generation: generation}
		return frame, nil
	case "source/append-acknowledged":
		if err := ExactKeys(object, []string{"v", "t", "sourceId", "generation", "nextSequence"}, "source append acknowledgement"); err != nil {
			return WorkerToSourceFrame{}, err
		}
		nextSequence, err := naturalProtocol(object.At("nextSequence"), "nextSequence", true)
		if err != nil {
			return WorkerToSourceFrame{}, err
		}
		frame.Acknowledged = &SourceAppendAcknowledgedFrame{
			SourceID: sourceID, Generation: generation, NextSequence: nextSequence,
		}
		return frame, nil
	case "source/resnapshot":
		reason, _ := object.Get("reason")
		if reasonText, ok := reason.(string); ok {
			if err := ExactKeys(object, []string{"v", "t", "sourceId", "generation", "expectedSequence", "reason"}, "source/resnapshot frame"); err != nil {
				return WorkerToSourceFrame{}, err
			}
			expected, err := naturalProtocol(object.At("expectedSequence"), "expectedSequence", true)
			if err != nil {
				return WorkerToSourceFrame{}, err
			}
			frame.Resnapshot = &SourceResnapshotFrame{
				SourceID: sourceID, Generation: generation,
				ExpectedSequence: expected, Reason: reasonText,
			}
			return frame, nil
		}
	}
	return WorkerToSourceFrame{}, protocolError(fmt.Sprintf("unknown Worker source frame %s", quoteJSONString(typeName)))
}

// SourceToWorkerFrame is one decoded source-to-Worker frame. Exactly one field
// is meaningful, selected by Type.
type SourceToWorkerFrame struct {
	// Type is the wire discriminant.
	Type string
	// Open is set for `source/open`.
	Open *SourceOpenFrame
	// Replace is set for `source/replace`.
	Replace *SourceReplaceFrame
	// Append is set for `source/append`.
	Append *SourceAppendFrame
	// Close is set for `source/close`.
	Close *SourceCloseFrame
	// RuntimeResponse is set for `client-runtime/response`.
	RuntimeResponse *ClientRuntimeResponseFrame
	// ConsoleEvent is set for `client-console/event`.
	ConsoleEvent *ClientConsoleEventFrame
	// SourceResponse is set for `client-sources/response`.
	SourceResponse *ClientSourceResponseFrame
}

// ParseSourceFrame parses and rebuilds one source frame received at a process or
// network boundary.
func ParseSourceFrame(value sessionformat.Value, maxRecords int) (SourceToWorkerFrame, error) {
	object, ok := plainObject(value)
	if !ok || !IsJSONValue(value) {
		return SourceToWorkerFrame{}, protocolError("source frame must be a lossless JSON object")
	}
	version, _ := object.Get("v")
	if version != float64(InspectorProtocolVersion) {
		return SourceToWorkerFrame{}, protocolError(fmt.Sprintf("unsupported version %s", quoteJSONStringValue(version)))
	}
	typeName, _ := object.At("t").(string)
	switch typeName {
	case "source/open":
		open, err := parseSourceOpen(object)
		if err != nil {
			return SourceToWorkerFrame{}, err
		}
		return SourceToWorkerFrame{Type: typeName, Open: &open}, nil
	case "source/replace":
		replace, err := parseRecordsFrame(object, maxRecords, true)
		if err != nil {
			return SourceToWorkerFrame{}, err
		}
		return SourceToWorkerFrame{Type: typeName, Replace: &replace}, nil
	case "source/append":
		appendFrame, err := parseAppendFrame(object, maxRecords)
		if err != nil {
			return SourceToWorkerFrame{}, err
		}
		return SourceToWorkerFrame{Type: typeName, Append: &appendFrame}, nil
	case "source/close":
		if err := ExactKeys(object, []string{"v", "t", "sourceId", "generation"}, "source/close frame"); err != nil {
			return SourceToWorkerFrame{}, err
		}
		sourceID, generation, err := sourceIdentity(object)
		if err != nil {
			return SourceToWorkerFrame{}, err
		}
		return SourceToWorkerFrame{Type: typeName, Close: &SourceCloseFrame{SourceID: sourceID, Generation: generation}}, nil
	case "client-runtime/response":
		frame, err := ParseClientRuntimeResponseFrame(value)
		if err != nil {
			return SourceToWorkerFrame{}, err
		}
		return SourceToWorkerFrame{Type: typeName, RuntimeResponse: &frame}, nil
	case "client-console/event":
		frame, err := ParseClientConsoleEventFrame(value)
		if err != nil {
			return SourceToWorkerFrame{}, err
		}
		return SourceToWorkerFrame{Type: typeName, ConsoleEvent: &frame}, nil
	case "client-sources/response":
		frame, err := ParseClientSourceResponseFrame(value)
		if err != nil {
			return SourceToWorkerFrame{}, err
		}
		return SourceToWorkerFrame{Type: typeName, SourceResponse: &frame}, nil
	default:
		return SourceToWorkerFrame{}, protocolError(fmt.Sprintf("unknown source frame %s", quoteJSONStringValue(object.At("t"))))
	}
}

func isClientFrameType(name string) bool {
	switch name {
	case "client-runtime/request", "client-runtime/cancel", "client-runtime/response-acknowledged",
		"client-runtime/session-closed", "client-sources/request", "client-sources/session-closed",
		"client-console/enable", "client-console/disable":
		return true
	}
	return false
}

func parseSourceOpen(value *sessionformat.Object) (SourceOpenFrame, error) {
	if err := ExactKeys(value, []string{"v", "t", "source", "topics"}, "source/open frame"); err != nil {
		return SourceOpenFrame{}, err
	}
	source, sourceOK := plainObject(value.At("source"))
	topics, topicsOK := value.At("topics").([]any)
	if !sourceOK || !topicsOK {
		return SourceOpenFrame{}, protocolError("source/open needs source and topics")
	}
	descriptor, err := parseSourceDescriptor(source)
	if err != nil {
		return SourceOpenFrame{}, err
	}
	names := make([]string, len(topics))
	for index, topic := range topics {
		text, ok := topic.(string)
		if !ok {
			return SourceOpenFrame{}, protocolError(fmt.Sprintf("every source topic must contain 1 to 128 characters"))
		}
		if length := UTF16Length(text); length == 0 || length > 128 {
			return SourceOpenFrame{}, protocolError("every source topic must contain 1 to 128 characters")
		}
		names[index] = text
	}
	return SourceOpenFrame{Source: descriptor, Topics: names}, nil
}

func parseSourceDescriptor(value *sessionformat.Object) (SourceDescriptor, error) {
	if err := ExactKeys(value, []string{"sourceId", "generation", "kind", "label", "timeOriginMs", "capabilities"}, "source descriptor"); err != nil {
		return SourceDescriptor{}, err
	}
	kind, _ := value.Get("kind")
	kindText, kindOK := kind.(string)
	if !kindOK || (kindText != SourceKindHost && kindText != SourceKindClient) {
		return SourceDescriptor{}, protocolError("invalid source kind")
	}
	label, _ := value.Get("label")
	labelText, labelOK := label.(string)
	if !labelOK {
		return SourceDescriptor{}, protocolError("source label must contain 1 to 256 characters")
	}
	if length := UTF16Length(labelText); length == 0 || length > 256 {
		return SourceDescriptor{}, protocolError("source label must contain 1 to 256 characters")
	}
	origin, _ := value.Get("timeOriginMs")
	originNumber, originOK := origin.(float64)
	if !originOK || isNotFinite(originNumber) {
		return SourceDescriptor{}, protocolError("source timeOriginMs must be finite")
	}
	capabilities, capabilitiesOK := value.At("capabilities").([]any)
	if !capabilitiesOK {
		return SourceDescriptor{}, protocolError("source capabilities must be an array")
	}
	parsed, err := validateSourceCapabilities(capabilities, kindText)
	if err != nil {
		return SourceDescriptor{}, err
	}
	sourceID, generation, err := sourceIdentity(value)
	if err != nil {
		return SourceDescriptor{}, err
	}
	return SourceDescriptor{
		SourceID: sourceID, Generation: generation, Kind: kindText, Label: labelText,
		TimeOriginMs: originNumber, Capabilities: capabilities, Parsed: parsed,
	}, nil
}

// validateSourceCapabilities enforces DSH's duplicate and Host-capability rules
// and decodes every Client capability payload.
func validateSourceCapabilities(capabilities []sessionformat.Value, kind string) (SourceCapabilitySet, error) {
	parsed := SourceCapabilitySet{}
	types := make(map[string]struct{}, len(capabilities))
	for _, capability := range capabilities {
		object, ok := plainObject(capability)
		if !ok {
			return SourceCapabilitySet{}, protocolError("inspector protocol: source capability must have a type")
		}
		name, _ := object.Get("type")
		nameText, nameOK := name.(string)
		if !nameOK {
			return SourceCapabilitySet{}, protocolError("inspector protocol: source capability must have a type")
		}
		switch nameText {
		case "client-runtime":
			decoded, err := ParseClientRuntimeCapability(capability)
			if err != nil {
				return SourceCapabilitySet{}, err
			}
			parsed.Runtime = &decoded
		case "client-console":
			if _, err := ParseClientConsoleCapability(capability); err != nil {
				return SourceCapabilitySet{}, err
			}
			parsed.Console = true
		case "client-sources":
			if _, err := ParseClientSourcesCapability(capability); err != nil {
				return SourceCapabilitySet{}, err
			}
			parsed.Sources = true
		default:
			return SourceCapabilitySet{}, protocolError(fmt.Sprintf(
				"inspector protocol: unknown source capability %s", quoteJSONString(nameText)))
		}
		if _, repeated := types[nameText]; repeated {
			return SourceCapabilitySet{}, protocolError(fmt.Sprintf(
				"inspector protocol: source declares %s more than once", nameText))
		}
		types[nameText] = struct{}{}
	}
	if kind != SourceKindClient && len(capabilities) > 0 {
		return SourceCapabilitySet{}, protocolError("inspector protocol: Host sources cannot declare Client capabilities")
	}
	return parsed, nil
}

func parseRecordsFrame(value *sessionformat.Object, maxRecords int, replace bool) (SourceReplaceFrame, error) {
	if err := ExactKeys(value, []string{"v", "t", "sourceId", "generation", "nextSequence", "records"},
		"source/replace frame"); err != nil {
		return SourceReplaceFrame{}, err
	}
	records, err := parseRecords(value, maxRecords)
	if err != nil {
		return SourceReplaceFrame{}, err
	}
	sourceID, generation, err := sourceIdentity(value)
	if err != nil {
		return SourceReplaceFrame{}, err
	}
	nextSequence, err := naturalProtocol(value.At("nextSequence"), "nextSequence", true)
	if err != nil {
		return SourceReplaceFrame{}, err
	}
	return SourceReplaceFrame{
		SourceID: sourceID, Generation: generation, NextSequence: nextSequence, Records: records,
	}, nil
}

func parseAppendFrame(value *sessionformat.Object, maxRecords int) (SourceAppendFrame, error) {
	if err := ExactKeys(value, []string{"v", "t", "sourceId", "generation", "firstSequence", "droppedBefore", "records"},
		"source/append frame"); err != nil {
		return SourceAppendFrame{}, err
	}
	records, err := parseRecords(value, maxRecords)
	if err != nil {
		return SourceAppendFrame{}, err
	}
	sourceID, generation, err := sourceIdentity(value)
	if err != nil {
		return SourceAppendFrame{}, err
	}
	firstSequence, err := naturalProtocol(value.At("firstSequence"), "firstSequence", true)
	if err != nil {
		return SourceAppendFrame{}, err
	}
	droppedBefore, err := naturalProtocol(value.At("droppedBefore"), "droppedBefore", true)
	if err != nil {
		return SourceAppendFrame{}, err
	}
	return SourceAppendFrame{
		SourceID: sourceID, Generation: generation,
		FirstSequence: firstSequence, DroppedBefore: droppedBefore, Records: records,
	}, nil
}

func parseRecords(value *sessionformat.Object, maxRecords int) ([]RecordInput, error) {
	items, ok := value.At("records").([]any)
	if !ok || len(items) > maxRecords {
		return nil, protocolError(fmt.Sprintf("source batch exceeds %d records", maxRecords))
	}
	records := make([]RecordInput, len(items))
	for index, item := range items {
		object, ok := plainObject(item)
		if !ok {
			return nil, protocolError("invalid observation record")
		}
		if err := ExactKeys(object, []string{"monotonicMs", "topic", "payload"}, "observation record"); err != nil {
			return nil, err
		}
		monotonic, _ := object.Get("monotonicMs")
		monotonicNumber, monotonicOK := monotonic.(float64)
		topic, _ := object.Get("topic")
		topicText, topicOK := topic.(string)
		payload, _ := object.Get("payload")
		if !monotonicOK || isNotFinite(monotonicNumber) || !topicOK ||
			UTF16Length(topicText) == 0 || UTF16Length(topicText) > 128 || !IsJSONValue(payload) {
			return nil, protocolError("invalid observation record")
		}
		records[index] = RecordInput{MonotonicMs: monotonicNumber, Topic: topicText, Payload: payload}
	}
	return records, nil
}

func sourceIdentity(value *sessionformat.Object) (string, string, error) {
	sourceID, err := WireID[struct{ SourceID string }](value.At("sourceId"), "sourceId")
	if err != nil {
		return "", "", err
	}
	generation, err := WireID[struct{ Generation string }](value.At("generation"), "generation")
	if err != nil {
		return "", "", err
	}
	return sourceID, generation, nil
}
