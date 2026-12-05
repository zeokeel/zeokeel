// Port of DSH packages/session/session-format-v3-to-v4/src/retired-syntax.ts.
//
// Retired native syntax remains a hard refusal even after a recoverable physical-row failure.

package sessionformatv3tov4

import (
	"fmt"

	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
)

func retiredBlock(block sf.Value, subject string) error {
	if b, ok := sf.AsObject(block); ok && b.At("type") == "tool-result" {
		return sf.Errorf("%s must not contain a released tool-result wrapper", subject)
	}
	return nil
}

func retiredContent(content sf.Value, subject string) error {
	if arr, ok := sf.AsArray(content); ok {
		for _, block := range arr {
			if err := retiredBlock(block, subject); err != nil {
				return err
			}
		}
	}
	return nil
}

func retiredMessageContent(message sf.Value, subject string) error {
	if m, ok := sf.AsObject(message); ok {
		return retiredContent(m.At("content"), subject)
	}
	return nil
}

// AssertV4RetiredSyntax refuses retired headers, PTC tags, and tool-result
// blocks in interpreted content slots. Tool arguments, replay state, schema
// parameters, and nested extension values remain opaque.
func AssertV4RetiredSyntax(row sf.Value) error {
	r, ok := sf.AsObject(row)
	if !ok {
		return nil
	}
	typ := r.At("type")
	if (typ == "tool/code-dispatch-start" || typ == "tool/code-dispatch") && r.At("ignorable") != true {
		return sf.Unsupportedf("format v4 rejects retired event type %s", jsString(typ))
	}
	data, dataOK := sf.AsObject(r.At("data"))
	if typ == "request/header" {
		if !dataOK || !isObject(data.At("header")) {
			return sf.Errorf("format v4 request/header requires data and header objects")
		}
		if obj(data.At("header")).Has("system") {
			return sf.Errorf("format v4 request/header rejects retired header.system")
		}
		return nil
	}
	if !dataOK {
		return nil
	}
	subject := fmt.Sprintf("format v4 %s at seq %s content", jsString(typ), jsString(r.At("seq")))
	var err error
	switch typ {
	case "user/message":
		err = retiredContent(data.At("content"), subject)
	case "developer/message", "assistant/message", "team/message/queued":
		err = retiredMessageContent(data.At("message"), subject)
	case "agent/inbox/spliced", "session/title-llm-request":
		key := "messages"
		if typ == "agent/inbox/spliced" {
			key = "inserted"
		}
		if messages, ok := sf.AsArray(data.At(key)); ok {
			for _, message := range messages {
				if err = retiredMessageContent(message, subject); err != nil {
					break
				}
			}
		}
	case "compaction/summary":
		if err = retiredContent(data.At("summary"), subject); err == nil {
			err = retiredContent(data.At("rawOutput"), subject)
		}
	case "tool/ptc-dispatch":
		err = retiredContent(data.At("content"), subject)
	}
	if err != nil {
		return err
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
					if err := retiredBlock(chunk.At("block"), subject); err != nil {
						return err
					}
				}
				if chunk.At("type") == "block-start" && chunk.At("blockType") == "tool-result" {
					return sf.Errorf("%s must not contain a released tool-result wrapper", subject)
				}
			}
		}
	}
	return nil
}
