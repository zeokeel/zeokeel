// Port of DSH packages/session/session-format-v3-to-v4/tests/retired-syntax.spec.ts.

package sessionformatv3tov4_test

import (
	"testing"

	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
	v4 "github.com/zeokeel/zeokeel/packages/session/session-format-v3-to-v4"
)

func TestNativeRetiredSyntaxAdmission(t *testing.T) {
	header := o(`{"version":4,"id":"native-syntax","createdAt":1,"delegationDepth":0,"isSeeded":false}`)
	physical := o(`{"type":"session","version":4,"id":"native-syntax","createdAt":1,"delegationDepth":0,"isSeeded":false}`)
	request := func(data sf.Value) sf.Event {
		return sf.NewObject("type", "request/header", "seq", 1, "time", 1, "data", data)
	}
	turn := o(`{"type":"turn/start","seq":0,"time":1,"data":{"turn":1}}`)

	t.Run("rejects retired headers and PTC tags in strict reads, encoding, and recoverable suffixes", func(t *testing.T) {
		invalid := []sf.Event{
			request(nil), request(j(`{"header":null}`)), request(j(`{"header":{"config":{"provider":"mock","model":"mock"},"system":""}}`)),
			o(`{"type":"tool/code-dispatch-start","seq":1,"time":1,"data":{}}`),
			o(`{"type":"tool/code-dispatch","seq":1,"time":1,"data":{}}`),
		}
		for _, event := range invalid {
			_, err := sessionFormatCatalog.EncodeCurrentEvent(event)
			expectAnyError(t, err)
			read := must(sessionFormatCatalog.CreateRestore(physical, strictCurrent))
			expectNoError(t, read.DecodeRow(turn))
			expectAnyError(t, read.DecodeRow(event))
			scanner, output := recoverableAfterNull(t, physical)
			expectAnyError(t, scanner.DecodeRow(event, output))
			artifact := &sf.Artifact{Header: header, InheritedEventCount: 0, Events: []sf.Event{turn, event}}
			_, err = v4.RestoreReleasedV4Artifact(artifact, set(sf.EventType(turn), sf.EventType(event)))
			expectAnyError(t, err)
		}
	})

	t.Run("keeps known request fields open and obsolete ignorable tags opaque", func(t *testing.T) {
		rows := []sf.Value{turn, request(j(`{"reason":"initial","header":{"config":{"provider":"mock","model":"mock"},"extra":true}}`)),
			j(`{"type":"tool/code-dispatch-start","seq":2,"time":1,"data":{"unknown":true},"ignorable":true}`),
			j(`{"type":"tool/code-dispatch","seq":3,"time":1,"data":null,"ignorable":true}`),
		}
		read := must(sessionFormatCatalog.CreateRestore(physical, strictCurrent))
		for _, event := range rows {
			expectNoError(t, read.DecodeRow(must(encodeRoundTrip(sessionFormatCatalog, event))))
		}
		expectEqual(t, eventsValue(must(read.Finish()).Events), rows)
	})
}
