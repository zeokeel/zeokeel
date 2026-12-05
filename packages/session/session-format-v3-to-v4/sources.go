// Port of DSH packages/session/session-format-v3-to-v4/src/sources.ts.
//
// Released V3 plugin-source conversion and declared message traversal.

package sessionformatv3tov4

import sf "github.com/zeokeel/zeokeel/packages/session/session-format"

// MessageTransform maps one message, returning the same pointer when unchanged.
type MessageTransform func(message *sf.Object) (*sf.Object, error)

// MapEventMessages visits only messages carried by first-party event payloads,
// sharing all untouched payloads (the same event pointer when nothing changed).
func MapEventMessages(event sf.Event, transform MessageTransform) (sf.Event, error) {
	data, ok := sf.AsObject(event.At("data"))
	if !ok {
		return event, nil
	}
	typ := sf.EventType(event)
	if typ == "user/message" {
		message, err := transform(data)
		if err != nil {
			return nil, err
		}
		if message == data {
			return event, nil
		}
		return event.With("data", message), nil
	}
	if typ == "developer/message" || typ == "system/message" || typ == "assistant/message" || typ == "tool/result" {
		current, ok := sf.AsObject(data.At("message"))
		if !ok {
			return nil, sf.Errorf("%s requires a message", typ)
		}
		message, err := transform(current)
		if err != nil {
			return nil, err
		}
		if message == current {
			return event, nil
		}
		return event.With("data", data.With("message", message)), nil
	}
	key := ""
	switch typ {
	case "agent/inbox/spliced":
		key = "inserted"
	case "session/title-llm-request":
		key = "messages"
	}
	if key == "" {
		return event, nil
	}
	messages, ok := sf.AsArray(data.At(key))
	if !ok {
		return nil, sf.Errorf("%s requires message array", typ)
	}
	mapped := make([]sf.Value, len(messages))
	changed := false
	for i, value := range messages {
		message, ok := sf.AsObject(value)
		if !ok {
			return nil, sf.Errorf("%s requires message objects", typ)
		}
		next, err := transform(message)
		if err != nil {
			return nil, err
		}
		mapped[i] = next
		if next != message {
			changed = true
		}
	}
	if !changed {
		return event, nil
	}
	return event.With("data", data.With(key, mapped)), nil
}

// renamedProducers are released V3 plugin names whose current producer kind is
// not the plugin string.
var renamedProducers = map[string]string{
	"compact":                        "compact-checkpoint",
	"tools-code-mode":                "ptc-mode",
	"tools-ptc":                      "ptc-mode",
	"dsh-compaction-basic":           "compact-basic",
	"@deepseek-ai/dsh-system-prompt": "runtime-context",
}

// releasedSameNameProducers are first-party V3 plugin identities that
// intentionally keep their current kind.
var releasedSameNameProducers = map[string]bool{
	"agent-instructions": true, "session-reference": true, "team-message": true, "goal": true,
	"skill-invocation": true, "skill-catalog": true, "coordinator": true, "subagent-report": true,
	"subagent-settled": true, "webhook": true, "agent-message": true, "model-selection": true,
	"plan-mode": true, "time-context": true, "tmux-context": true, "user-approval": true,
	"repeat-tool-reminder": true, "tool-cordis": true, "cordis-host-runner": true, "tool-goal": true,
	"tool-jobs": true, "hooks-codex": true, "hooks-claude-code": true, "schedule": true,
	"dsh-session-title-llm": true,
}

func producerKind(plugin string, role sf.Value) string {
	if plugin == "@deepseek-ai/dsh-system-prompt" && role == "system" {
		return "system-prompt"
	}
	if renamed, ok := renamedProducers[plugin]; ok {
		return renamed
	}
	if releasedSameNameProducers[plugin] {
		return plugin
	}
	return "plugin:" + plugin
}

// RewritePluginSource lifts one released V3 plugin source into the current
// producer-owned shape: a copy whose kind is the producer's own kind and whose
// `plugin` field is dropped.
func RewritePluginSource(source *sf.Object, seq int, role sf.Value) (*sf.Object, error) {
	plugin, ok := source.At("plugin").(string)
	if !ok {
		return nil, sf.Errorf("plugin source at seq %d is not canonical: plugin requires a string", seq)
	}
	kind := producerKind(plugin, role)
	if source.Len() == 2 {
		return sf.NewObject("kind", kind), nil
	}
	out := sf.NewObject()
	source.Range(func(key string, item sf.Value) bool {
		if key == "plugin" {
			return true
		}
		if key == "kind" {
			out.Set(key, kind)
		} else {
			out.Set(key, item)
		}
		return true
	})
	return out, nil
}

// RewriteV3MessageSource converts released plugin wrappers while retaining
// every direct source kind and its metadata.
func RewriteV3MessageSource(source *sf.Object, seq int, role sf.Value) (*sf.Object, error) {
	kind, ok := source.At("kind").(string)
	if !ok || kind == "" {
		return nil, sf.Errorf("message source at seq %d requires a nonempty kind", seq)
	}
	if kind == "plugin" {
		return RewritePluginSource(source, seq, role)
	}
	return source, nil
}
