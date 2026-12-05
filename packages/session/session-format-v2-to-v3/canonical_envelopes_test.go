// Port of DSH packages/session/session-format-v2-to-v3/tests/canonical-envelopes.spec.ts.

package sessionformatv2tov3

import (
	"testing"

	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
)

const ceHeader = `{"version":2,"id":"canonical-envelopes","createdAt":1,"isSeeded":false,"delegationDepth":0}`

func ceEvent(typ string, seq int, d sf.Value, optional ...any) sf.Event {
	return sf.NewObject("type", typ, "seq", seq, "time", seq+1, "data", d).With(optional...)
}

// ceUser mirrors user(seq, optional = { surfaceOp: 'append' }); pass an
// explicit (possibly empty) optional list to override the default.
func ceUser(seq int, optional ...any) sf.Event {
	if optional == nil {
		optional = []any{"surfaceOp", "append"}
	}
	return ceEvent("user/message", seq, sf.NewObject("id", "user-"+sf.FormatNumber(float64(seq)), "role", "user", "content", j(`[{"type":"text","text":"hello"}]`), "source", j(`{"kind":"user"}`)), optional...)
}

func ceOpening() []sf.Event {
	return []sf.Event{ceEvent("turn/start", 0, j(`{"turn":1}`)), ceEvent("step/start", 1, j(`{"turn":1,"step":1}`))}
}

func ceArtifact(events ...sf.Event) *sf.Artifact {
	if events == nil {
		events = []sf.Event{}
	}
	return &sf.Artifact{Header: o(ceHeader).With("version", 3), InheritedEventCount: 0, Events: events}
}

func ceMigrateWith(events []sf.Event, sourceHeader *sf.Object, cut sf.OptionalCount) (*sf.Artifact, error) {
	if sourceHeader == nil {
		sourceHeader = o(ceHeader)
	}
	return runStage(sourceHeader, cut, "decoded", events)
}

func ceMigrate(events ...sf.Event) (*sf.Artifact, error) {
	return ceMigrateWith(events, nil, sf.Count(0))
}

func ceRestore(value *sf.Artifact) (*sf.Artifact, error) {
	return RestoreReleasedV3Artifact(value, noKnown())
}

func toolLog(isError bool, errValue sf.Value) []sf.Event {
	result := sf.NewObject("turn", 1, "step", 1, "message", sf.NewObject("id", "tool", "role", "user", "source", j(`{"kind":"tool","callId":"call"}`),
		"content", []sf.Value{sf.NewObject("type", "tool-result", "toolCallId", "call", "isError", isError, "content", j(`[{"type":"text","text":"result"}]`))}))
	if !sf.IsUndefined(errValue) {
		result.Set("error", errValue)
	}
	return []sf.Event{
		ceEvent("turn/start", 0, j(`{"turn":1}`)),
		ceEvent("step/start", 1, j(`{"turn":1,"step":1}`)),
		ceEvent("assistant/message", 2, j(`{"turn":1,"step":1,"stream":[],"message":{"id":"assistant","role":"assistant","source":{"kind":"model","provider":"mock","model":"mock"},"content":[{"type":"tool-call","id":"call","name":"read","arguments":"{}"}]}}`), "surfaceOp", "append"),
		ceEvent("tool/call", 3, j(`{"turn":1,"step":1,"callId":"call","name":"read","arguments":"{}"}`)),
		ceEvent("tool/result", 4, result, "surfaceOp", "append", "sourceEventSeqs", sf.Arr(3)),
		ceEvent("step/end", 5, j(`{"turn":1,"step":1}`)),
		ceEvent("turn/end", 6, j(`{"turn":1,"reason":{"kind":"completed"}}`)),
	}
}

func canonicalizeErr(event sf.Event) (err error) {
	defer catch(&err)
	canonicalizeTransformedEvent(event)
	return nil
}

func TestCanonicalV2ToV3Envelopes(t *testing.T) {
	t.Run("renames replacement keys after structural insertion and remaps source-event references", func(t *testing.T) {
		first := ceUser(2)
		replacement := ceUser(3, "surfaceOp", j(`{"op":"replace","start":2,"end":2}`), "sourceEventSeqs", sf.Arr(2))
		source := concat(ceOpening(), []sf.Event{first, replacement})
		before := jsonOf(source)
		target, err := ceMigrate(source...)
		expectNoError(t, err)
		expectEqual(t, eventsValue(target.Events[3:]), []sf.Value{first.With("seq", 3), replacement.With("seq", 4, "surfaceOp", j(`{"op":"replace","startSeq":3,"endSeq":3}`), "sourceEventSeqs", sf.Arr(3))})
		expectEqual(t, target.Events[0], source[0])
		if target.Events[4] == replacement {
			t.Fatal("replacement event reused")
		}
		if target.Events[4].At("data") != replacement.At("data") {
			t.Fatal("replacement data not shared")
		}
		if jsonOf(source) != before {
			t.Fatal("source mutated")
		}
		restored, err := ceRestore(target)
		expectSame(t, restored, err, target)
	})

	t.Run("remaps the seed cut and retains other-session captured references", func(t *testing.T) {
		reference := o(`{"sessionId":"source","label":"source","capturedFormatVersion":2,"capturedThroughSeq":9,"compacted":false,"originalMessages":1,"retainedMessages":1,"omittedMessages":0,"omittedBytes":0,"truncated":false,"inputIndex":0}`)
		captured := ceUser(2)
		source := concat(ceOpening(), []sf.Event{
			captured.With("data", data(captured).With("source", sf.NewObject("kind", "session-reference", "form", "recall", "version", 1, "references", []sf.Value{reference}))),
			ceEvent("session/end-seed", 3, j(`{"inherited":true}`)),
			ceUser(4),
		})
		target, err := ceMigrateWith(source, o(ceHeader).With("isSeeded", true, "parentSession", "parent"), sf.Count(3))
		expectNoError(t, err)
		if target.InheritedEventCount != 4 {
			t.Fatal(target.InheritedEventCount)
		}
		expectEqual(t, target.Events[0], source[0])
		if target.Events[3].At("data") != source[2].At("data") {
			t.Fatal("captured data not shared")
		}
		expectEqual(t, target.Events[4], source[3].With("seq", 4))
		expectEqual(t, target.Events[5], source[4].With("seq", 5))
		expectEqual(t, data(target.Events[3]).At("source").(*sf.Object).At("references"), []sf.Value{reference})
		restored, err := ceRestore(target)
		expectSame(t, restored, err, target)
	})

	for _, c := range []struct {
		name, empty, diagnostic string
	}{
		{"system", `{"system":""}`, `header.system`},
		{"tools", `{"tools":[]}`, `empty optional header fields`},
		{"adapterDefaults", `{"adapterDefaults":{}}`, `empty optional header fields`},
		{"all", `{"system":"","tools":[],"adapterDefaults":{}}`, `header.system`},
	} {
		t.Run("omits empty request/header optionals after extracting system: "+c.name, func(t *testing.T) {
			config := o(`{"provider":"mock","model":"mock"}`)
			request := ceEvent("request/header", 2, sf.NewObject("reason", "initial", "header", sf.NewObject("config", config).With(objectPairs(o(c.empty))...)))
			source := concat(ceOpening(), []sf.Event{request})
			before := jsonOf(source)
			target, err := ceMigrate(source...)
			expectNoError(t, err)
			expectEqual(t, target.Events[3], request.With("seq", 3, "data", sf.NewObject("reason", "initial", "header", sf.NewObject("config", config))))
			if data(target.Events[3]).At("header").(*sf.Object).At("config") != sf.Value(config) {
				t.Fatal("config not shared")
			}
			if jsonOf(source) != before {
				t.Fatal("source mutated")
			}
			restored, err := ceRestore(target)
			expectSame(t, restored, err, target)
			_, err = ceRestore(ceArtifact(source...))
			expectError(t, err, c.diagnostic)
		})
	}

	t.Run("retains nonempty tools and defaults while extracting every nonempty system prompt", func(t *testing.T) {
		tools := j(`[{"name":"read","description":"read","parameters":{}}]`)
		adapterDefaults := j(`{"maxTokens":true}`)
		for _, system := range []sf.Value{sf.Undefined, " "} {
			header := sf.NewObject("config", j(`{"provider":"mock","model":"mock","maxTokens":20}`), "tools", tools, "adapterDefaults", adapterDefaults)
			if !sf.IsUndefined(system) {
				header.Set("system", system)
			}
			target, err := ceMigrate(concat(ceOpening(), []sf.Event{ceEvent("request/header", 2, sf.NewObject("reason", "initial", "header", header))})...)
			expectNoError(t, err)
			targetHeader := data(last(target.Events)).At("header").(*sf.Object)
			expectEqual(t, targetHeader, sf.NewObject("config", j(`{"provider":"mock","model":"mock","maxTokens":20}`), "tools", tools, "adapterDefaults", adapterDefaults))
			if a, ok := targetHeader.At("tools").([]sf.Value); !ok || len(a) == 0 || &a[0] != &tools.([]sf.Value)[0] {
				t.Fatal("tools not shared")
			}
			if targetHeader.At("adapterDefaults") != adapterDefaults {
				t.Fatal("adapterDefaults not shared")
			}
			want := 1
			if !sf.IsUndefined(system) {
				want = 2
			}
			if n := len(filterEvents(target.Events, ofType("system/message"))); n != want {
				t.Fatal(n)
			}
			restored, err := ceRestore(target)
			expectSame(t, restored, err, target)
		}
	})

	for _, c := range []struct{ name, surfaceOp string }{
		{"null", `null`}, {"array", `[]`}, {"scalar", `true`},
		{"missing end", `{"op":"replace","start":0}`},
		{"wrong op", `{"op":"append","start":0,"end":0}`},
		{"extra field", `{"op":"replace","start":0,"end":0,"extra":true}`},
		{"V3 fields", `{"op":"replace","startSeq":0,"endSeq":0}`},
		{"mixed fields", `{"op":"replace","start":0,"endSeq":0}`},
		{"both generations", `{"op":"replace","start":0,"end":0,"startSeq":0,"endSeq":0}`},
		{"negative start", `{"op":"replace","start":-1,"end":0}`},
		{"fractional end", `{"op":"replace","start":0,"end":0.5}`},
		{"current endpoint", `{"op":"replace","start":2,"end":3}`},
	} {
		t.Run("refuses malformed V2 replacement rather than repairing it: "+c.name, func(t *testing.T) {
			_, err := ceMigrate(concat(ceOpening(), []sf.Event{ceUser(2), ceUser(3, "surfaceOp", j(c.surfaceOp), "sourceEventSeqs", sf.Arr(2))})...)
			pattern := `surfaceOp|replace|replacement`
			switch c.name {
			case "negative start":
				pattern = `surface start must be a non-negative safe integer`
			case "fractional end":
				pattern = `surface end must be a non-negative safe integer`
			}
			expectError(t, err, pattern)
		})
	}

	for _, c := range []struct{ name, surfaceOp string }{
		{"extra field", `{"op":"replace","start":0,"end":0,"extra":true}`},
		{"wrong op", `{"op":"append","start":0,"end":0}`},
		{"missing start", `{"op":"replace","startSeq":0,"end":0}`},
		{"missing end", `{"op":"replace","start":0,"endSeq":0}`},
	} {
		t.Run("refuses malformed released markers at transformed-event admission: "+c.name, func(t *testing.T) {
			source := ceUser(1, "surfaceOp", j(c.surfaceOp), "sourceEventSeqs", sf.Arr(0))
			before := jsonOf(source)
			expectErrorContains(t, canonicalizeErr(source), "format v2 user/message at seq 1 requires exact replace fields op/start/end")
			if jsonOf(source) != before {
				t.Fatal("source mutated")
			}
		})
	}

	for _, c := range []struct{ name, surfaceOp string }{
		{"V2 fields", `{"op":"replace","start":0,"end":0}`},
		{"mixed fields", `{"op":"replace","start":0,"endSeq":0}`},
		{"both generations", `{"op":"replace","start":0,"end":0,"startSeq":0,"endSeq":0}`},
		{"empty object", `{}`},
		{"missing end", `{"op":"replace","startSeq":0}`},
		{"extra field", `{"op":"replace","startSeq":0,"endSeq":0,"extra":true}`},
	} {
		t.Run("requires canonical replacement fields on native V3: "+c.name, func(t *testing.T) {
			_, err := ceRestore(ceArtifact(ceUser(0), ceUser(1, "surfaceOp", j(c.surfaceOp), "sourceEventSeqs", sf.Arr(0))))
			expectError(t, err, `exact replace fields`)
		})
	}
}

func TestEventAdmissionModes(t *testing.T) {
	for _, mode := range []string{"migration", "native V3"} {
		mode := mode
		migration := mode == "migration"
		admit := func(events []sf.Event) (*sf.Artifact, error) {
			if migration {
				return ceMigrate(events...)
			}
			return ceRestore(ceArtifact(events...))
		}
		pick := func(m, n string) string {
			if migration {
				return m
			}
			return n
		}
		t.Run(mode+" event admission", func(t *testing.T) {
			for _, typ := range []string{"user/message", "assistant/message", "tool/result"} {
				t.Run("requires a surface marker on "+typ, func(t *testing.T) {
					_, err := admit([]sf.Event{ceEvent(typ, 0, sf.NewObject())})
					expectError(t, err, pick(`requires surfaceOp`, `requires a surfaceOp`))
				})
			}

			for _, typ := range []string{"feedback/record", "assistant/attempt"} {
				t.Run("forbids surface metadata on log-only "+typ, func(t *testing.T) {
					for _, metadata := range [][]any{{"surfaceOp", "append"}, {"sourceEventSeqs", []sf.Value{}}} {
						_, err := admit([]sf.Event{ceEvent(typ, 0, sf.NewObject(), metadata...)})
						expectError(t, err, `unexpected field`)
					}
				})
			}

			for _, c := range []struct {
				name  string
				value sf.Value
			}{{"empty array", []sf.Value{}}, {"nonempty array", sf.Arr(0)}, {"null", nil}, {"boolean", false}} {
				t.Run("forbids assistant sourceEventSeqs: "+c.name, func(t *testing.T) {
					events := toolLog(false, sf.Undefined)
					events[2] = events[2].With("sourceEventSeqs", c.value)
					_, err := admit(events)
					expectError(t, err, pick(`chunk references`, `cannot carry sourceEventSeqs`))
				})
			}

			for _, c := range []struct {
				name  string
				value sf.Value
			}{
				{"empty", []sf.Value{}}, {"scalar", 0.0}, {"null", nil}, {"negative", sf.Arr(-1)}, {"fractional", sf.Arr(0.5)},
				{"unsafe integer", sf.Arr(9007199254740992.0)}, {"current", sf.Arr(3)}, {"future", sf.Arr(4)}, {"duplicate", sf.Arr(0, 0)},
			} {
				t.Run("refuses invalid source-event references: "+c.name, func(t *testing.T) {
					_, err := admit(concat(ceOpening(), []sf.Event{ceUser(2), ceUser(3, "surfaceOp", "append", "sourceEventSeqs", c.value)}))
					expectError(t, err, `sourceEventSeqs`)
				})
			}

			for _, key := range []string{"type", "seq", "time", "data"} {
				t.Run("requires logical envelope member "+key, func(t *testing.T) {
					malformed := ceUser(0).Without(key)
					diagnostic := `lacks required field`
					if migration && key == "type" {
						diagnostic = `unclassified event undefined`
					} else if migration && key == "seq" {
						diagnostic = `source events must be dense`
					}
					_, err := admit([]sf.Event{malformed})
					expectError(t, err, diagnostic)
				})
			}

			for _, c := range []struct {
				name      string
				malformed sf.Event
				message   string
			}{
				{"non-string type", o(`{"type":false,"seq":0,"time":1,"data":{}}`), `type must be a string`},
				{"false ignorable marker", ceUser(0).With("ignorable", false), `ignorable must be true`},
				{"null ignorable marker", ceUser(0).With("ignorable", nil), `ignorable must be true`},
			} {
				t.Run("rejects invalid envelope values: "+c.name, func(t *testing.T) {
					message := c.message
					if migration && c.name == "non-string type" {
						message = `unclassified event false`
					}
					_, err := admit([]sf.Event{c.malformed})
					expectError(t, err, message)
				})
			}

			t.Run("rejects a successful tool result carrying error metadata", func(t *testing.T) {
				_, err := admit(toolLog(false, j(`{"name":"ReadError","code":"READ_FAILED"}`)))
				expectError(t, err, `error metadata for a non-error tool result`)
			})

			for _, errValue := range []sf.Value{sf.Undefined, j(`{"name":"ReadError","code":"READ_FAILED"}`)} {
				t.Run("preserves failed tool results without inventing or deleting error metadata: "+sf.Stringify(errValue), func(t *testing.T) {
					events := toolLog(true, errValue)
					target, err := admit(events)
					expectNoError(t, err)
					result := findEvent(target.Events, ofType("tool/result"))
					if result.At("data") != events[4].At("data") {
						t.Fatal("result data not shared")
					}
					wantSeq, wantSources := 4.0, sf.Arr(3)
					if migration {
						wantSeq, wantSources = 5.0, sf.Arr(4)
					}
					if num(result.At("seq")) != wantSeq {
						t.Fatal(result.At("seq"))
					}
					expectEqual(t, result.At("sourceEventSeqs"), wantSources)
					if got := data(result).At("error"); got != errValue && !(sf.IsUndefined(got) && sf.IsUndefined(errValue)) {
						t.Fatal("error metadata changed")
					}
					restored, err := ceRestore(target)
					expectSame(t, restored, err, target)
				})
			}
		})
	}
}

func TestNativeV3OpaqueEventPreservation(t *testing.T) {
	for _, typ := range []string{"external/future", "tool/code-dispatch-start", "tool/code-dispatch"} {
		t.Run("preserves arbitrary data and surface metadata on ignorable "+typ, func(t *testing.T) {
			for _, d := range []string{`null`, `false`, `["opaque"]`, `{"nested":{"sourceEventSeqs":[900],"surfaceOp":null}}`} {
				for _, metadata := range []string{`{"sourceEventSeqs":null,"surfaceOp":false}`, `{"sourceEventSeqs":[900,900],"surfaceOp":{"future":["opaque"]}}`} {
					source := ceEvent(typ, 0, j(d), "ignorable", true).With(objectPairs(o(metadata))...)
					value := ceArtifact(source)
					before := jsonOf(value)
					restored, err := ceRestore(value)
					expectSame(t, restored, err, value)
					if jsonOf(value) != before {
						t.Fatal("value mutated")
					}
					_, err = ceMigrate(source)
					if typ == "external/future" {
						expectError(t, err, `cannot safely transform unclassified event`)
					} else {
						expectError(t, err, `unexpected field sourceEventSeqs`)
					}
				}
			}
		})
	}

	for _, typ := range []string{"external/future", "tool/code-dispatch-start", "tool/code-dispatch"} {
		t.Run("round-trips ignorable "+typ+" with physical source-event ranges and arbitrary data", func(t *testing.T) {
			for _, d := range []string{`null`, `false`, `["opaque"]`, `{"nested":{"sourceEventSeqs":null}}`} {
				source := ceEvent(typ, 1, j(d), "ignorable", true, "sourceEventSeqs", sf.Arr(0), "surfaceOp", j(`{"future":["opaque"]}`))
				row, err := ReleasedV3SessionFormatCodec.EncodeEvent(source)
				expectNoError(t, err)
				decoder, err := ReleasedV3SessionFormatCodec.CreateDecoder(physical(o(ceHeader).With("version", 3)), sf.RecoveryStrict)
				expectNoError(t, err)
				output := &sf.EventCollector{}
				first := ceEvent("feedback/record", 0, j(`{"text":"prior"}`))
				expectNoError(t, decoder.DecodeRow(first, output))
				expectNoError(t, decoder.DecodeRow(row, output))
				if cut, err := decoder.Finish(output); err != nil || cut != 0 {
					t.Fatal(cut, err)
				}
				expectEqual(t, eventsValue(output.Values), []sf.Value{first, source})
			}
		})
	}

	for _, typ := range []string{"system/message", "user/message", "assistant/message", "tool/result"} {
		t.Run("requires exact replacement envelope fields on "+typ, func(t *testing.T) {
			d := sf.NewObject()
			if typ == "system/message" {
				d = o(`{"turn":1,"step":1,"message":{"id":"system","role":"system","content":[],"source":{"kind":"plugin","plugin":"context"}}}`)
			}
			for _, surfaceOp := range []string{`{"op":"replace","start":0,"end":0}`, `{"op":"replace","startSeq":0,"endSeq":0,"extra":true}`} {
				_, err := ReleasedV3SessionFormatCodec.EncodeEvent(ceEvent(typ, 1, d, "surfaceOp", j(surfaceOp)))
				expectError(t, err, `exact replace fields`)
			}
		})
	}

	for _, system := range []string{`""`, `"prompt"`, `null`, `false`, `[]`, `{}`} {
		t.Run("hard-refuses native header.system "+system+" after corruption", func(t *testing.T) {
			row := ceEvent("request/header", 2, sf.NewObject("reason", "initial", "header", sf.NewObject("config", j(`{"provider":"mock","model":"mock"}`), "system", j(system))))
			for _, recovery := range []sf.Recovery{sf.RecoveryStrict, sf.RecoveryRecoverable} {
				decoder, err := ReleasedV3SessionFormatCodec.CreateDecoder(physical(o(ceHeader).With("version", 3)), recovery)
				expectNoError(t, err)
				output := &sf.EventCollector{}
				if recovery == sf.RecoveryRecoverable {
					expectNoError(t, decoder.DecodeRow(nil, output))
				}
				expectError(t, decoder.DecodeRow(row, output), `header.system`)
				_, err = ReleasedV3SessionFormatCodec.EncodeEvent(row)
				expectError(t, err, `header.system`)
			}
		})
	}
}

func TestNativeV3PhysicalAdmission(t *testing.T) {
	physicalHeader := physical(o(ceHeader).With("version", 3))
	invalidRows := []struct {
		name    string
		invalid sf.Event
		message string
	}{
		{"missing surface marker", ceUser(1, []any{}...), `requires a surfaceOp`},
		{"old replacement", ceUser(1, "surfaceOp", j(`{"op":"replace","start":0,"end":0}`)), `exact replace fields`},
		{"current replacement start", ceUser(1, "surfaceOp", j(`{"op":"replace","startSeq":1,"endSeq":0}`)), `replacement endpoints must reference earlier events`},
		{"future replacement start", ceUser(1, "surfaceOp", j(`{"op":"replace","startSeq":2,"endSeq":0}`)), `replacement endpoints must reference earlier events`},
		{"current replacement end", ceUser(1, "surfaceOp", j(`{"op":"replace","startSeq":0,"endSeq":1}`)), `replacement endpoints must reference earlier events`},
		{"future replacement end", ceUser(1, "surfaceOp", j(`{"op":"replace","startSeq":0,"endSeq":2}`)), `replacement endpoints must reference earlier events`},
		{"empty header optional", ceEvent("request/header", 1, j(`{"reason":"initial","header":{"config":{"provider":"mock","model":"mock"},"tools":[]}}`)), `empty optional header fields`},
		{"contradictory tool result", toolLog(false, j(`{"code":"FAILED"}`))[4].With("seq", 1, "sourceEventSeqs", sf.Arr(0)), `non-error tool result`},
	}

	for _, c := range invalidRows {
		t.Run("rejects "+c.name+" through strict decoding and encoding", func(t *testing.T) {
			decoder, err := ReleasedV3SessionFormatCodec.CreateDecoder(physicalHeader, sf.RecoveryStrict)
			expectNoError(t, err)
			output := &sf.EventCollector{}
			expectNoError(t, decoder.DecodeRow(ceEvent("turn/start", 0, j(`{"turn":1}`)), output))
			expectError(t, decoder.DecodeRow(c.invalid, output), c.message)
			_, err = ReleasedV3SessionFormatCodec.EncodeEvent(c.invalid)
			expectError(t, err, c.message)
		})
	}

	for _, c := range invalidRows {
		t.Run("rejects "+c.name+" even when native catalog validation is transformed", func(t *testing.T) {
			reader, err := emptyKnownCatalog.CreateRestore(physicalHeader, sf.RestoreOptions{Recovery: sf.RecoveryStrict, Validation: sf.ValidationTransformed})
			expectNoError(t, err)
			expectNoError(t, reader.DecodeRow(ceEvent("turn/start", 0, j(`{"turn":1}`))))
			expectError(t, reader.DecodeRow(c.invalid), c.message)
		})
	}

	for _, c := range invalidRows {
		t.Run("discards an incomplete invalid tail containing "+c.name, func(t *testing.T) {
			decoder, err := ReleasedV3SessionFormatCodec.CreateDecoder(physicalHeader, sf.RecoveryRecoverable)
			expectNoError(t, err)
			output := &sf.EventCollector{}
			opening := ceEvent("turn/start", 0, j(`{"turn":1}`))
			expectNoError(t, decoder.DecodeRow(opening, output))
			expectNoError(t, decoder.DecodeRow(c.invalid, output))
			expectNoError(t, decoder.DecodeRow(ceUser(2), output))
			if cut, err := decoder.Finish(output); err != nil || cut != 0 {
				t.Fatal(cut, err)
			}
			expectEqual(t, eventsValue(output.Values), []sf.Value{opening})
		})
	}

	for _, c := range invalidRows {
		t.Run("refuses a later commit after "+c.name, func(t *testing.T) {
			decoder, err := ReleasedV3SessionFormatCodec.CreateDecoder(physicalHeader, sf.RecoveryRecoverable)
			expectNoError(t, err)
			output := &sf.EventCollector{}
			expectNoError(t, decoder.DecodeRow(ceEvent("turn/start", 0, j(`{"turn":1}`)), output))
			expectNoError(t, decoder.DecodeRow(c.invalid, output))
			expectError(t, decoder.DecodeRow(ceEvent("turn/end", 2, j(`{"turn":1,"reason":{"kind":"completed"}}`)), output), c.message)
		})
	}

	seededHeader := physicalHeader.With("isSeeded", true)
	t.Run("retains the accepted seeded cut before a discarded invalid marker", func(t *testing.T) {
		decoder, err := ReleasedV3SessionFormatCodec.CreateDecoder(seededHeader, sf.RecoveryRecoverable)
		expectNoError(t, err)
		output := &sf.EventCollector{}
		first := ceEvent("external/event", 0, sf.NewObject(), "ignorable", true)
		marker := ceEvent("session/end-seed", 1, j(`{"inherited":true}`))
		expectNoError(t, decoder.DecodeRow(first, output))
		expectNoError(t, decoder.DecodeRow(marker, output))
		expectNoError(t, decoder.DecodeRow(ceEvent("session/end-seed", 2, j(`{"inherited":true}`), "surfaceOp", "append"), output))
		expectNoError(t, decoder.DecodeRow(ceUser(3), output))
		if cut, err := decoder.Finish(output); err != nil || cut != 1 {
			t.Fatal(cut, err)
		}
		expectEqual(t, eventsValue(output.Values), []sf.Value{first, marker})
	})

	t.Run("rejects a seeded log whose only inherited marker was discarded", func(t *testing.T) {
		decoder, err := ReleasedV3SessionFormatCodec.CreateDecoder(seededHeader, sf.RecoveryRecoverable)
		expectNoError(t, err)
		output := &sf.EventCollector{}
		expectNoError(t, decoder.DecodeRow(ceEvent("session/end-seed", 0, j(`{"inherited":true}`), "surfaceOp", "append"), output))
		_, err = decoder.Finish(output)
		expectError(t, err, `lacks an accepted inherited end-seed marker`)
		if len(output.Values) != 0 {
			t.Fatal(len(output.Values))
		}
	})

	t.Run("ignores a discarded inherited marker in an unseeded semantic tail", func(t *testing.T) {
		decoder, err := ReleasedV3SessionFormatCodec.CreateDecoder(physicalHeader, sf.RecoveryRecoverable)
		expectNoError(t, err)
		output := &sf.EventCollector{}
		first := ceEvent("external/event", 0, sf.NewObject(), "ignorable", true)
		expectNoError(t, decoder.DecodeRow(first, output))
		expectNoError(t, decoder.DecodeRow(ceUser(1, []any{}...), output))
		expectNoError(t, decoder.DecodeRow(ceEvent("session/end-seed", 2, j(`{"inherited":true}`)), output))
		if cut, err := decoder.Finish(output); err != nil || cut != 0 {
			t.Fatal(cut, err)
		}
		expectEqual(t, eventsValue(output.Values), []sf.Value{first})
	})

	for _, seq := range []int{0, 1} {
		t.Run("rejects an accepted inherited marker at seq "+sf.FormatNumber(float64(seq))+" in an unseeded log with a discarded tail", func(t *testing.T) {
			decoder, err := ReleasedV3SessionFormatCodec.CreateDecoder(physicalHeader, sf.RecoveryRecoverable)
			expectNoError(t, err)
			output := &sf.EventCollector{}
			if seq == 1 {
				expectNoError(t, decoder.DecodeRow(ceEvent("external/event", 0, sf.NewObject(), "ignorable", true), output))
			}
			expectNoError(t, decoder.DecodeRow(ceEvent("session/end-seed", seq, j(`{"inherited":true}`)), output))
			expectNoError(t, decoder.DecodeRow(ceUser(seq+1, []any{}...), output))
			_, err = decoder.Finish(output)
			expectError(t, err, `unseeded Session contains an inherited end-seed marker`)
		})
	}

	t.Run("preserves ordinary untagged markers during recovery", func(t *testing.T) {
		decoder, err := ReleasedV3SessionFormatCodec.CreateDecoder(physicalHeader, sf.RecoveryRecoverable)
		expectNoError(t, err)
		output := &sf.EventCollector{}
		marker := ceEvent("session/end-seed", 0, sf.NewObject())
		expectNoError(t, decoder.DecodeRow(marker, output))
		expectNoError(t, decoder.DecodeRow(ceUser(1, []any{}...), output))
		if cut, err := decoder.Finish(output); err != nil || cut != 0 {
			t.Fatal(cut, err)
		}
		expectEqual(t, eventsValue(output.Values), []sf.Value{marker})
	})

	t.Run("preserves a canonical native artifact through transformed catalog decoding", func(t *testing.T) {
		source := toolLog(false, sf.Undefined)
		rows := []sf.Event{}
		for _, item := range source {
			encoded, err := ReleasedV3SessionFormatCodec.EncodeEvent(item)
			expectNoError(t, err)
			rows = append(rows, encoded)
		}
		output, err := restoreRows(emptyKnownCatalog, physicalHeader, sf.RestoreOptions{Recovery: sf.RecoveryStrict, Validation: sf.ValidationTransformed}, rows...)
		expectNoError(t, err)
		expectArtifactEqual(t, output, ceArtifact(source...))
	})
}

func TestV3FullArtifactRelationships(t *testing.T) {
	for _, metadata := range [][]any{{"surfaceOp", "append"}, {"sourceEventSeqs", []sf.Value{}}} {
		t.Run("defers unclassified required metadata "+sf.Stringify(sf.NewObject(metadata...))+" until vocabulary-aware restoration", func(t *testing.T) {
			required := ceEvent("future/required", 0, sf.NewObject(), metadata...)
			output := &sf.EventCollector{}
			decoder, err := ReleasedV3SessionFormatCodec.CreateDecoder(physical(o(ceHeader).With("version", 3)), sf.RecoveryRecoverable)
			expectNoError(t, err)
			expectNoError(t, decoder.DecodeRow(required, output))
			if cut, err := decoder.Finish(output); err != nil || cut != 0 {
				t.Fatal(cut, err)
			}
			expectEqual(t, eventsValue(output.Values), []sf.Value{required})
			_, err = ceRestore(ceArtifact(output.Values...))
			expectError(t, err, `unknown event type`)
			_, err = RestoreReleasedV3Artifact(ceArtifact(output.Values...), set("future/required"))
			expectError(t, err, `unexpected field`)
		})
	}

	t.Run("admits installed required extension payloads without surface metadata", func(t *testing.T) {
		value := ceArtifact(ceEvent("future/required", 0, j(`{"extension":true}`)))
		restored, err := RestoreReleasedV3Artifact(value, set("future/required"))
		expectSame(t, restored, err, value)
	})

	t.Run("accepts repeated replacement whose endpoints reverse numeric order", func(t *testing.T) {
		source := concat(ceOpening(), []sf.Event{ceUser(2), ceUser(3), ceUser(4),
			ceUser(5, "surfaceOp", j(`{"op":"replace","start":2,"end":3}`), "sourceEventSeqs", sf.Arr(2, 3)),
			ceUser(6, "surfaceOp", j(`{"op":"replace","start":5,"end":4}`), "sourceEventSeqs", sf.Arr(5, 4)),
		})
		target, err := ceMigrate(source...)
		expectNoError(t, err)
		expectEqual(t, target.Events[7].At("surfaceOp"), j(`{"op":"replace","startSeq":6,"endSeq":5}`))
		restored, err := ceRestore(target)
		expectSame(t, restored, err, target)
		native := ceArtifact(ceUser(0), ceUser(1), ceUser(2),
			ceUser(3, "surfaceOp", j(`{"op":"replace","startSeq":0,"endSeq":1}`), "sourceEventSeqs", sf.Arr(0, 1)),
			ceUser(4, "surfaceOp", j(`{"op":"replace","startSeq":3,"endSeq":2}`), "sourceEventSeqs", sf.Arr(3, 2)))
		restored, err = ceRestore(native)
		expectSame(t, restored, err, native)
	})

	for _, c := range []struct {
		name       string
		start, end int
		sources    sf.Value
		message    string
	}{
		{"shadowed endpoint", 2, 4, sf.Arr(2, 4), `range is not on the current surface`},
		{"reversed surface order", 4, 5, sf.Arr(4, 5), `range is not on the current surface`},
		{"missing source-event references", 5, 4, sf.Undefined, `omit a shadowed surface node`},
		{"incomplete source-event references", 5, 4, sf.Arr(5), `omit a shadowed surface node`},
	} {
		t.Run("retains range and source-coverage validation: "+c.name, func(t *testing.T) {
			last := []any{"surfaceOp", sf.NewObject("op", "replace", "start", c.start, "end", c.end)}
			if !sf.IsUndefined(c.sources) {
				last = append(last, "sourceEventSeqs", c.sources)
			}
			source := concat(ceOpening(), []sf.Event{ceUser(2), ceUser(3), ceUser(4),
				ceUser(5, "surfaceOp", j(`{"op":"replace","start":2,"end":3}`), "sourceEventSeqs", sf.Arr(2, 3)),
				ceUser(6, last...),
			})
			target, err := ceMigrate(source...)
			expectNoError(t, err)
			_, err = ceRestore(target)
			expectError(t, err, c.message)
		})
	}

	t.Run("retains advertised tool lifecycle validation after local envelope admission", func(t *testing.T) {
		events := toolLog(true, sf.Undefined)
		events[3] = ceEvent("feedback/record", 3, j(`{"text":"not a tool call"}`))
		target, err := ceMigrate(events...)
		expectNoError(t, err)
		_, err = ceRestore(target)
		expectError(t, err, `not the exact TOOL_NOT_STARTED repair`)
	})
}
