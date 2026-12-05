// Port of DSH packages/session/session-format-v3-to-v4/src/message-sources.ts.
//
// Native source admission preserves unknown attribution and refuses retired plugin wrappers.

package sessionformatv3tov4

import sf "github.com/zeokeel/zeokeel/packages/session/session-format"

func requireProducerSource(message *sf.Object) error {
	value, ok := sf.AsObject(message.At("source"))
	if !ok || !isNonEmptyString(value.At("kind")) || value.At("kind") == "plugin" {
		return sf.Errorf("format v4 message requires a producer-owned source kind")
	}
	return nil
}

// AssertV4MessageSources validates producer attribution in every declared
// durable message slot.
func AssertV4MessageSources(event sf.Event) error {
	_, err := MapEventMessages(event, func(message *sf.Object) (*sf.Object, error) {
		if err := requireProducerSource(message); err != nil {
			return nil, err
		}
		return message, nil
	})
	return err
}

// AssertV4SourceRowAdmission refuses retired source syntax even after a
// malformed recoverable row; incomplete messages are left to decoding.
func AssertV4SourceRowAdmission(row sf.Value) error {
	r, ok := sf.AsObject(row)
	if !ok {
		return nil
	}
	data, ok := sf.AsObject(r.At("data"))
	if !ok {
		return nil
	}
	var messages sf.Value
	switch r.At("type") {
	case "user/message":
		messages = []sf.Value{data}
	case "system/message", "assistant/message", "tool/result":
		messages = []sf.Value{data.At("message")}
	case "agent/inbox/spliced":
		messages = data.At("inserted")
	case "session/title-llm-request":
		messages = data.At("messages")
	default:
		messages = []sf.Value{}
	}
	list, ok := sf.AsArray(messages)
	if !ok {
		return nil
	}
	for _, value := range list {
		message, ok := sf.AsObject(value)
		if !ok {
			continue
		}
		if source, ok := sf.AsObject(message.At("source")); ok && source.At("kind") == "plugin" {
			if err := requireProducerSource(message); err != nil {
				return err
			}
		}
	}
	return nil
}
