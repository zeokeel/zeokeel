// Port of DSH packages/session/session-format-v3-to-v4/tests/message-sources.spec.ts.

package sessionformatv3tov4_test

import (
	"testing"

	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
	v4 "github.com/zeokeel/zeokeel/packages/session/session-format-v3-to-v4"
)

func messageSourcesHeader() *sf.Object {
	return o(`{"type":"session","version":4,"id":"sources","createdAt":1,"delegationDepth":0,"isSeeded":false}`)
}

func messageSourceEvent(source sf.Value) sf.Event {
	return sf.NewObject("type", "user/message", "seq", 0, "time", 1, "surfaceOp", "append",
		"data", sf.NewObject("id", "u", "role", "user", "source", source, "content", j(`[{"type":"text","text":"hello"}]`)))
}

func restoreSource(source sf.Value, version int) (*sf.Artifact, error) {
	return restoreRows(createSessionFormatCatalogWithChildren([]sf.Value{}), messageSourcesHeader().With("version", version), strictCurrent,
		rt(messageSourceEvent(source)))
}

func TestV4SourceAdmission(t *testing.T) {
	for _, plugin := range []string{"constructor", "toString", "__proto__"} {
		t.Run("migrates external producer "+plugin+" without interpreting inherited object keys", func(t *testing.T) {
			before := o(`{"kind":"plugin","plugin":"` + plugin + `","__proto__":{"tag":"metadata"},"nested":{"kind":"plugin","plugin":"opaque"}}`)
			expected := o(`{"kind":"plugin:` + plugin + `","__proto__":{"tag":"metadata"},"nested":{"kind":"plugin","plugin":"opaque"}}`)
			migrated := must(restoreSource(before, 3))
			expectMatch(t, migrated.Events[0].At("data"), sf.NewObject("source", expected))
			if !migrated.Events[0].At("data").(*sf.Object).At("source").(*sf.Object).Has("__proto__") {
				t.Fatal("__proto__ must remain an own key")
			}
			if sf.Stringify(artifactValue(must(restoreSource(expected, 4)))) != sf.Stringify(artifactValue(migrated)) {
				t.Fatal("native restore differs from migration")
			}
			if before.At("kind") != "plugin" {
				t.Fatal("source mutated")
			}
		})
	}

	for _, kind := range []string{"acme", "plugin:acme", "source:acme", "__proto__"} {
		t.Run("retains direct source kind "+kind+" through migration and native restore", func(t *testing.T) {
			source := sf.NewObject("kind", kind, "extra", o(`{"kind":"plugin","plugin":"opaque"}`))
			migrated := must(restoreSource(source, 3))
			expectMatch(t, migrated.Events[0].At("data"), sf.NewObject("source", source))
			expectEqual(t, artifactValue(must(restoreSource(source, 4))), artifactValue(migrated))
		})
	}

	t.Run("rejects missing, malformed, empty, and retired source kinds", func(t *testing.T) {
		for _, source := range []sf.Value{nil, j(`[]`), j(`{}`), j(`{"kind":""}`), j(`{"kind":1}`), j(`{"kind":"plugin","plugin":"compact"}`)} {
			_, err := restoreSource(source, 4)
			expectError(t, err, `producer-owned source kind`)
			expectError(t, v4.AssertV4MessageSources(messageSourceEvent(source)), `producer-owned source kind`)
		}
	})

	t.Run("rejects retired wrappers in every declared message slot before recovery can discard them", func(t *testing.T) {
		message := messageSourceEvent(o(`{"kind":"plugin","plugin":"compact"}`)).At("data")
		rows := []sf.Event{messageSourceEvent(o(`{"kind":"plugin","plugin":"compact"}`))}
		for _, typ := range []string{"system/message", "assistant/message", "tool/result"} {
			rows = append(rows, sf.NewObject("type", typ, "seq", 0, "time", 1, "data", sf.NewObject("message", message)))
		}
		rows = append(rows,
			sf.NewObject("type", "agent/inbox/spliced", "seq", 0, "time", 1, "data", sf.NewObject("inserted", sf.Arr(message))),
			sf.NewObject("type", "session/title-llm-request", "seq", 0, "time", 1, "data", sf.NewObject("messages", sf.Arr(message))))
		for _, row := range rows {
			decoder, output := recoverableAfterNull(t, messageSourcesHeader())
			expectError(t, decoder.DecodeRow(row, output), `producer-owned source kind`)
			_, err := sessionFormatCatalog.EncodeCurrentEvent(row)
			expectError(t, err, `producer-owned source kind`)
		}
	})

	t.Run("leaves malformed incomplete rows for normal scanner corruption handling", func(t *testing.T) {
		for _, row := range []sf.Value{nil, j(`{"type":"user/message","data":null}`), j(`{"type":"system/message","data":{}}`),
			j(`{"type":"agent/inbox/spliced","data":{"inserted":false}}`), j(`{"type":"agent/inbox/spliced","data":{"inserted":[null]}}`),
			sf.NewObject("type", "session/title-llm-request", "data", sf.NewObject("messages", sf.Arr(messageSourceEvent(o(`{"kind":"user"}`)).At("data")))),
			j(`{"type":"external/event","data":{"source":{"kind":"plugin"}}}`)} {
			expectNoError(t, v4.AssertV4SourceRowAdmission(row))
		}
	})
}
