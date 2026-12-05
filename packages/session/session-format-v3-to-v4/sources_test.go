// Port of DSH packages/session/session-format-v3-to-v4/tests/sources.spec.ts.

package sessionformatv3tov4_test

import (
	"testing"

	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
	v4 "github.com/zeokeel/zeokeel/packages/session/session-format-v3-to-v4"
)

func sourceEvent(typ string, data sf.Value) sf.Event {
	return sf.NewObject("type", typ, "seq", 0, "time", 1, "data", data)
}

func identityMessage(message *sf.Object) (*sf.Object, error) { return message, nil }

func renameMessage(id string) v4.MessageTransform {
	return func(message *sf.Object) (*sf.Object, error) { return message.With("id", id), nil }
}

func TestMapEventMessages(t *testing.T) {
	t.Run("returns events whose data is not an object", func(t *testing.T) {
		row := sourceEvent("turn/start", "nope")
		if must(v4.MapEventMessages(row, identityMessage)) != row {
			t.Fatal("expected identity")
		}
	})

	t.Run("transforms the user/message payload and preserves identity when unchanged", func(t *testing.T) {
		message := o(`{"id":"u","role":"user","source":{"kind":"user"},"content":[]}`)
		row := sourceEvent("user/message", message)
		if must(v4.MapEventMessages(row, identityMessage)) != row {
			t.Fatal("expected identity")
		}
		expectEqual(t, must(v4.MapEventMessages(row, renameMessage("u2"))).At("data"), message.With("id", "u2"))
	})

	t.Run("transforms the message payload of system, assistant, and tool/result rows", func(t *testing.T) {
		message := o(`{"id":"s","role":"system","source":{"kind":"system-prompt"},"content":[]}`)
		row := sourceEvent("system/message", sf.NewObject("turn", 1, "step", 1, "message", message))
		if must(v4.MapEventMessages(row, identityMessage)) != row {
			t.Fatal("expected identity")
		}
		expectEqual(t, must(v4.MapEventMessages(row, renameMessage("s2"))).At("data").(*sf.Object).At("message"), message.With("id", "s2"))
	})

	t.Run("refuses a message payload that is not an object", func(t *testing.T) {
		_, err := v4.MapEventMessages(sourceEvent("system/message", o(`{"message":"nope"}`)), identityMessage)
		expectError(t, err, `requires a message`)
	})

	t.Run("transforms message arrays on spliced and title-request rows", func(t *testing.T) {
		message := o(`{"id":"u","role":"user","source":{"kind":"user"},"content":[]}`)
		spliced := sourceEvent("agent/inbox/spliced", sf.NewObject("target", "next-turn", "start", 0, "inserted", sf.Arr(message)))
		if must(v4.MapEventMessages(spliced, identityMessage)) != spliced {
			t.Fatal("expected identity")
		}
		expectEqual(t, must(v4.MapEventMessages(spliced, renameMessage("u2"))).At("data").(*sf.Object).At("inserted"), sf.Arr(message.With("id", "u2")))
		title := sourceEvent("session/title-llm-request", sf.NewObject("messages", sf.Arr(message)))
		if must(v4.MapEventMessages(title, identityMessage)) != title {
			t.Fatal("expected identity")
		}
		expectEqual(t, must(v4.MapEventMessages(title, renameMessage("u2"))).At("data").(*sf.Object).At("messages"), sf.Arr(message.With("id", "u2")))
	})

	t.Run("refuses a message array that is not an array and members that are not objects", func(t *testing.T) {
		_, err := v4.MapEventMessages(sourceEvent("agent/inbox/spliced", o(`{"inserted":"nope"}`)), identityMessage)
		expectError(t, err, `requires message array`)
		_, err = v4.MapEventMessages(sourceEvent("agent/inbox/spliced", o(`{"inserted":["nope"]}`)), identityMessage)
		expectError(t, err, `requires message objects`)
	})

	t.Run("returns unrelated events unchanged", func(t *testing.T) {
		row := sourceEvent("turn/start", o(`{"turn":1}`))
		if must(v4.MapEventMessages(row, identityMessage)) != row {
			t.Fatal("expected identity")
		}
	})
}

func TestRewritePluginSource(t *testing.T) {
	t.Run("rewrites renamed and role-sensitive producers, dropping the plugin field", func(t *testing.T) {
		expectJSON(t, must(v4.RewritePluginSource(o(`{"kind":"plugin","plugin":"tools-ptc"}`), 1, "user")), `{"kind":"ptc-mode"}`)
		expectJSON(t, must(v4.RewritePluginSource(o(`{"kind":"plugin","plugin":"tools-code-mode"}`), 1, "user")), `{"kind":"ptc-mode"}`)
		expectJSON(t, must(v4.RewritePluginSource(o(`{"kind":"plugin","plugin":"@deepseek-ai/dsh-system-prompt"}`), 1, "system")), `{"kind":"system-prompt"}`)
		expectJSON(t, must(v4.RewritePluginSource(o(`{"kind":"plugin","plugin":"@deepseek-ai/dsh-system-prompt"}`), 1, "user")), `{"kind":"runtime-context"}`)
		expectJSON(t, must(v4.RewritePluginSource(o(`{"kind":"plugin","plugin":"external","extra":true}`), 1, "user")), `{"kind":"plugin:external","extra":true}`)
	})

	t.Run("refuses a plugin field that is not a string", func(t *testing.T) {
		for _, plugin := range []sf.Value{nil, 7} {
			_, err := v4.RewritePluginSource(sf.NewObject("kind", "plugin", "plugin", plugin), 3, "user")
			expectError(t, err, `not canonical`)
		}
	})

	t.Run("namespaces external plugin names while retaining released first-party producers", func(t *testing.T) {
		for _, plugin := range []string{"plugin", "user", "model", "tool", "system-prompt", "runtime-context", "compact-checkpoint", "ptc-mode", "compact-basic", "auto-review"} {
			expectEqual(t, must(v4.RewritePluginSource(sf.NewObject("kind", "plugin", "plugin", plugin), 3, "user")), sf.NewObject("kind", "plugin:"+plugin))
		}
		expectJSON(t, must(v4.RewritePluginSource(o(`{"kind":"plugin","plugin":"agent-instructions","form":"instructions","changes":[]}`), 3, "user")),
			`{"kind":"agent-instructions","form":"instructions","changes":[]}`)
		expectJSON(t, must(v4.RewritePluginSource(o(`{"kind":"plugin","plugin":"tool-jobs"}`), 3, "user")), `{"kind":"tool-jobs"}`)
		expectJSON(t, must(v4.RewritePluginSource(o(`{"kind":"plugin","plugin":"@deepseek-ai/dsh-system-prompt"}`), 3, "system")), `{"kind":"system-prompt"}`)
	})
}

func TestExternalV3SourceIdentities(t *testing.T) {
	for _, name := range []string{"", "acme", "plugin:x", "source:x", "message", "x/y", loneSurrogate, "__proto__"} {
		t.Run("prefixes the complete plugin name "+sf.Stringify(name), func(t *testing.T) {
			expectEqual(t, must(v4.RewritePluginSource(sf.NewObject("kind", "plugin", "plugin", name), 1, "user")), sf.NewObject("kind", "plugin:"+name))
		})
	}

	for _, kind := range []string{"acme", "plugin:acme", "source:acme", "message", "x/y", loneSurrogate, "__proto__"} {
		t.Run("preserves direct source kind "+sf.Stringify(kind)+" and its metadata", func(t *testing.T) {
			source := sf.NewObject("kind", kind, "payload", sf.NewObject("kind", "plugin", "plugin", kind))
			if must(v4.RewriteV3MessageSource(source, 1, "user")) != source {
				t.Fatal("expected identity")
			}
		})
	}

	t.Run("preserves native V3 sources and converts plugin wrappers", func(t *testing.T) {
		source := o(`{"kind":"tool","callId":"call","extra":true}`)
		if must(v4.RewriteV3MessageSource(source, 1, "user")) != source {
			t.Fatal("expected identity")
		}
		expectJSON(t, must(v4.RewriteV3MessageSource(o(`{"kind":"plugin","plugin":"compact"}`), 1, "user")), `{"kind":"compact-checkpoint"}`)
	})

	for _, kind := range []sf.Value{nil, 0, ""} {
		t.Run("rejects type-invalid source kind "+sf.Stringify(kind), func(t *testing.T) {
			_, err := v4.RewriteV3MessageSource(sf.NewObject("kind", kind), 1, "user")
			expectError(t, err, `requires a nonempty kind`)
		})
	}
}

// loneSurrogate is the JavaScript string '\ud800' as decoded by the JSON reader.
var loneSurrogate = j(`"\ud800"`).(string)
