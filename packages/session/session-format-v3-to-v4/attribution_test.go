// Port of DSH packages/session/session-format-v3-to-v4/tests/attribution.spec.ts.
//
// Unknown producer attribution survives the native codec, adoption into a
// detached Session, and message derivation.

package sessionformatv3tov4_test

import (
	"testing"

	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
	v4 "github.com/zeokeel/zeokeel/packages/session/session-format-v3-to-v4"
)

func TestUninstalledProducerAttribution(t *testing.T) {
	codec := v4.ReleasedV4SessionFormatCodec
	header := o(`{"version":4,"id":"unknown-attribution","createdAt":1,"isSeeded":false,"delegationDepth":0}`)
	for _, role := range []string{"user", "developer"} {
		t.Run("preserves "+role+" source metadata through decoding, adoption and derivation", func(t *testing.T) {
			message := sf.NewObject("id", "attributed-message", "role", role,
				"source", o(`{"kind":"external-attribution","location":{"file":"notes.txt","lines":[2,5]},"enabled":false}`),
				"content", j(`[{"type":"text","text":"Retain this context."}]`))
			var data sf.Value = sf.NewObject("turn", 1, "step", 1, "message", message)
			if role == "user" {
				data = message
			}
			input := []sf.Event{
				o(`{"type":"turn/start","seq":0,"time":1,"data":{"turn":1}}`),
				o(`{"type":"step/start","seq":1,"time":2,"data":{"turn":1,"step":1}}`),
				sf.NewObject("type", role+"/message", "seq", 2, "time", 3, "surfaceOp", "append", "data", data),
				o(`{"type":"step/end","seq":3,"time":4,"data":{"turn":1,"step":1}}`),
				o(`{"type":"turn/end","seq":4,"time":5,"data":{"turn":1,"reason":{"kind":"completed"}}}`),
			}
			physical := make([]string, len(input))
			for i, event := range input {
				physical[i] = sf.Stringify(must(codec.EncodeEvent(event)))
			}
			output := &sf.EventCollector{}
			decoder := must(codec.CreateDecoder(must(codec.EncodeHeader(header, 0)), sf.RecoveryStrict))
			for _, row := range physical {
				expectNoError(t, decoder.DecodeRow(j(row), output))
			}
			inherited := must(decoder.Finish(output))
			restored := must(v4.RestoreReleasedV4Artifact(&sf.Artifact{Header: header, Events: output.Values, InheritedEventCount: inherited}, knownOf(input)))
			expectEqual(t, eventsValue(restored.Events), eventsValue(input))
			// The format reader validates stored JSON; adoption validates the
			// current Session fields.
			adopted := adoptDetached(t, restored)
			expectEqual(t, derivedMessagesValue(t, adopted), j(`[`+sf.Stringify(message)+`]`))
			for i, event := range restored.Events {
				if sf.Stringify(must(codec.EncodeEvent(event))) != physical[i] {
					t.Fatalf("re-encoded row %d differs", i)
				}
			}
		})
	}
}
