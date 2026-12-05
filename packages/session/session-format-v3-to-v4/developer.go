// Port of DSH packages/session/session-format-v3-to-v4/src/developer.ts.
//
// Native V4 developer-message and deferred-tool-schema validation.

package sessionformatv3tov4

import sf "github.com/zeokeel/zeokeel/packages/session/session-format"

func assertToolChange(block sf.Value, developer bool) error {
	b, ok := sf.AsObject(block)
	if !ok || (b.At("type") != "tool-addition" && b.At("type") != "tool-removal") {
		return nil
	}
	typ := jsString(b.At("type"))
	if !developer {
		return sf.Errorf("format v4 %s requires developer role", typ)
	}
	if !isNonEmptyString(b.At("toolName")) {
		return sf.Errorf("format v4 %s requires a nonempty toolName", typ)
	}
	if b.At("type") == "tool-addition" && b.Has("tool") {
		return sf.Errorf("format v4 tool-addition must omit inline tool definitions")
	}
	return nil
}

func assertDeveloperContent(value sf.Value, developer bool) error {
	if arr, ok := sf.AsArray(value); ok {
		for _, block := range arr {
			if err := assertToolChange(block, developer); err != nil {
				return err
			}
		}
	}
	return nil
}

func assertDeveloperMessage(message *sf.Object) error {
	if err := assertDeveloperContent(message.At("content"), true); err != nil {
		return err
	}
	source, ok := sf.AsObject(message.At("source"))
	_, contentOK := sf.AsArray(message.At("content"))
	if !isNonEmptyString(message.At("id")) || !contentOK || !ok ||
		!isNonEmptyString(source.At("kind")) || source.At("kind") == "plugin" {
		return sf.Errorf("format v4 developer message requires id, role, content, and a producer-owned source")
	}
	return nil
}

// assertOrdinaryMessage: ordinary-message corruption belongs to the decoder;
// recognized V4-only values are refused here.
func assertOrdinaryMessage(value sf.Value) error {
	m, ok := sf.AsObject(value)
	if !ok {
		return nil
	}
	if m.At("role") == "developer" {
		return sf.Errorf("format v4 developer/message and developer role must occur together")
	}
	return assertDeveloperContent(m.At("content"), false)
}

// AssertV4DeveloperData validates native V4 developer messages, tool-change
// blocks, and deferred tool schemas. Additional developer JSON fields are
// preserved. Malformed legacy message slots remain available to recoverable decoding.
func AssertV4DeveloperData(event sf.Event) error {
	typ := event.At("type")
	data, ok := sf.AsObject(event.At("data"))
	if !ok {
		if typ == "developer/message" {
			return sf.Errorf("format v4 developer/message data must be an object")
		}
		return nil
	}
	if typ == "developer/message" {
		message, ok := sf.AsObject(data.At("message"))
		if !ok || message.At("role") != "developer" {
			return sf.Errorf("format v4 developer/message requires turn, step, and a developer message")
		}
		for _, field := range []string{"turn", "step"} {
			n, err := sf.SessionFormatCount(data.At(field), "developer/message "+field)
			if err != nil {
				return err
			}
			if n == 0 {
				return sf.Errorf("developer/message %s must be positive", field)
			}
		}
		if err := assertDeveloperMessage(message); err != nil {
			return err
		}
		content, _ := sf.AsArray(message.At("content"))
		hasAdditions := false
		for _, block := range content {
			if b, ok := sf.AsObject(block); ok && b.At("type") == "tool-addition" {
				hasAdditions = true
				break
			}
		}
		if hasAdditions {
			if _, err := sf.SessionFormatCount(data.At("headerSeq"), "developer/message headerSeq"); err != nil {
				return err
			}
		} else if data.Has("headerSeq") {
			return sf.Errorf("format v4 developer/message must omit headerSeq without tool additions")
		}
	} else {
		switch typ {
		case "user/message":
			if err := assertOrdinaryMessage(data); err != nil {
				return err
			}
		case "system/message", "assistant/message", "tool/result":
			if err := assertOrdinaryMessage(data.At("message")); err != nil {
				return err
			}
		case "agent/inbox/spliced", "session/title-llm-request":
			key := "messages"
			if typ == "agent/inbox/spliced" {
				key = "inserted"
			}
			if messages, ok := sf.AsArray(data.At(key)); ok {
				for _, message := range messages {
					if err := assertOrdinaryMessage(message); err != nil {
						return err
					}
				}
			}
		}
	}
	if typ == "compaction/summary" {
		if err := assertDeveloperContent(data.At("summary"), false); err != nil {
			return err
		}
		if err := assertDeveloperContent(data.At("rawOutput"), false); err != nil {
			return err
		}
	}
	if typ == "assistant/message" || typ == "assistant/attempt" {
		if stream, ok := sf.AsArray(data.At("stream")); ok {
			for _, entry := range stream {
				e, ok := sf.AsObject(entry)
				if !ok || e.At("type") != "chunk" {
					continue
				}
				chunk, ok := sf.AsObject(e.At("chunk"))
				if !ok {
					continue
				}
				if chunk.At("type") == "block-end" {
					if err := assertToolChange(chunk.At("block"), false); err != nil {
						return err
					}
				}
				if chunk.At("type") == "block-start" && (chunk.At("blockType") == "tool-addition" || chunk.At("blockType") == "tool-removal") {
					return sf.Errorf("format v4 tool-change blocks require developer role")
				}
			}
		}
	}
	if typ == "request/header" {
		if header, ok := sf.AsObject(data.At("header")); ok {
			if tools, ok := sf.AsArray(header.At("tools")); ok {
				for _, tool := range tools {
					t, ok := sf.AsObject(tool)
					if !ok || !t.Has("deferLoading") {
						continue
					}
					if t.At("deferLoading") != true {
						return sf.Errorf("format v4 tool deferLoading must be true when present")
					}
				}
			}
		}
	}
	return nil
}
