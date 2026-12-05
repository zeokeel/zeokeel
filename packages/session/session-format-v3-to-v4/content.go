// Port of DSH packages/session/session-format-v3-to-v4/src/content.ts.
//
// V3 content tags and request-tool fields admitted before V4 interpretation.

package sessionformatv3tov4

import (
	"fmt"

	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
)

var v3BlockTypes = map[string]bool{
	"text": true, "reasoning": true, "image": true, "file": true, "tool-call": true, "tool-result": true,
}

func migrateBlock(value sf.Value, subject string) (sf.Value, error) {
	o, ok := sf.AsObject(value)
	if !ok {
		return nil, sf.Errorf("%s requires content blocks with string type tags", subject)
	}
	typ, ok := o.At("type").(string)
	if !ok {
		return nil, sf.Errorf("%s requires content blocks with string type tags", subject)
	}
	if v3BlockTypes[typ] {
		return value, nil
	}
	return o.With("type", "plugin:"+typ), nil
}

// MigrateV3Content converts declared content tags while keeping arguments and
// extension data opaque. changed is false when the original slice is returned.
func MigrateV3Content(value sf.Value, subject string) (content []sf.Value, changed bool, err error) {
	blocks, ok := sf.AsArray(value)
	if !ok {
		return nil, false, sf.Errorf("%s content must be an array", subject)
	}
	mapped := make([]sf.Value, len(blocks))
	for i, block := range blocks {
		next, err := migrateBlock(block, fmt.Sprintf("%s[%d]", subject, i))
		if err != nil {
			return nil, false, err
		}
		mapped[i] = next
		if next != block {
			if _, isObj := next.(*sf.Object); isObj {
				changed = true
			}
		}
	}
	if !changed {
		return blocks, false, nil
	}
	return mapped, true, nil
}

func migrateMessage(message *sf.Object, subject string) (*sf.Object, error) {
	content, changed, err := MigrateV3Content(message.At("content"), subject)
	if err != nil {
		return nil, err
	}
	if !changed {
		return message, nil
	}
	return message.With("content", content), nil
}

func migrateChunk(value sf.Value, subject string) (sf.Value, bool, error) {
	o, ok := sf.AsObject(value)
	if !ok {
		return value, false, nil
	}
	if o.At("type") == "block-end" {
		block, err := migrateBlock(o.At("block"), subject+".block")
		if err != nil {
			return nil, false, err
		}
		if block == o.At("block") {
			return value, false, nil
		}
		return o.With("block", block), true, nil
	}
	if o.At("type") != "block-start" {
		return value, false, nil
	}
	original, ok := o.At("blockType").(string)
	if !ok {
		return nil, false, sf.Errorf("%s blockType must be a string", subject)
	}
	if v3BlockTypes[original] {
		return value, false, nil
	}
	return o.With("blockType", "plugin:"+original), true, nil
}

// MigrateV3EventContent converts declared V3 extension content and stream tags
// after canonical result lifting. A V3 tool definition containing the V4-only
// deferLoading field is an unsupported migration.
func MigrateV3EventContent(event sf.Event) (sf.Event, error) {
	typ := sf.EventType(event)
	subject := fmt.Sprintf("format v3 %s at seq %s", typ, jsString(event.At("seq")))
	mapped, err := MapEventMessages(event, func(message *sf.Object) (*sf.Object, error) {
		return migrateMessage(message, subject)
	})
	if err != nil {
		return nil, err
	}
	original, ok := sf.AsObject(mapped.At("data"))
	if !ok {
		return mapped, nil
	}
	data := original
	contentField := func(key string) error {
		content, changed, err := MigrateV3Content(data.At(key), subject+"."+key)
		if err != nil {
			return err
		}
		if changed {
			data = data.With(key, content)
		}
		return nil
	}
	switch {
	case typ == "compaction/summary":
		if err := contentField("summary"); err != nil {
			return nil, err
		}
		if !sf.IsUndefined(data.At("rawOutput")) {
			if err := contentField("rawOutput"); err != nil {
				return nil, err
			}
		}
	case typ == "tool/ptc-dispatch":
		if err := contentField("content"); err != nil {
			return nil, err
		}
	case typ == "team/message/queued" && isObject(data.At("message")):
		current := obj(data.At("message"))
		message, err := migrateMessage(current, subject)
		if err != nil {
			return nil, err
		}
		if message != current {
			data = data.With("message", message)
		}
	}
	if typ == "request/header" {
		if header, ok := sf.AsObject(data.At("header")); ok {
			if tools, ok := sf.AsArray(header.At("tools")); ok {
				for index, tool := range tools {
					if t, ok := sf.AsObject(tool); ok && t.Has("deferLoading") {
						return nil, sf.Unsupportedf("%s.header.tools[%d] contains deferLoading, which is only defined in V4", subject, index)
					}
				}
			}
		}
	}
	if typ == "assistant/message" || typ == "assistant/attempt" {
		if stream, ok := sf.AsArray(data.At("stream")); ok {
			converted := make([]sf.Value, len(stream))
			changed := false
			for index, entry := range stream {
				converted[index] = entry
				e, ok := sf.AsObject(entry)
				if !ok || e.At("type") != "chunk" {
					continue
				}
				chunk, chunkChanged, err := migrateChunk(e.At("chunk"), fmt.Sprintf("%s.stream[%d]", subject, index))
				if err != nil {
					return nil, err
				}
				if chunkChanged {
					converted[index] = e.With("chunk", chunk)
					changed = true
				}
			}
			if changed {
				data = data.With("stream", converted)
			}
		}
	}
	if data != original {
		mapped = mapped.With("data", data)
	}
	return mapped, nil
}
