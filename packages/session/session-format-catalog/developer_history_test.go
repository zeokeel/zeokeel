// Port of DSH packages/session/session-format-catalog/tests/developer-history.spec.ts.

package sessionformatcatalog

import (
	"fmt"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
	v3 "github.com/zeokeel/zeokeel/packages/session/session-format-v3-to-v4"
)

func TestCatalogDefersIgnorableDeveloperInterpretation(t *testing.T) {
	for _, knowsDeveloper := range []bool{false, true} {
		t.Run(fmt.Sprint(knowsDeveloper), func(t *testing.T) {
			header := o(t, `{"version":4,"id":"opaque-developer","createdAt":1,"isSeeded":false,"delegationDepth":0}`)
			events := []sf.Value{
				j(t, `{"type":"developer/message","seq":0,"time":1,"ignorable":true,"surfaceOp":{"future":true},"data":{"message":{"role":"developer","source":{"kind":"plugin"}},"future":true}}`),
				j(t, `{"type":"turn/start","seq":1,"time":2,"data":{"turn":1}}`),
				j(t, `{"type":"step/start","seq":2,"time":3,"data":{"turn":1,"step":1}}`),
			}
			known := map[string]bool{"developer/message": true, "turn/start": true, "step/start": true}
			if !knowsDeveloper {
				delete(known, "developer/message")
			}
			options := SessionFormatCatalogOptions
			options.RestoreCurrent = func(candidate *sf.Artifact) (*sf.Artifact, error) {
				return v3.RestoreReleasedV4Artifact(candidate, known)
			}
			catalog, err := sf.CreateSessionFormatCatalog(options)
			if err != nil {
				t.Fatal(err)
			}
			physical, err := SessionFormatCatalog.EncodeCurrentHeader(header, 0)
			if err != nil {
				t.Fatal(err)
			}
			artifact, err := restoreAll(t, catalog, physical, strictCurrent, events...)
			if knowsDeveloper {
				if err == nil {
					t.Fatal("expected a refusal")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			expectEqual(t, artifactValue(artifact), sf.NewObject("header", header, "inheritedEventCount", 0, "events", events))
		})
	}
}

// "stores only the activated name in each addition" is a TypeScript type-level
// assertion (expectTypeOf); v4events.ToolAdditionBlock carries only toolName.

// toolHistoryStates is DSH toolStates(): the `search` definition after each
// tool-addition/tool-removal block on the current surface.
func toolHistoryStates(t *testing.T, s *session.Session) []sf.Value {
	t.Helper()
	events := s.SnapshotEvents(0, s.Seq())
	var initial *sf.Object
	for _, event := range events {
		if event.Type == "request/header" {
			data, _ := sf.AsObject(event.Data)
			initial = data
			break
		}
	}
	if initial == nil {
		t.Fatal("missing initial request header")
	}
	active := map[string]sf.Value{}
	if header, ok := sf.AsObject(initial.At("header")); ok {
		if tools, ok := sf.AsArray(header.At("tools")); ok {
			for _, tool := range tools {
				if record, ok := sf.AsObject(tool); ok {
					name, _ := record.At("name").(string)
					active[name] = tool
				}
			}
		}
	}
	states := []sf.Value{active["search"]}
	for _, seq := range s.Surface().Nodes() {
		event := events[seq]
		if event.Type != "developer/message" {
			continue
		}
		data, _ := sf.AsObject(event.Data)
		message, _ := sf.AsObject(data.At("message"))
		content, _ := sf.AsArray(message.At("content"))
		headerSeq, _ := data.At("headerSeq").(float64)
		for _, block := range content {
			record, _ := sf.AsObject(block)
			switch record.At("type") {
			case "tool-addition":
				source, ok := sf.AsObject(events[int(headerSeq)].Data)
				if !ok {
					t.Fatal("missing referenced header")
				}
				sourceHeader, _ := sf.AsObject(source.At("header"))
				tools, _ := sf.AsArray(sourceHeader.At("tools"))
				name, _ := record.At("toolName").(string)
				found := false
				for _, tool := range tools {
					toolRecord, _ := sf.AsObject(tool)
					if toolRecord.At("name") == name {
						active[name] = tool
						found = true
						break
					}
				}
				if !found {
					t.Fatal("missing referenced definition")
				}
			case "tool-removal":
				name, _ := record.At("toolName").(string)
				delete(active, name)
			default:
				continue
			}
			tool, ok := active["search"]
			if !ok {
				states = append(states, sf.Undefined)
				continue
			}
			states = append(states, tool)
		}
	}
	return states
}

// restoreThroughCatalog is DSH restore(): the current writer, the installed
// catalog restore, and detached adoption.
func restoreThroughCatalog(t *testing.T, s *session.Session) *session.Session {
	t.Helper()
	header, err := SessionFormatCatalog.EncodeCurrentHeader(s.Header().ToObject().With("delegationDepth", 0), int(s.InheritedEventCount()))
	if err != nil {
		t.Fatal(err)
	}
	restore, err := SessionFormatCatalog.CreateRestore(header, strictCurrent)
	if err != nil {
		t.Fatal(err)
	}
	for _, event := range s.SnapshotEvents(0, s.Seq()) {
		row, err := SessionFormatCatalog.EncodeCurrentEvent(event.ToObject())
		if err != nil {
			t.Fatal(err)
		}
		if err := restore.DecodeRow(row); err != nil {
			t.Fatal(err)
		}
	}
	artifact, err := restore.Finish()
	if err != nil {
		t.Fatal(err)
	}
	adoptedHeader, err := session.ValidateRestoredSessionHeader(session.SessionID(artifact.Header.At("id").(string)), artifact.Header)
	if err != nil {
		t.Fatal(err)
	}
	seed := make([]session.SessionEvent, len(artifact.Events))
	for i, event := range artifact.Events {
		if seed[i], err = session.EventFromValue(event); err != nil {
			t.Fatal(err)
		}
	}
	adopted, err := session.RestoreSession(adoptedHeader.ID, seed, adoptedHeader,
		session.SessionLogOffset(artifact.InheritedEventCount), session.SeedDetached, nil)
	if err != nil {
		t.Fatal(err)
	}
	return adopted
}

func TestReconstructsToolHistoryAfterRestartAndFork(t *testing.T) {
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	if _, err := root.Plugin(session.Plugin{}, nil); err != nil {
		t.Fatal(err)
	}
	sessions, _ := cordis.Get(root, session.Key)
	tools := func(description string, properties string) sf.Value {
		return j(t, fmt.Sprintf(`{"name":"search","description":%q,"parameters":{"type":"object","properties":%s}}`, description, properties))
	}
	initial := tools("Initial", "{}")
	first := j(t, `{"name":"search","description":"First","parameters":{"type":"object","properties":{"query":{"type":"string"}}},"deferLoading":true}`)
	second := tools("Second", `{"limit":{"type":"number"}}`)
	third := tools("Third", `{"exact":{"type":"boolean"}}`)
	expected := []sf.Value{initial, first, sf.Undefined, second, third}

	parent, err := sessions.Create(root, "tool-history", nil)
	if err != nil {
		t.Fatal(err)
	}
	appendRaw := func(eventType string, data any, surface *session.SurfaceIntent) session.SessionEvent {
		event, err := parent.Append(eventType, data, surface)
		if err != nil {
			t.Fatal(err)
		}
		return event
	}
	appendTool := func(turn int, tool sf.Value) session.SessionEvent {
		headerData := map[string]any{
			"reason": "change",
			"header": map[string]any{"config": map[string]any{"provider": "test", "model": "test"}, "tools": []any{tool}},
		}
		header := appendRaw(session.EventRequestHeader, headerData, nil)
		record, _ := sf.AsObject(tool)
		name, _ := record.At("name").(string)
		return appendRaw(session.EventDeveloperMessage, map[string]any{
			"turn": float64(turn), "step": 1, "headerSeq": float64(header.Seq),
			"message": llm.CreateDeveloperMessage([]llm.ContentBlock{llm.ToolAdditionBlock(name)},
				llm.MessageSource{Kind: "tool-registry"}),
		}, &session.SurfaceIntent{SurfaceOp: session.AppendOp})
	}
	appendRaw(session.EventTurnStart, map[string]any{"turn": 1}, nil)
	appendRaw(session.EventStepStart, session.StepData{Turn: 1, Step: 1}, nil)
	initialHeader := map[string]any{
		"reason": "initial",
		"header": map[string]any{"config": map[string]any{"provider": "test", "model": "test"}, "tools": []any{initial}},
	}
	appendRaw(session.EventRequestHeader, initialHeader, nil)
	appendTool(1, first)
	appendRaw(session.EventDeveloperMessage, map[string]any{
		"turn": 1, "step": 1,
		"message": llm.CreateDeveloperMessage([]llm.ContentBlock{llm.ToolRemovalBlock("search")},
			llm.MessageSource{Kind: "tool-registry"}),
	}, &session.SurfaceIntent{SurfaceOp: session.AppendOp})
	appendTool(1, second)
	appendRaw(session.EventStepEnd, session.StepData{Turn: 1, Step: 1}, nil)
	boundary := appendRaw(session.EventTurnEnd, map[string]any{"turn": 1, "reason": map[string]any{"kind": "completed"}}, nil).Seq
	appendRaw(session.EventTurnStart, map[string]any{"turn": 2}, nil)
	appendRaw(session.EventStepStart, session.StepData{Turn: 2, Step: 1}, nil)
	appendTool(2, third)
	appendRaw(session.EventStepEnd, session.StepData{Turn: 2, Step: 1}, nil)
	appendRaw(session.EventTurnEnd, map[string]any{"turn": 2, "reason": map[string]any{"kind": "completed"}}, nil)

	expectEqual(t, statesValue(toolHistoryStates(t, parent)), statesValue(expected))
	expectEqual(t, statesValue(toolHistoryStates(t, restoreThroughCatalog(t, parent))), statesValue(expected))

	// The fork inherits the prefix through the first turn: the third addition
	// is gone.
	childHeader := session.SessionHeader{
		Version: session.SessionFormatVersion, ID: "tool-history-fork", CreatedAt: parent.Header().CreatedAt,
		ParentSession: parent.ID(), IsSeeded: true, DelegationDepth: parent.Header().DelegationDepth,
	}
	seed := session.BuildForkSeed(parent.SnapshotEvents(0, parent.Seq()), boundary)
	cut := session.SessionLogOffset(boundary + 1)
	child, err := session.NewSession(childHeader.ID, seed, &childHeader, &cut, nil)
	if err != nil {
		t.Fatal(err)
	}
	expectEqual(t, statesValue(toolHistoryStates(t, restoreThroughCatalog(t, child))), statesValue(expected[:4]))
}

// statesValue renders the definition states as one JSON array (absent = null).
func statesValue(states []sf.Value) sf.Value {
	out := make([]sf.Value, len(states))
	for i, state := range states {
		if state == nil || sf.IsUndefined(state) {
			out[i] = nil
		} else {
			out[i] = state
		}
	}
	return sf.Arr(out...)
}
