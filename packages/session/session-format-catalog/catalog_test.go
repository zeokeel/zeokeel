// Port of DSH packages/session/session-format-catalog/tests/catalog.spec.ts.

package sessionformatcatalog

import (
	"fmt"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/packages/core/session"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
)

func TestCatalogSuppliesEveryCurrentMessageInterpreter(t *testing.T) {
	// Every event type with a model-visible projection must have its
	// interpreter installed, and the image-offload interpreter rejects a
	// durable reference to an image the message does not have.
	var installed []string
	for _, projection := range CurrentSessionMessageProjections {
		installed = append(installed, projection.Type)
	}
	sort.Strings(installed)
	var required []string
	for typ := range session.MessageProjectionEventTypes {
		required = append(required, typ)
	}
	sort.Strings(required)
	if !slices.Equal(installed, required) {
		t.Fatalf("installed interpreters %q\nrequired %q", installed, required)
	}
	artifact := &sf.Artifact{
		Header: o(t, `{"version":4,"id":"projection-catalog","createdAt":1,"isSeeded":false,"delegationDepth":0}`),
		Events: []sf.Event{
			j(t, `{"type":"user/message","seq":0,"time":1,"surfaceOp":"append","data":{"id":"m","role":"user","source":{"kind":"user"},"content":[{"type":"text","text":"no image"}]}}`).(*sf.Object),
			j(t, `{"type":"image/offload","seq":1,"time":0,"data":{"targets":[{"seq":0,"imageIndexes":[0]}]}}`).(*sf.Object),
		},
	}
	if err := ValidateInstalledCurrentSessionArtifact(artifact); err == nil || !strings.Contains(err.Error(), "image index 0 does not exist") {
		t.Fatalf("got %v", err)
	}
}

func TestCatalogStaticallyOwnsEveryAdjacentEdge(t *testing.T) {
	header := o(t, `{"type":"session","version":0,"id":"catalog","createdAt":1,"seedLength":0,"delegationDepth":0}`)
	if SessionFormatCatalog.CurrentVersion() != SessionFormatVersion {
		t.Fatal("current version")
	}
	result := SessionFormatCatalog.ReadHeader(header)
	if result.Status != "migration-required" || result.StoredVersion != 0 || !result.HasStoredVersion || result.TargetVersion != SessionFormatVersion {
		t.Fatalf("%+v", result)
	}
	expectEqual(t, result.Header, j(t, `{"version":4,"id":"catalog","createdAt":1,"isSeeded":true,"delegationDepth":0}`))

	v1Header := header.With("version", 1)
	artifact, err := restoreAll(t, mustCatalogWithChildren(t), v1Header, strictCurrent,
		j(t, `{"type":"turn/start","seq":0,"time":2,"data":{"turn":1}}`))
	if err != nil {
		t.Fatal(err)
	}
	if !sf.StrictEqual(artifact.Header.At("version"), SessionFormatVersion) || artifact.Header.At("id") != "catalog" {
		t.Fatal(sf.Stringify(artifact.Header))
	}
}

func TestCatalogRestoresInstalledVocabularyWithoutFreezingPayloads(t *testing.T) {
	header := j(t, `{"type":"session","version":4,"id":"current-growth","createdAt":1,"isSeeded":false,"delegationDepth":0}`)
	restore := func(rows ...string) (*sf.Artifact, error) {
		values := make([]sf.Value, len(rows))
		for i, row := range rows {
			values[i] = j(t, row)
		}
		return restoreAll(t, mustCatalogWithChildren(t), header, strictCurrent, values...)
	}
	extended, err := restore(`{"type":"turn/start","seq":0,"time":1,"data":{"turn":1,"postReleaseMember":true}}`)
	if err != nil {
		t.Fatal(err)
	}
	expectEqual(t, sf.EventsValue(extended.Events), j(t, `[{"type":"turn/start","seq":0,"time":1,"data":{"turn":1,"postReleaseMember":true}}]`))

	_, err = restore(`{"type":"ordinary/not-installed","seq":0,"time":1,"data":"future"}`)
	expectErrorMatching(t, err, `unknown event type`)

	extension, err := restore(`{"type":"ordinary/external","seq":0,"time":1,"data":null,"ignorable":true}`)
	if err != nil {
		t.Fatal(err)
	}
	expectEqual(t, sf.EventsValue(extension.Events), j(t, `[{"type":"ordinary/external","seq":0,"time":1,"data":null,"ignorable":true}]`))
}

func TestCatalogRestoresInheritedPrefixesThroughEveryEdge(t *testing.T) {
	for _, version := range []int{0, 1} {
		for _, seedLength := range []int{0, 1} {
			t.Run(fmt.Sprintf("v%d/seed%d", version, seedLength), func(t *testing.T) {
				sourceHeader := o(t, fmt.Sprintf(`{"type":"session","version":%d,"id":"seed-chain","createdAt":1,"parentSession":"parent","seedLength":%d,"delegationDepth":0}`, version, seedLength))
				var rows []sf.Value
				if seedLength > 0 {
					rows = append(rows, j(t, `{"type":"feedback/record","seq":0,"time":1,"data":{"text":"inherited"}}`))
				}
				artifact, err := restoreAll(t, mustCatalogWithChildren(t), sourceHeader, strictCurrent, rows...)
				if err != nil {
					t.Fatal(err)
				}
				if !sf.StrictEqual(artifact.Header.At("version"), SessionFormatVersion) || artifact.InheritedEventCount != seedLength {
					t.Fatal(sf.Stringify(artifactValue(artifact)))
				}
				expectEqual(t, artifact.Events[len(artifact.Events)-1],
					j(t, fmt.Sprintf(`{"type":"session/end-seed","seq":%d,"time":1,"data":{"inherited":true}}`, seedLength)))
				if !sf.StrictEqual(sourceHeader.At("version"), version) {
					t.Fatal("source header mutated")
				}
			})
		}
	}
}

func TestCatalogInsertsV3SystemHeadAndRemapsInheritedCut(t *testing.T) {
	for _, isSeeded := range []bool{false, true} {
		t.Run(fmt.Sprint(isSeeded), func(t *testing.T) {
			header := j(t, fmt.Sprintf(`{"type":"session","version":2,"id":"v2-identity","createdAt":1,"isSeeded":%t,"delegationDepth":0}`, isSeeded))
			rows := []sf.Value{
				j(t, `{"type":"turn/start","seq":0,"time":1,"data":{"turn":1}}`),
				j(t, `{"type":"step/start","seq":1,"time":2,"data":{"turn":1,"step":1}}`),
				j(t, `{"type":"feedback/record","seq":2,"time":3,"data":{"text":"unchanged"}}`),
			}
			if isSeeded {
				rows = append(rows, j(t, `{"type":"session/end-seed","seq":3,"time":4,"data":{"inherited":true}}`))
			}
			before := sf.Stringify(sf.NewObject("header", header, "rows", rows))
			artifact, err := restoreAll(t, mustCatalogWithChildren(t), header, strictCurrent, rows...)
			if err != nil {
				t.Fatal(err)
			}
			inherited, seed := 0, ""
			if isSeeded {
				inherited = 4
				seed = `,{"type":"session/end-seed","seq":4,"time":4,"data":{"inherited":true}}`
			}
			expectEqual(t, artifactValue(artifact), j(t, fmt.Sprintf(`{
				"header":{"version":4,"id":"v2-identity","createdAt":1,"isSeeded":%t,"delegationDepth":0},
				"inheritedEventCount":%d,
				"events":[
					{"type":"turn/start","seq":0,"time":1,"data":{"turn":1}},
					{"type":"step/start","seq":1,"time":2,"data":{"turn":1,"step":1}},
					{"type":"system/message","seq":2,"time":2,"surfaceOp":"append","data":{"turn":1,"step":1,"message":{
						"id":"v2-to-v3-system-9673c4ed630de6c21ea6bd6b573094ea8e5e216843a1b572a68657499ad9667b",
						"role":"system","source":{"kind":"system-prompt"},"content":[]}}},
					{"type":"feedback/record","seq":3,"time":3,"data":{"text":"unchanged"}}%s
				]}`, isSeeded, inherited, seed)))
			if sf.Stringify(sf.NewObject("header", header, "rows", rows)) != before {
				t.Fatal("input mutated")
			}
		})
	}
}

func TestCatalogRefusesUnclassifiedIgnorableV2Events(t *testing.T) {
	for _, options := range []sf.RestoreOptions{strictCurrent, strictTransformed} {
		t.Run(string(options.Validation), func(t *testing.T) {
			header := j(t, `{"type":"session","version":2,"id":"v2-unknown","createdAt":1,"isSeeded":false,"delegationDepth":0}`)
			row := j(t, `{"type":"external/event","seq":0,"time":1,"data":{"extra":["unchanged"]},"ignorable":true}`)
			before := sf.Stringify(sf.NewObject("header", header, "row", row))
			restore, err := mustCatalogWithChildren(t).CreateRestore(header, options)
			if err != nil {
				t.Fatal(err)
			}
			expectErrorMatching(t, restore.DecodeRow(row), `cannot safely transform unclassified event external/event`)
			if sf.Stringify(sf.NewObject("header", header, "row", row)) != before {
				t.Fatal("input mutated")
			}
		})
	}
}

func TestCatalogMigratesFrozenPTCRecordsAndReopens(t *testing.T) {
	for _, version := range []int{0, 1, 2} {
		t.Run(fmt.Sprintf("v%d", version), func(t *testing.T) {
			seeded := ""
			if version == 2 {
				seeded = `,"isSeeded":false`
			}
			sourceHeader := o(t, fmt.Sprintf(`{"type":"session","version":%d,"id":"tools-code-mode:session","createdAt":1,"delegationDepth":0%s}`, version, seeded))
			message := func(id string) string {
				return fmt.Sprintf(`{"id":%q,"role":"user","source":{"kind":"plugin","plugin":"tools-code-mode"},"content":[{"type":"text","text":"tool/code-dispatch-start tools-code-mode tools-ptc"}]}`, id)
			}
			renamed := func(id string) string {
				return fmt.Sprintf(`{"id":%q,"role":"user","source":{"kind":"ptc-mode"},"content":[{"type":"text","text":"tool/code-dispatch-start tools-code-mode tools-ptc"}]}`, id)
			}
			oldID, newID := "tools-code-mode:message", "tools-ptc:message"
			dispatch := `"rootCallId":"tools-code-mode:root","parentCallId":"tools-code-mode:root","subCallId":"tools-code-mode:child","name":"read","arguments":{"text":"tools-code-mode","nested":{"type":"tool/code-dispatch"}}`
			rowText := []string{
				`{"type":"turn/start","seq":0,"time":10,"data":{"turn":1}}`,
				`{"type":"step/start","seq":1,"time":10,"data":{"turn":1,"step":1}}`,
				`{"type":"user/message","seq":2,"time":11,"data":` + message(oldID) + `,"surfaceOp":"append"}`,
				`{"type":"user/message","seq":3,"time":12,"data":` + message(newID) + `,"surfaceOp":"append"}`,
				`{"type":"agent/inbox/spliced","seq":4,"time":13,"data":{"target":"next-turn","start":0,"inserted":[` + message(oldID) + `,` + message(newID) + `]}}`,
				`{"type":"tool/code-dispatch-start","seq":5,"time":14,"data":{` + dispatch + `}}`,
				`{"type":"tool/code-dispatch","seq":6,"time":15,"data":{` + dispatch + `,"isError":false,"content":[{"type":"text","text":"tools-code-mode:child"}]}}`,
				`{"type":"user/message","seq":7,"time":16,"data":` + message("tools-code-mode:replacement") + `,"sourceEventSeqs":[2,3],"surfaceOp":{"op":"replace","start":2,"end":3}}`,
				`{"type":"step/end","seq":8,"time":17,"data":{"turn":1,"step":1}}`,
				`{"type":"turn/end","seq":9,"time":17,"data":{"turn":1,"reason":{"kind":"completed"}}}`,
			}
			rows := make([]sf.Value, len(rowText))
			for i, text := range rowText {
				rows[i] = j(t, text)
			}
			before := sf.Stringify(sf.NewObject("sourceHeader", sourceHeader, "rows", rows))
			artifact, err := restoreAll(t, mustCatalogWithChildren(t), sourceHeader, strictCurrent, rows...)
			if err != nil {
				t.Fatal(err)
			}
			row := func(i int) *sf.Object { return rows[i].(*sf.Object) }
			expected := []sf.Value{
				rows[0], rows[1],
				nil, // expect.objectContaining({ type: 'system/message', seq: 2 })
				row(2).With("seq", 3).With("data", j(t, renamed(oldID))),
				row(3).With("seq", 4).With("data", j(t, renamed(newID))),
				row(4).With("seq", 5).With("data", j(t, `{"target":"next-turn","start":0,"inserted":[`+renamed(oldID)+`,`+renamed(newID)+`]}`)),
				row(5).With("seq", 6).With("type", "tool/ptc-dispatch-start"),
				row(6).With("seq", 7).With("type", "tool/ptc-dispatch"),
				row(7).With("seq", 8).With("sourceEventSeqs", j(t, `[3,4]`)).
					With("surfaceOp", j(t, `{"op":"replace","startSeq":3,"endSeq":4}`)).
					With("data", j(t, renamed("tools-code-mode:replacement"))),
				row(8).With("seq", 9), row(9).With("seq", 10),
			}
			expectEqual(t, artifact.Header, j(t, `{"version":4,"id":"tools-code-mode:session","createdAt":1,"isSeeded":false,"delegationDepth":0}`))
			if artifact.InheritedEventCount != 0 || len(artifact.Events) != len(expected) {
				t.Fatal(eventsJSON(artifact.Events))
			}
			for i, want := range expected {
				if want == nil {
					if sf.EventType(artifact.Events[i]) != "system/message" || sf.EventSeq(artifact.Events[i]) != 2 {
						t.Fatalf("event %d: %s", i, sf.Stringify(artifact.Events[i]))
					}
					continue
				}
				expectEqual(t, artifact.Events[i], want)
			}

			currentHeader, err := SessionFormatCatalog.EncodeCurrentHeader(artifact.Header, artifact.InheritedEventCount)
			if err != nil {
				t.Fatal(err)
			}
			currentRows := make([]sf.Value, len(artifact.Events))
			for i, event := range artifact.Events {
				encoded, err := SessionFormatCatalog.EncodeCurrentEvent(event)
				if err != nil {
					t.Fatal(err)
				}
				currentRows[i] = encoded
			}
			encodedBefore := sf.Stringify(sf.NewObject("currentHeader", currentHeader, "currentRows", currentRows))
			reopened, err := restoreAll(t, SessionFormatCatalog, currentHeader, strictCurrent, currentRows...)
			if err != nil {
				t.Fatal(err)
			}
			expectEqual(t, artifactValue(reopened), artifactValue(artifact))
			if sf.Stringify(sf.NewObject("sourceHeader", sourceHeader, "rows", rows)) != before {
				t.Fatal("source mutated")
			}
			if sf.Stringify(sf.NewObject("currentHeader", currentHeader, "currentRows", currentRows)) != encodedBefore {
				t.Fatal("encoded rows mutated")
			}
		})
	}
}

func TestCatalogRejectsObsoleteRequiredTagsInV3Input(t *testing.T) {
	for _, options := range []sf.RestoreOptions{strictCurrent, strictTransformed} {
		t.Run(string(options.Validation), func(t *testing.T) {
			header := j(t, `{"type":"session","version":3,"id":"native-ptc","createdAt":1,"isSeeded":false,"delegationDepth":0}`)
			for _, typ := range []string{"tool/code-dispatch-start", "tool/code-dispatch"} {
				required := o(t, fmt.Sprintf(`{"type":%q,"seq":0,"time":1,"data":null}`, typ))
				_, err := restoreAll(t, mustCatalogWithChildren(t), header, options, required)
				expectErrorMatching(t, err, `unknown event type`)
				ignorable := required.With("ignorable", true).With("data", j(t, `{"text":"tools-code-mode","source":{"kind":"plugin","plugin":"tools-code-mode"}}`))
				accepted, err := restoreAll(t, mustCatalogWithChildren(t), header, options, ignorable)
				if err != nil {
					t.Fatal(err)
				}
				expectEqual(t, sf.EventsValue(accepted.Events), sf.Arr(ignorable.With("type", "plugin:"+typ)))
			}
		})
	}
}

func TestCatalogRefusesV3DispatchTagCollisionsInV2Input(t *testing.T) {
	for _, options := range []sf.RestoreOptions{strictCurrent, strictTransformed} {
		t.Run(string(options.Validation), func(t *testing.T) {
			header := j(t, `{"type":"session","version":2,"id":"v2-collision","createdAt":1,"isSeeded":false,"delegationDepth":0}`)
			for _, typ := range []string{"tool/ptc-dispatch-start", "tool/ptc-dispatch"} {
				for _, ignorable := range []bool{false, true} {
					row := o(t, fmt.Sprintf(`{"type":%q,"seq":0,"time":1,"data":null}`, typ))
					if ignorable {
						row = row.With("ignorable", true)
					}
					restore, err := mustCatalogWithChildren(t).CreateRestore(header, options)
					if err != nil {
						t.Fatal(err)
					}
					expectErrorMatching(t, restore.DecodeRow(row), `format v2.*ptc-dispatch`)
				}
			}
		})
	}
}

func TestCatalogRenamesV2OwnedIgnorableDispatchTags(t *testing.T) {
	for _, options := range []sf.RestoreOptions{strictCurrent, strictTransformed} {
		t.Run(string(options.Validation), func(t *testing.T) {
			header := j(t, `{"type":"session","version":2,"id":"v2-owned","createdAt":1,"isSeeded":false,"delegationDepth":0}`)
			data := `"rootCallId":"root","parentCallId":"root","subCallId":"child","name":"read","arguments":{}`
			rows := []sf.Value{
				j(t, `{"type":"turn/start","seq":0,"time":1,"data":{"turn":1}}`),
				j(t, `{"type":"tool/code-dispatch-start","seq":1,"time":2,"data":{`+data+`},"ignorable":true}`),
				j(t, `{"type":"tool/code-dispatch","seq":2,"time":3,"data":{`+data+`,"isError":false,"content":[]},"ignorable":true}`),
			}
			artifact, err := restoreAll(t, mustCatalogWithChildren(t), header, options, rows...)
			if err != nil {
				t.Fatal(err)
			}
			expectEqual(t, sf.EventsValue(artifact.Events), sf.Arr(
				rows[0],
				rows[1].(*sf.Object).With("type", "tool/ptc-dispatch-start"),
				rows[2].(*sf.Object).With("type", "tool/ptc-dispatch"),
			))
		})
	}
}

func TestCatalogRefusesV3DeliveryMarkerInV2Input(t *testing.T) {
	for _, options := range []sf.RestoreOptions{strictCurrent, strictTransformed} {
		t.Run(string(options.Validation), func(t *testing.T) {
			header := j(t, `{"type":"session","version":2,"id":"future-delivery","createdAt":1,"isSeeded":false,"delegationDepth":0}`)
			_, err := restoreAll(t, mustCatalogWithChildren(t), header, options,
				j(t, `{"type":"feedback/record","seq":0,"time":1,"data":{"text":"unaccepted"}}`),
				j(t, `{"type":"session-log-deepseek/delivery-accepted","seq":1,"time":2,"data":{"sessionId":"future-delivery","throughSeq":0,"sessionFormatVersion":3}}`))
			expectErrorMatching(t, err, `format v2 delivery marker claims target format v3`)
		})
	}
}

func TestCatalogFinishesStreamingMigrationWithTargetHeaderAndDenseRows(t *testing.T) {
	artifact, err := restoreAll(t, mustCatalogWithChildren(t),
		j(t, `{"type":"session","version":1,"id":"streaming","createdAt":1,"delegationDepth":0}`), strictCurrent,
		j(t, `{"type":"feedback/record","seq":0,"time":2,"data":{"text":"retained"}}`))
	if err != nil {
		t.Fatal(err)
	}
	if !sf.StrictEqual(artifact.Header.At("version"), 4) || artifact.Header.At("id") != "streaming" || artifact.InheritedEventCount != 0 ||
		len(artifact.Events) != 1 || sf.EventType(artifact.Events[0]) != "feedback/record" || sf.EventSeq(artifact.Events[0]) != 0 {
		t.Fatal(sf.Stringify(artifactValue(artifact)))
	}
}

func TestHistoricalCatalogUsesV3VocabularyForIgnorableEvents(t *testing.T) {
	header := j(t, `{"type":"session","version":3,"id":"old-extension","createdAt":1,"isSeeded":false,"delegationDepth":0}`)
	rows := []sf.Value{
		j(t, `{"type":"feedback/record","seq":0,"time":1,"data":{"text":"saved"}}`),
		j(t, `{"type":"developer/message","seq":1,"time":2,"ignorable":true,"surfaceOp":"append","sourceEventSeqs":[0],"data":{"content":[{"type":"tool-result","toolCallId":"opaque","content":[]}],"vendor":true}}`),
	}
	historical, err := restoreAll(t, HistoricalSessionFormatCatalog, header, strictCurrent, rows...)
	if err != nil {
		t.Fatal(err)
	}
	expectEqual(t, sf.EventsValue(historical.Events), rows)
	current, err := restoreAll(t, mustCatalogWithChildren(t), header, strictCurrent, rows...)
	if err != nil {
		t.Fatal(err)
	}
	expectEqual(t, sf.EventsValue(current.Events), sf.Arr(rows[0], rows[1].(*sf.Object).With("type", "plugin:developer/message")))
}

func TestHistoricalCatalogRestoresWithoutCatalogCompletionEdge(t *testing.T) {
	header := o(t, `{"type":"session","version":2,"id":"historical","createdAt":1,"isSeeded":false,"delegationDepth":0}`)
	if HistoricalSessionFormatCatalog.ReadHeader(header).Status != "migration-required" {
		t.Fatal("status")
	}
	for _, options := range []sf.RestoreOptions{strictCurrent, strictTransformed} {
		restored, err := restoreAll(t, HistoricalSessionFormatCatalog, header, options)
		if err != nil {
			t.Fatal(err)
		}
		if !sf.StrictEqual(restored.Header.At("version"), 3) {
			t.Fatal(sf.Stringify(restored.Header))
		}
		again, err := restoreAll(t, HistoricalSessionFormatCatalog, header.With("version", 3), options)
		if err != nil {
			t.Fatal(err)
		}
		expectEqual(t, artifactValue(again), artifactValue(restored))
	}
}
