// Port of DSH packages/session/session-format-v3-to-v4/tests/migration.spec.ts.

package sessionformatv3tov4_test

import (
	"testing"

	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
	v2tov3 "github.com/zeokeel/zeokeel/packages/session/session-format-v2-to-v3"
	v4 "github.com/zeokeel/zeokeel/packages/session/session-format-v3-to-v4"
)

var (
	migrationHeader = o(`{"version":3,"id":"identity","createdAt":1,"isSeeded":false,"delegationDepth":0}`)
	migrationFact   = o(`{"type":"feedback/record","seq":0,"time":2,"data":{"text":"retained"}}`)
	migrationSeed   = o(`{"type":"session/end-seed","seq":1,"time":3,"data":{"inherited":true}}`)
)

func migrationDelivery(version sf.Value, sessionID string) sf.Event {
	data := sf.NewObject("sessionId", sessionID, "throughSeq", 0)
	if !sf.IsUndefined(version) {
		data.Set("sessionFormatVersion", version)
	}
	return sf.NewObject("type", "session-log-deepseek/delivery-accepted", "seq", 1, "time", 3, "data", data)
}

func migrationStage(sourceHeader *sf.Object, cut sf.OptionalCount) (sf.MigrationStage, error) {
	target, err := v4.SessionFormatV3ToV4.MigrateHeader(sourceHeader)
	if err != nil {
		return nil, err
	}
	return v4.CreateSessionFormatV3ToV4([]sf.Value{}).CreateStage(sf.MigrationStageInput{
		SourceHeader: sourceHeader, TargetHeader: target, SourceInheritedEventCount: cut, SourceKind: "decoded",
	})
}

func migrationMigrate(evs []sf.Event, sourceHeader *sf.Object, cut sf.OptionalCount) (*migrated, error) {
	if sourceHeader == nil {
		sourceHeader = migrationHeader
	}
	current, err := migrationStage(sourceHeader, cut)
	if err != nil {
		return nil, err
	}
	output := &sf.EventCollector{}
	for _, event := range evs {
		if err := current.TransformEvent(event, output); err != nil {
			return nil, err
		}
	}
	finished, err := current.Finish(output)
	if err != nil {
		return nil, err
	}
	return &migrated{events: output.Values, cut: finished}, nil
}

func migrationRestore(evs []sf.Event, sourceHeader *sf.Object) (*sf.Artifact, error) {
	if sourceHeader == nil {
		sourceHeader = migrationHeader
	}
	return restoreRows(createSessionFormatCatalogWithChildren([]sf.Value{}), physicalHeader(sourceHeader), strictCurrent, eventsValue(evs)...)
}

func migrationRestoreHistorical(evs []sf.Event, sourceHeader *sf.Object) (*sf.Artifact, error) {
	return restoreRows(historicalSessionFormatCatalog, physicalHeader(sourceHeader), strictCurrent, eventsValue(evs)...)
}

func TestV3ToV4SourcePreservation(t *testing.T) {
	header, fact, seed := migrationHeader, migrationFact, migrationSeed
	unknownCut := sf.UnknownCount

	t.Run("rejects required V3 developer events while preserving ignorable events and native V4 admission", func(t *testing.T) {
		rows := events(
			j(`{"type":"turn/start","seq":0,"time":1,"data":{"turn":1}}`),
			j(`{"type":"step/start","seq":1,"time":2,"data":{"turn":1,"step":1}}`),
			j(`{"type":"developer/message","seq":2,"time":3,"surfaceOp":"append","data":{
				"turn":1,"step":1,"message":{"id":"developer","role":"developer","source":{"kind":"tool-registry"},"content":[]}}}`),
			j(`{"type":"step/end","seq":3,"time":4,"data":{"turn":1,"step":1}}`),
			j(`{"type":"turn/end","seq":4,"time":5,"data":{"turn":1,"reason":{"kind":"completed"}}}`),
		)
		before := rt(eventsValue(rows))
		_, err := migrationMigrate(rows, nil, sf.Count(0))
		expectErrorText(t, err, `format v3 contains unknown event type "developer/message" at seq 2`)
		_, err = migrationRestore(rows, nil)
		expectErrorText(t, err, `format v3 contains unknown event type "developer/message" at seq 2`)
		_, err = migrationRestoreHistorical(rows, header)
		expectErrorText(t, err, "unknown event type")
		ignorable := make([]sf.Event, len(rows))
		expected := make([]sf.Value, len(rows))
		for i, row := range rows {
			ignorable[i], expected[i] = row, row
			if sf.EventType(row) == "developer/message" {
				ignorable[i] = row.With("ignorable", true)
				expected[i] = ignorable[i].With("type", "plugin:developer/message")
			}
		}
		expectEqual(t, eventsValue(must(migrationRestore(ignorable, nil)).Events), expected)
		native := must(restoreRows(sessionFormatCatalog, physicalHeader(header.With("version", 4)), strictCurrent, eventsValue(rows)...))
		expectEqual(t, eventsValue(native.Events), eventsValue(rows))
		expectEqual(t, eventsValue(rows), before)
	})

	t.Run("rejects generic required V3 extensions before target vocabulary admission", func(t *testing.T) {
		required := fact.With("type", "external/required")
		_, err := migrationMigrate([]sf.Event{required}, nil, sf.Count(0))
		expectErrorText(t, err, `format v3 contains unknown event type "external/required" at seq 0`)
		_, err = migrationRestore([]sf.Event{required}, nil)
		expectErrorText(t, err, `format v3 contains unknown event type "external/required" at seq 0`)
		ignorable := required.With("ignorable", true)
		expectEqual(t, eventsValue(must(migrationRestore([]sf.Event{ignorable}, nil)).Events), sf.Arr(ignorable.With("type", "plugin:external/required")))
	})

	t.Run("changes only the header version and retains event objects, payloads, timestamps, and coordinates", func(t *testing.T) {
		rows := []sf.Event{fact, migrationDelivery(3, "identity")}
		before := sf.Stringify(sf.NewObject("header", header, "rows", eventsValue(rows)))
		expectEqual(t, must(v4.SessionFormatV3ToV4.MigrateHeader(header)), header.With("version", 4))
		result := must(migrationMigrate(rows, nil, sf.UnknownCount))
		expectEqual(t, eventsValue(result.events), eventsValue(rows))
		if result.cut != 0 || result.events[0] != fact || result.events[1] != rows[1] {
			t.Fatal("expected unchanged identities and cut 0")
		}
		if sf.Stringify(sf.NewObject("header", header, "rows", eventsValue(rows))) != before {
			t.Fatal("inputs mutated")
		}
		if got := must(migrationStage(header, unknownCut)).HeaderInheritedEventCount(); got != sf.Count(0) {
			t.Fatalf("headerInheritedEventCount %+v", got)
		}
		empty := must(migrationMigrate(nil, nil, unknownCut))
		if len(empty.events) != 0 || empty.cut != 0 {
			t.Fatal("expected empty migration")
		}
		restored := must(migrationRestore(rows, nil))
		expectEqual(t, artifactValue(restored), sf.NewObject("header", header.With("version", 4), "inheritedEventCount", 0, "events", eventsValue(rows)))
		expectEqual(t, artifactValue(restored), artifactValue(must(migrationRestore(rows, nil))))
	})

	t.Run("keeps interleaved stage state independent and derives an inherited cut unavailable before EOF", func(t *testing.T) {
		inherited := must(migrationStage(header.With("isSeeded", true, "parentSession", "ancestor"), unknownCut))
		local := must(migrationStage(header, unknownCut))
		a, b := &sf.EventCollector{}, &sf.EventCollector{}
		if inherited.HeaderInheritedEventCount().Known {
			t.Fatal("expected an unknown header cut")
		}
		expectNoError(t, inherited.TransformEvent(fact, a))
		expectNoError(t, local.TransformEvent(fact, b))
		expectNoError(t, inherited.TransformEvent(seed, a))
		if must(local.Finish(b)) != 0 || must(inherited.Finish(a)) != 1 {
			t.Fatal("unexpected cuts")
		}
		expectEqual(t, eventsValue(a.Values), sf.Arr(fact, seed))
		expectEqual(t, eventsValue(b.Values), sf.Arr(fact))
		if must(migrationMigrate([]sf.Event{fact, seed}, header.With("isSeeded", true), sf.Count(1))).cut != 1 {
			t.Fatal("expected cut 1")
		}
	})

	t.Run("consumes compact runs without changing their event values", func(t *testing.T) {
		current := must(migrationStage(header, unknownCut))
		output := &sf.EventCollector{}
		expectNoError(t, current.TransformRun(testRun{[]sf.Event{fact}}, output))
		if must(current.Finish(output)) != 0 || output.Values[0] != fact {
			t.Fatal("expected the same event and cut 0")
		}
	})

	t.Run("rejects sparse sequences and inconsistent inheritance", func(t *testing.T) {
		seeded := header.With("isSeeded", true)
		_, err := migrationMigrate([]sf.Event{fact.With("seq", 1)}, nil, unknownCut)
		expectErrorText(t, err, "dense")
		_, err = migrationMigrate([]sf.Event{fact, seed}, nil, unknownCut)
		expectErrorText(t, err, "unseeded")
		_, err = migrationMigrate([]sf.Event{fact}, seeded, unknownCut)
		expectErrorText(t, err, "inherited event count")
		_, err = migrationMigrate([]sf.Event{fact, seed}, seeded, sf.Count(0))
		expectErrorText(t, err, "disagrees")
		_, err = migrationMigrate([]sf.Event{fact, seed.With("data", sf.NewObject())}, seeded, unknownCut)
		expectErrorText(t, err, "inherited event count")
	})

	t.Run("refuses target-generation delivery while retaining other generations unchanged", func(t *testing.T) {
		_, err := migrationMigrate([]sf.Event{fact, migrationDelivery(4, "identity")}, nil, unknownCut)
		expectErrorText(t, err, "claims target format v4")
		_, err = migrationRestore([]sf.Event{fact, migrationDelivery(4, "identity")}, nil)
		expectErrorText(t, err, "claims target format v4")
		for _, version := range []sf.Value{sf.Undefined, 0, 1, 2, 3, 5, 99} {
			marker := migrationDelivery(version, "identity")
			if must(migrationMigrate([]sf.Event{fact, marker}, nil, unknownCut)).events[1] != marker {
				t.Fatal("expected the same marker")
			}
			expectEqual(t, must(migrationRestore([]sf.Event{fact, marker}, nil)).Events[1], marker)
		}
	})

	t.Run("checks active V3 coordinates before the delivery becomes historical", func(t *testing.T) {
		marker := migrationDelivery(3, "identity")
		data := marker.At("data").(*sf.Object)
		for _, throughSeq := range []sf.Value{-1, 1, 1.5} {
			_, err := migrationMigrate([]sf.Event{fact, marker.With("data", data.With("throughSeq", throughSeq))}, nil, unknownCut)
			expectErrorText(t, err, "throughSeq")
		}
		_, err := migrationMigrate([]sf.Event{fact, marker.With("data", data.With("sessionId", ""))}, nil, unknownCut)
		expectErrorText(t, err, "nonempty")
		_, err = migrationRestore([]sf.Event{fact, marker.With("data", data.With("throughSeq", 1))}, nil)
		expectErrorText(t, err, "throughSeq")
		historical := marker.With("data", o(`{"sessionId":"ancestor","throughSeq":500,"sessionFormatVersion":2}`))
		expectEqual(t, must(migrationRestore([]sf.Event{fact, historical}, nil)).Events[1], historical)
	})

	t.Run("permits foreign active deliveries only inside a parent seed", func(t *testing.T) {
		foreign := migrationDelivery(3, "ancestor")
		_, err := migrationMigrate([]sf.Event{fact, foreign}, nil, unknownCut)
		expectErrorText(t, err, "wrong Session")
		_, err = migrationMigrate([]sf.Event{fact, foreign}, header.With("parentSession", "ancestor"), unknownCut)
		expectErrorText(t, err, "wrong Session")
		rows := []sf.Event{fact, foreign, seed.With("seq", 2)}
		if must(migrationMigrate(rows, header.With("isSeeded", true, "parentSession", "ancestor"), unknownCut)).cut != 2 {
			t.Fatal("expected cut 2")
		}
		_, err = migrationMigrate(rows, header.With("isSeeded", true), unknownCut)
		expectErrorText(t, err, "wrong Session")
		_, err = migrationMigrate([]sf.Event{fact, seed, foreign.With("seq", 2)}, header.With("isSeeded", true, "parentSession", "ancestor"), unknownCut)
		expectErrorText(t, err, "wrong Session")
	})

	t.Run("retains unknown ignorable values and refuses unknown required events during strict catalog restoration", func(t *testing.T) {
		opaque := o(`{"type":"external/opaque","seq":0,"time":-5,"ignorable":true,"data":{"nested":{"seq":40},"content":["opaque"]},"surfaceOp":{"future":{"ref":9}}}`)
		expectEqual(t, eventsValue(must(migrationRestore([]sf.Event{opaque}, nil)).Events), sf.Arr(opaque.With("type", "plugin:external/opaque")))
		_, err := migrationRestore([]sf.Event{opaque.Without("ignorable")}, nil)
		expectErrorText(t, err, "unknown event type")
		_, err = migrationRestore([]sf.Event{fact.With("time", 1.5)}, nil)
		expectErrorText(t, err, "time")
		_, err = migrationRestore([]sf.Event{fact.With("extra", 1)}, nil)
		expectError(t, err, `field|member`)
	})

	for _, version := range []int{0, 1, 2, 3} {
		t.Run("restores a seeded V"+sf.FormatNumber(float64(version))+" chain, including upstream cardinality changes, and reopens V4", func(t *testing.T) {
			seedData := `{"inherited":true}`
			if version < 2 {
				seedData = `{}`
			}
			raw := []string{
				`{"type":"turn/start","data":{"turn":1}}`,
				`{"type":"step/start","data":{"turn":1,"step":1}}`,
				`{"type":"user/message","data":{"id":"user","role":"user","source":{"kind":"user"},"content":[{"type":"text","text":"input"}]},"surfaceOp":"append"}`,
				`{"type":"request/header","data":{"header":{"config":{"provider":"mock","model":"mock"},"system":"seed prompt"},"reason":"initial"}}`,
				`{"type":"step/end","data":{"turn":1,"step":1}}`,
				`{"type":"turn/end","data":{"turn":1,"reason":{"kind":"completed"}}}`,
				`{"type":"session/end-seed","data":` + seedData + `}`,
			}
			rows := make([]sf.Event, len(raw))
			for seq, row := range raw {
				rows[seq] = o(row).With("seq", seq, "time", seq+1)
			}
			source := rows
			if version == 3 {
				source = must(migrationRestoreHistorical(rows, header.With("version", 2, "isSeeded", true))).Events
			}
			var physical *sf.Object
			if version < 2 {
				physical = sf.NewObject("type", "session", "version", version, "id", "identity", "createdAt", 1, "delegationDepth", 0, "parentSession", "ancestor", "seedLength", 6)
			} else {
				physical = physicalHeader(header.With("version", version, "isSeeded", true, "parentSession", "ancestor"))
			}
			before := sf.Stringify(sf.NewObject("physical", physical, "source", eventsValue(source)))
			reader := must(createSessionFormatCatalogWithChildren([]sf.Value{}).CreateRestore(physical, strictCurrent))
			for _, row := range source {
				var value sf.Value = row
				if version == 3 {
					value = must(v2tov3.ReleasedV3SessionFormatCodec.EncodeEvent(row))
				}
				expectNoError(t, reader.DecodeRow(value))
			}
			artifact := must(reader.Finish())
			if sf.HeaderVersion(artifact.Header) != 4 || artifact.InheritedEventCount != 8 {
				t.Fatalf("got v%d cut %d", sf.HeaderVersion(artifact.Header), artifact.InheritedEventCount)
			}
			systems := 0
			for _, event := range artifact.Events {
				if sf.EventType(event) == "system/message" {
					systems++
				}
			}
			if systems != 2 || sf.EventSeq(artifact.Events[len(artifact.Events)-1]) != 8 {
				t.Fatalf("got %d system messages", systems)
			}
			reopened := must(sessionFormatCatalog.CreateRestore(must(sessionFormatCatalog.EncodeCurrentHeader(artifact.Header, 8)), strictCurrent))
			for _, event := range artifact.Events {
				expectNoError(t, reopened.DecodeRow(must(sessionFormatCatalog.EncodeCurrentEvent(event))))
			}
			expectEqual(t, artifactValue(must(reopened.Finish())), artifactValue(artifact))
			if sf.Stringify(sf.NewObject("physical", physical, "source", eventsValue(source))) != before {
				t.Fatal("inputs mutated")
			}
		})
	}

	for _, recovery := range []sf.Recovery{sf.RecoveryStrict, sf.RecoveryRecoverable} {
		t.Run("retains delivery inside a nested inherited prefix during "+string(recovery)+" restoration", func(t *testing.T) {
			physical := physicalHeader(header.With("isSeeded", true, "parentSession", "ancestor"))
			rows := []sf.Event{fact, seed, migrationDelivery(3, "ancestor").With("seq", 2), seed.With("seq", 3)}
			decoder := must(v2tov3.ReleasedV3SessionFormatCodec.CreateDecoder(physical, sf.RecoveryStrict))
			source := &sf.EventCollector{}
			types := map[string]bool{}
			for _, row := range rows {
				expectNoError(t, decoder.DecodeRow(row, source))
				types[sf.EventType(row)] = true
			}
			artifact := must(v2tov3.RestoreReleasedV3Artifact(&sf.Artifact{Header: decoder.Header(), Events: source.Values,
				InheritedEventCount: must(decoder.Finish(source))}, types))
			if artifact.InheritedEventCount != 3 {
				t.Fatalf("cut %d", artifact.InheritedEventCount)
			}
			restored := must(restoreRows(createSessionFormatCatalogWithChildren([]sf.Value{}), physical,
				sf.RestoreOptions{Recovery: recovery, Validation: sf.ValidationCurrent}, eventsValue(rows)...))
			expectEqual(t, artifactValue(restored), artifactValue(&sf.Artifact{Header: artifact.Header.With("version", 4), InheritedEventCount: artifact.InheritedEventCount, Events: artifact.Events}))
		})
	}

	for _, recovery := range []sf.Recovery{sf.RecoveryStrict, sf.RecoveryRecoverable} {
		t.Run("refuses foreign delivery after the final inherited cut during "+string(recovery)+" restoration", func(t *testing.T) {
			rows := []sf.Event{fact, seed, migrationDelivery(3, "ancestor").With("seq", 2), seed.With("seq", 3), migrationDelivery(3, "ancestor").With("seq", 4)}
			_, err := restoreRows(createSessionFormatCatalogWithChildren([]sf.Value{}), physicalHeader(header.With("isSeeded", true, "parentSession", "ancestor")),
				sf.RestoreOptions{Recovery: recovery, Validation: sf.ValidationCurrent}, eventsValue(rows)...)
			expectErrorText(t, err, "wrong Session")
		})
	}
}
