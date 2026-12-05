// Port of DSH packages/session/session-format-v3-to-v4/src/tool-role.ts.
//
// First-class tool-role messages in the V4 representation.

package sessionformatv3tov4

import (
	"fmt"

	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
)

var wrapperFields = map[string]bool{"type": true, "toolCallId": true, "content": true, "isError": true}
var messageFields = map[string]bool{"id": true, "role": true, "source": true, "content": true}

// extensionFields preserves unknown fields without merging their original
// message and result owners.
func extensionFields(value *sf.Object, fields map[string]bool, owner string, into *sf.Object) {
	value.Range(func(key string, field sf.Value) bool {
		if !fields[key] {
			into.Set("plugin:"+owner+":"+key, field)
		}
		return true
	})
}

func resultContent(value sf.Value, subject string) ([]sf.Value, error) {
	content, ok := sf.AsArray(value)
	if !ok {
		return nil, sf.Errorf("%s tool-result content must be an array", subject)
	}
	for _, block := range content {
		if b, ok := sf.AsObject(block); ok && b.At("type") == "tool-result" {
			return nil, sf.Unsupportedf("%s contains a nested tool-result unsupported by this converter", subject)
		}
	}
	return content, nil
}

// LiftToolResult lifts one released-V3 wrapper tool/result row into the
// first-class V4 message, validating the wrapper before dropping it.
func LiftToolResult(event sf.Event) (sf.Event, error) {
	data, ok := sf.AsObject(event.At("data"))
	if sf.EventType(event) != "tool/result" || !ok {
		return event, nil
	}
	message, ok := sf.AsObject(data.At("message"))
	if !ok || message.At("role") != "user" {
		return event, nil
	}
	source, sourceIsObj := sf.AsObject(message.At("source"))
	var callID sf.Value = sf.Undefined
	if sourceIsObj {
		callID = source.At("callId")
	}
	var wrapper *sf.Object
	if content, ok := sf.AsArray(message.At("content")); ok && len(content) == 1 {
		wrapper, _ = sf.AsObject(content[0])
	}
	subject := fmt.Sprintf("format v3 %s at seq %s", sf.EventType(event), jsString(event.At("seq")))
	callIDString, callIDOK := callID.(string)
	if !isNonEmptyString(message.At("id")) || !sourceIsObj || source.At("kind") != "tool" ||
		!callIDOK || callIDString == "" || wrapper == nil || wrapper.At("type") != "tool-result" ||
		!sf.StrictEqual(wrapper.At("toolCallId"), callID) {
		return nil, sf.Errorf("%s requires exactly one tool-result wrapper matching its tool source", subject)
	}
	isError := wrapper.At("isError")
	if !sf.IsUndefined(isError) && sf.TypeOf(isError) != "boolean" {
		return nil, sf.Errorf("%s tool-result isError must be boolean", subject)
	}
	content, err := resultContent(wrapper.At("content"), subject)
	if err != nil {
		return nil, err
	}
	target := sf.NewObject(
		"role", "tool",
		"source", source,
		"toolCallId", callID,
		"content", content,
		"isError", isError,
		"id", message.At("id"),
	)
	extensionFields(message, messageFields, "message", target)
	extensionFields(wrapper, wrapperFields, "result", target)
	return event.With("data", data.With("message", target)), nil
}

// AssertV4ToolResultMessage validates the native V4 first-class tool-role
// message of one tool/result row.
func AssertV4ToolResultMessage(event sf.Event) error {
	if sf.EventType(event) != "tool/result" {
		return nil
	}
	subject := fmt.Sprintf("format v4 %s at seq %s", sf.EventType(event), jsString(event.At("seq")))
	data, ok := sf.AsObject(event.At("data"))
	if !ok {
		return sf.Errorf("%s data must be an object", subject)
	}
	message, ok := sf.AsObject(data.At("message"))
	if !ok {
		return sf.Errorf("%s message must be an object", subject)
	}
	toolCallID := message.At("toolCallId")
	source, sourceIsObj := sf.AsObject(message.At("source"))
	var sourceCallID sf.Value = sf.Undefined
	if sourceIsObj {
		sourceCallID = source.At("callId")
	}
	isError := message.At("isError")
	if !isNonEmptyString(message.At("id")) {
		return sf.Errorf("%s requires a first-class message with a string id", subject)
	}
	if message.At("role") != "tool" {
		return sf.Errorf("%s requires a tool-role message", subject)
	}
	if !isNonEmptyString(toolCallID) || !sf.StrictEqual(sourceCallID, toolCallID) {
		return sf.Errorf("%s requires toolCallId matching its tool source", subject)
	}
	if !sourceIsObj || source.At("kind") != "tool" {
		return sf.Errorf("%s requires a tool source", subject)
	}
	content, ok := sf.AsArray(message.At("content"))
	if !ok {
		return sf.Errorf("%s requires array content", subject)
	}
	for _, block := range content {
		if b, ok := sf.AsObject(block); ok && b.At("type") == "tool-result" {
			return sf.Errorf("%s content must not contain a released tool-result wrapper", subject)
		}
	}
	if !sf.IsUndefined(isError) && sf.TypeOf(isError) != "boolean" {
		return sf.Errorf("%s isError must be boolean when present", subject)
	}
	if !sf.IsUndefined(data.At("error")) && isError != true {
		return sf.Errorf("%s carries error metadata for a non-error tool result", subject)
	}
	return nil
}
