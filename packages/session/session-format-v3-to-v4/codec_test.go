// Port of DSH packages/session/session-format-v3-to-v4/tests/codec.spec.ts.

package sessionformatv3tov4_test

import (
	"math"
	"strings"
	"testing"

	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
	v1tov2 "github.com/zeokeel/zeokeel/packages/session/session-format-v1-to-v2"
	v4 "github.com/zeokeel/zeokeel/packages/session/session-format-v3-to-v4"
)

var (
	codecHeader  = o(`{"version":4,"id":"parent","createdAt":1,"isSeeded":false,"delegationDepth":0}`)
	codecFact    = o(`{"type":"feedback/record","seq":0,"time":1,"data":{"text":"retained"}}`)
	codecCatalog = o(`{"type":"subagent/catalog","seq":0,"time":1,"data":{"version":0,"childId":"child","childCreatedAt":2,"mode":"one-shot"}}`)
	codecTypes   = set("subagent/catalog", "feedback/record", "session-log-deepseek/delivery-accepted", "session/end-seed")
)

func codecDelivery(version sf.Value, sessionID string) sf.Event {
	data := sf.NewObject("sessionId", sessionID, "throughSeq", 0)
	if !sf.IsUndefined(version) {
		data.Set("sessionFormatVersion", version)
	}
	return sf.NewObject("type", "session-log-deepseek/delivery-accepted", "seq", 1, "time", 2, "data", data)
}

func codecRestore(evs ...sf.Event) (*sf.Artifact, error) {
	return v4.RestoreReleasedV4Artifact(&sf.Artifact{Header: codecHeader, Events: evs}, codecTypes)
}

func TestV4FramingAndRestoration(t *testing.T) {
	codec := v4.ReleasedV4SessionFormatCodec
	header := codecHeader
	fact := codecFact
	catalog := codecCatalog

	t.Run("reuses released V2 physical framing and round trips native V4 rows", func(t *testing.T) {
		physical := must(codec.EncodeHeader(header, 0))
		expectEqual(t, physical, physicalHeader(header))
		expectEqual(t, must(codec.DecodeHeader(physical)), header)
		decoder := must(codec.CreateDecoder(physical, sf.RecoveryStrict))
		output := &sf.EventCollector{}
		expectEqual(t, decoder.Header(), header)
		row := must(codec.EncodeEvent(fact))
		expectEqual(t, row, must(v1tov2.ReleasedV2SessionFormatCodec.EncodeEvent(fact)))
		expectNoError(t, decoder.DecodeRow(row, output))
		if must(decoder.Finish(output)) != 0 {
			t.Fatal("expected cut 0")
		}
		expectEqual(t, eventsValue(output.Values), sf.Arr(fact))
		artifact := &sf.Artifact{Header: header, Events: output.Values}
		if must(v4.RestoreReleasedV4Artifact(artifact, codecTypes)) != artifact {
			t.Fatal("expected the same artifact")
		}
	})

	t.Run("round trips the V4 side origin without admitting it to the released V2 codec", func(t *testing.T) {
		side := header.With("origin", "side")
		physical := must(codec.EncodeHeader(side, 0))
		expectEqual(t, physical, physicalHeader(side))
		expectEqual(t, must(codec.DecodeHeader(physical)), side)
		expectEqual(t, must(codec.CreateDecoder(physical, sf.RecoveryStrict)).Header(), side)
		read := sessionFormatCatalog.ReadHeader(physical)
		if read.Status != sf.HeaderCurrent {
			t.Fatalf("status %s: %s", read.Status, read.Reason)
		}
		expectEqual(t, read.Header, side)
		_, err := v1tov2.ReleasedV2SessionFormatCodec.DecodeHeader(physical.With("version", 2))
		expectErrorText(t, err, `origin must be "subagent"`)
	})

	t.Run("rejects mismatched versions and malformed logical and physical metadata", func(t *testing.T) {
		expectErrorText(t, v4.AssertReleasedV4Header(header.With("version", 3)), "v4 header")
		expectErrorText(t, v4.AssertReleasedV4Header(header.With("createdAt", -1)), "createdAt")
		_, err := codec.DecodeHeader(nil)
		expectErrorText(t, err, "v4 physical")
		_, err = codec.CreateDecoder(header.With("version", 3), sf.RecoveryStrict)
		expectErrorText(t, err, "v4 physical")
		_, err = codec.DecodeHeader(physicalHeader(header).With("extra", 1))
		expectError(t, err, `field|member`)
	})

	t.Run("rejects malformed optional and required native header fields", func(t *testing.T) {
		for _, c := range []struct {
			value   *sf.Object
			message string
		}{
			{header.Without("id"), "lacks required field id"},
			{header.With("extra", true), "unexpected field extra"},
			{header.With("id", 7), "id must be a string"},
			{header.With("isSeeded", "no"), "isSeeded must be boolean"},
			{header.With("cwd", "relative"), "cwd must be absolute"},
			{header.With("cwd", 7), "cwd must be absolute"},
			{header.With("parentSession", 7), "parentSession must be a string"},
			{header.With("agentPreset", 7), "agentPreset must be a string"},
			{header.With("origin", "parent"), `origin must be "subagent" or "side"`},
		} {
			expectErrorText(t, v4.AssertReleasedV4Header(c.value), c.message)
		}
	})

	t.Run("rejects released wrapper rows before structural recovery can admit them", func(t *testing.T) {
		wrapperRow := o(`{"type":"tool/result","seq":0,"time":1,"data":{"message":{"role":"user"}}}`)
		expectError(t, v4.AssertV4RowAdmission(wrapperRow, nil), `first-class message`)
	})

	t.Run("retains predecessor and future delivery generations without activating their watermarks", func(t *testing.T) {
		for _, version := range []sf.Value{sf.Undefined, 0, 1, 2, 3, 5} {
			base := codecDelivery(version, "foreign")
			marker := base.With("data", base.At("data").(*sf.Object).With("sessionId", "foreign", "throughSeq", 500))
			if must(codecRestore(fact, marker)).Events[1] != marker {
				t.Fatal("expected the same marker")
			}
		}
		current := codecDelivery(4, "parent")
		if must(codecRestore(fact, current)).Events[1] != current {
			t.Fatal("expected the same marker")
		}
		_, err := codecRestore(fact, codecDelivery(4, "foreign"))
		expectErrorText(t, err, "wrong Session")
	})

	t.Run("rejects malformed active delivery coordinates and malformed generation identifiers", func(t *testing.T) {
		marker := codecDelivery(4, "parent")
		data := marker.At("data").(*sf.Object)
		for _, throughSeq := range []sf.Value{-1, 1, 1.5} {
			_, err := codecRestore(fact, marker.With("data", data.With("throughSeq", throughSeq)))
			expectErrorText(t, err, "throughSeq")
		}
		for _, sessionID := range []sf.Value{"", nil, 3} {
			_, err := codecRestore(fact, marker.With("data", data.With("sessionId", sessionID)))
			expectErrorText(t, err, "nonempty")
		}
		for _, version := range []sf.Value{-1, math.Copysign(0, -1), 1.5, "4", nil} {
			_, err := codecRestore(fact, marker.With("data", data.With("sessionFormatVersion", version)))
			expectErrorText(t, err, "sessionFormatVersion")
		}
		_, err := codecRestore(fact, marker.With("data", nil))
		expectErrorText(t, err, "data must be an object")
		reader := must(sessionFormatCatalog.CreateRestore(physicalHeader(header), strictCurrent))
		expectNoError(t, reader.DecodeRow(fact))
		expectNoError(t, reader.DecodeRow(marker.With("data", data.With("throughSeq", 1))))
		_, err = reader.Finish()
		expectErrorText(t, err, "throughSeq")
	})

	t.Run("preserves inherited and local events and admits foreign active deliveries inside the seed only", func(t *testing.T) {
		inherited := codecDelivery(4, "ancestor")
		artifact := &sf.Artifact{
			Header: header.With("isSeeded", true, "parentSession", "ancestor"), InheritedEventCount: 2,
			Events: []sf.Event{fact, inherited, o(`{"type":"session/end-seed","seq":2,"time":3,"data":{"inherited":true}}`), fact.With("seq", 3)},
		}
		if must(v4.RestoreReleasedV4Artifact(artifact, codecTypes)) != artifact {
			t.Fatal("expected the same artifact")
		}
		_, err := v4.RestoreReleasedV4Artifact(&sf.Artifact{Header: artifact.Header, InheritedEventCount: 1, Events: artifact.Events}, codecTypes)
		expectErrorText(t, err, "marker")
	})

	t.Run("rejects invalid inherited cuts, sparse rows, and unseeded inherited markers", func(t *testing.T) {
		_, err := v4.RestoreReleasedV4Artifact(&sf.Artifact{Header: header, InheritedEventCount: 1, Events: []sf.Event{}}, codecTypes)
		expectErrorText(t, err, "exceeds its events")
		_, err = v4.RestoreReleasedV4Artifact(&sf.Artifact{Header: header, InheritedEventCount: 1, Events: []sf.Event{fact}}, codecTypes)
		expectErrorText(t, err, "unseeded format v4 Session has inherited events")
		_, err = v4.RestoreReleasedV4Artifact(&sf.Artifact{Header: header, Events: []sf.Event{fact.With("seq", 1)}}, codecTypes)
		expectErrorText(t, err, "not dense")
		_, err = v4.RestoreReleasedV4Artifact(&sf.Artifact{Header: header, Events: events(j(`{"type":"session/end-seed","seq":0,"time":1,"data":{"inherited":true}}`))}, codecTypes)
		expectErrorText(t, err, "unseeded Session contains an inherited end-seed marker")
	})

	t.Run("preserves unknown ignorable values and requires installed vocabulary for unknown required events", func(t *testing.T) {
		opaque := o(`{"type":"external/opaque","seq":0,"time":1,"data":{"untouched":["a",3]},"ignorable":true}`)
		if must(codecRestore(opaque)).Events[0] != opaque {
			t.Fatal("expected the same event")
		}
		required := o(`{"type":"external/required","seq":0,"time":1,"data":null}`)
		_, err := codecRestore(required)
		expectErrorText(t, err, "unknown event type")
		artifact := &sf.Artifact{Header: header, Events: []sf.Event{required}}
		if must(v4.RestoreReleasedV4Artifact(artifact, set("external/required"))) != artifact {
			t.Fatal("expected the same artifact")
		}
	})

	t.Run("refuses wrapper-shaped and malformed native tool results before recovery", func(t *testing.T) {
		wrapper := o(`{"type":"tool/result","seq":0,"time":1,"data":{"message":{"id":"result","role":"user","source":{"kind":"tool","callId":"call"},"content":[]}}}`)
		malformed := o(`{"type":"tool/result","seq":0,"time":1,"data":{"message":{"id":"result","role":"tool","source":{"kind":"tool","callId":"call"},"toolCallId":"call","content":[],"isError":"yes"}}}`)
		for _, row := range []sf.Event{wrapper, malformed} {
			expectAnyError(t, v4.AssertV4RowAdmission(row, nil))
			decoder, output := recoverableAfterNull(t, physicalHeader(header))
			expectAnyError(t, decoder.DecodeRow(row, output))
		}
	})

	t.Run("leaves ordinary framing recovery to the released decoder", func(t *testing.T) {
		expectNoError(t, v4.AssertV4RowAdmission(nil, nil))
		expectNoError(t, v4.AssertV4RowAdmission(fact, nil))
		decoder := must(codec.CreateDecoder(physicalHeader(header), sf.RecoveryRecoverable))
		output := &sf.EventCollector{}
		expectNoError(t, decoder.DecodeRow(fact, output))
		expectNoError(t, decoder.DecodeRow(nil, output))
		if must(decoder.Finish(output)) != 0 {
			t.Fatal("expected cut 0")
		}
		expectEqual(t, eventsValue(output.Values), sf.Arr(fact))
	})

	t.Run("rejects duplicate own catalog membership", func(t *testing.T) {
		_, err := codecRestore(catalog, catalog.With("seq", 1))
		expectErrorText(t, err, "duplicate catalog child")
	})

	t.Run("keeps inherited catalog entries outside own uniqueness checks", func(t *testing.T) {
		artifact := &sf.Artifact{Header: header.With("isSeeded", true, "parentSession", "ancestor"), InheritedEventCount: 1,
			Events: []sf.Event{catalog, o(`{"type":"session/end-seed","seq":1,"time":2,"data":{"inherited":true}}`), catalog.With("seq", 2)}}
		if must(v4.RestoreReleasedV4Artifact(artifact, codecTypes)) != artifact {
			t.Fatal("expected the same artifact")
		}
	})
}

func withCatalogData(fields string) sf.Event {
	data := codecCatalog.At("data").(*sf.Object).Clone()
	o(fields).Range(func(k string, v sf.Value) bool { data.Set(k, v); return true })
	return codecCatalog.With("data", data)
}

func TestNativeCatalogFacts(t *testing.T) {
	t.Run("restores external membership and rejects duplicate catalog children", func(t *testing.T) {
		entry := withCatalogData(`{"version":2,"mode":"external","label":"External"}`)
		expectEqual(t, eventsValue(must(codecRestore(entry)).Events), sf.Arr(entry))
		_, err := codecRestore(entry, entry.With("seq", 1))
		expectErrorText(t, err, "duplicate catalog child")
	})

	for _, name := range []string{"", "Reviewer", "a/b", "1reviewer", strings.Repeat("a", 33), "lead"} {
		t.Run("rejects invalid names in native catalog v3: "+sf.Stringify(name), func(t *testing.T) {
			for _, mode := range []string{"continuable", "external"} {
				data := sf.NewObject("version", 3, "childId", "child", "childCreatedAt", 2, "mode", mode, "label", "Named", "name", name)
				_, err := codecRestore(codecCatalog.With("data", data))
				expectErrorText(t, err, "supported versioned catalog fact")
			}
		})
	}

	t.Run("rejects a repeated sibling name in own catalog facts", func(t *testing.T) {
		named := func(seq int, childID, name string) sf.Event {
			return codecCatalog.With("seq", seq, "data", sf.NewObject("version", 3, "childId", childID, "childCreatedAt", 2, "mode", "continuable", "label", "Named", "name", name))
		}
		if n := len(must(codecRestore(named(0, "first", "reviewer"), named(1, "second", "checker"))).Events); n != 2 {
			t.Fatalf("got %d events", n)
		}
		_, err := codecRestore(named(0, "first", "reviewer"), named(1, "second", "reviewer"))
		expectErrorText(t, err, "duplicate catalog child name reviewer")
	})

	for _, descriptor := range []string{
		`{"version":0,"mode":"external"}`, `{"version":1,"mode":"external"}`, `{"version":2,"mode":"one-shot"}`,
		`{"version":2,"mode":"continuable"}`, `{"version":2,"mode":"unknown"}`,
	} {
		t.Run("rejects a catalog mode outside its payload version: "+descriptor, func(t *testing.T) {
			_, err := codecRestore(withCatalogData(descriptor))
			expectErrorText(t, err, "supported versioned catalog fact")
		})
	}

	for _, descriptor := range []string{
		`{"version":3,"mode":"continuable","label":"Named","name":"reviewer"}`,
		`{"version":3,"mode":"external","label":"Named","name":"auditor"}`,
		`{"version":3,"mode":"external","name":"auditor"}`,
	} {
		t.Run("admits a native named catalog fact: "+descriptor, func(t *testing.T) {
			entry := withCatalogData(descriptor)
			expectEqual(t, eventsValue(must(codecRestore(entry)).Events), sf.Arr(entry))
		})
	}

	for _, descriptor := range []string{
		`{"version":3,"mode":"continuable","label":"Named"}`,
		`{"version":3,"mode":"continuable","name":"reviewer"}`,
		`{"version":3,"mode":"external","label":1,"name":"auditor"}`,
		`{"version":3,"mode":"one-shot","name":"reviewer"}`,
		`{"version":3,"mode":"unknown","name":"reviewer"}`,
		`{"version":3,"mode":"continuable","label":"Named","name":"reviewer","childId":1}`,
	} {
		t.Run("rejects an invalid native named catalog fact: "+descriptor, func(t *testing.T) {
			_, err := codecRestore(withCatalogData(descriptor))
			expectErrorText(t, err, "supported versioned catalog fact")
		})
	}
}
