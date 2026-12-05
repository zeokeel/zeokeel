// Port of DSH session-persistence-sqlite/tests/codec.spec.ts: the SQLite JSON
// codec preserves logical Session metadata and events, refuses malformed or
// unsupported values, and requires the inherited count to agree with the
// seeded flag.

package sessionpersistencesqlite

import (
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/packages/core/session"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
)

func codecValue(t *testing.T, text string) sf.Value {
	t.Helper()
	value, err := sf.ParseJSON([]byte(text))
	must(t, err)
	return value
}

func TestCodecHeaderDecoding(t *testing.T) {
	header := codecValue(t, `{"version":4,"id":"codec","createdAt":0,"isSeeded":false}`)
	decoded, err := decodeHeader(header)
	must(t, err)
	if decoded.DelegationDepth == nil || *decoded.DelegationDepth != 0 || decoded.ID != "codec" {
		t.Fatalf("decoded %+v", decoded)
	}
	parent := codecValue(t, `{"version":4,"id":"codec","createdAt":0,"isSeeded":false,"cwd":"/work","parentSession":"parent","origin":"subagent","delegationDepth":1,"agentPreset":"worker"}`)
	decoded, err = decodeHeader(parent)
	must(t, err)
	if decoded.Cwd != "/work" || decoded.ParentSession != "parent" || decoded.Origin != session.OriginSubagent ||
		decoded.AgentPreset != "worker" || *decoded.DelegationDepth != 1 {
		t.Fatalf("decoded parent %+v", decoded)
	}
	side := codecValue(t, `{"version":4,"id":"codec","createdAt":0,"isSeeded":true,"origin":"side","delegationDepth":0}`)
	decoded, err = decodeHeader(side)
	must(t, err)
	if !decoded.IsSeeded || decoded.Origin != session.OriginSide {
		t.Fatalf("decoded side %+v", decoded)
	}
}

func TestCodecRefusesMalformedMetadata(t *testing.T) {
	for _, text := range []string{
		`null`,
		`{"version":100,"id":"codec","createdAt":0,"isSeeded":false}`,
		`{"version":3,"id":"codec","createdAt":0,"isSeeded":false}`,
		`{"version":4,"id":"codec","createdAt":0,"isSeeded":false,"delegationDepth":-1}`,
		`{"version":4,"id":"codec","createdAt":0,"isSeeded":false,"origin":"parent"}`,
	} {
		if _, err := decodeHeader(codecValue(t, text)); err == nil {
			t.Fatalf("accepted %s", text)
		}
	}
}

func TestCodecEventDecoding(t *testing.T) {
	event, err := decodeEvent(codecValue(t, `{"type":"feedback/record","seq":0,"time":0,"data":{"text":"fixture"}}`))
	must(t, err)
	if event.ToObject().At("type") != "feedback/record" {
		t.Fatalf("decoded %v", event.ToObject())
	}
	extension, err := decodeEvent(codecValue(t, `{"type":"fixture/extension","ignorable":true,"seq":0,"time":0,"data":{"text":"fixture"}}`))
	must(t, err)
	if extension.ToObject().At("ignorable") != true {
		t.Fatalf("extension %v", extension.ToObject())
	}
}

func TestCodecRefusesInvalidSequences(t *testing.T) {
	for _, seq := range []string{`-1`, `0.5`, `9007199254740993`, `"0"`, `null`} {
		if _, err := decodeEvent(codecValue(t, `{"type":"feedback/record","seq":`+seq+`,"time":0,"data":{}}`)); err == nil {
			t.Fatalf("accepted seq %s", seq)
		}
	}
}

func TestCodecRefusesMissingFields(t *testing.T) {
	for _, text := range []string{
		`{"seq":0,"time":0,"data":{}}`,
		`{"type":"feedback/record","time":0,"data":{}}`,
		`{"type":"feedback/record","seq":0,"data":{}}`,
		`{"type":"feedback/record","seq":0,"time":0}`,
	} {
		if _, err := decodeEvent(codecValue(t, text)); err == nil {
			t.Fatalf("accepted %s", text)
		}
	}
}

func TestCodecRefusesMalformedEnvelopeFields(t *testing.T) {
	for _, text := range []string{
		`{"type":1,"seq":0,"time":0,"data":{}}`,
		`{"type":"feedback/record","seq":0,"time":0.5,"data":{}}`,
		`{"type":"feedback/record","seq":0,"time":9007199254740993,"data":{}}`,
		`{"type":"feedback/record","ignorable":false,"seq":0,"time":0,"data":{}}`,
		`{"type":"feedback/record","extra":true,"seq":0,"time":0,"data":{}}`,
	} {
		if _, err := decodeEvent(codecValue(t, text)); err == nil {
			t.Fatalf("accepted %s", text)
		}
	}
}

func TestCodecMaterializeHeaderRequiresConsistentCut(t *testing.T) {
	seeded := session.SessionHeader{Version: session.SessionFormatVersion, ID: "codec", CreatedAt: 0, IsSeeded: true}
	if _, err := materializeHeader(seeded, nil); err == nil || !strings.Contains(err.Error(), "seeded session header requires") {
		t.Fatalf("seeded without cut: %v", err)
	}
	unseeded := session.SessionHeader{Version: session.SessionFormatVersion, ID: "codec", CreatedAt: 0}
	cut := session.SessionLogOffset(1)
	if _, err := materializeHeader(unseeded, &cut); err == nil || !strings.Contains(err.Error(), "unseeded session header inherited") {
		t.Fatalf("unseeded with cut: %v", err)
	}
	materialized, err := materializeHeader(unseeded, nil)
	must(t, err)
	if materialized.DelegationDepth == nil || *materialized.DelegationDepth != 0 {
		t.Fatalf("materialized %+v", materialized)
	}
	zero := session.SessionLogOffset(0)
	if _, err := materializeHeader(seeded, &zero); err != nil {
		t.Fatalf("seeded with zero cut: %v", err)
	}
}
