// Port of DSH packages/session/session-format-v2-to-v3/tests/preset-migration.spec.ts.
//
// Released preset references change after strict source admission without rewriting opaque ids.

package sessionformatv2tov3

import (
	"testing"

	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
)

const presetHeader = `{"version":2,"id":"code","createdAt":1,"isSeeded":false,"delegationDepth":0}`

func presetMigrate(t *testing.T, event sf.Event) (sf.Event, error) {
	t.Helper()
	header := o(presetHeader)
	target, err := SessionFormatV2ToV3.MigrateHeader(header)
	expectNoError(t, err)
	stage, err := SessionFormatV2ToV3.CreateStage(sf.MigrationStageInput{SourceHeader: header, TargetHeader: target, SourceInheritedEventCount: sf.Count(0), SourceKind: "decoded"})
	expectNoError(t, err)
	collector := &sf.EventCollector{}
	if err := stage.TransformEvent(event, collector); err != nil {
		return nil, err
	}
	cut, err := stage.Finish(collector)
	expectNoError(t, err)
	if cut != 0 {
		t.Fatal(cut)
	}
	if len(collector.Values) == 0 {
		return nil, nil
	}
	return collector.Values[0], nil
}

func TestReleasedCodePresetReferences(t *testing.T) {
	for _, preset := range []sf.Value{sf.Undefined, "code", "ptc", "standard", "minimal", "custom-agent", "code-custom", "Code"} {
		t.Run("migrates only the exact legacy header preset ("+jsString(preset)+")", func(t *testing.T) {
			source := o(presetHeader)
			if !sf.IsUndefined(preset) {
				source.Set("agentPreset", preset)
			}
			before := sf.Stringify(source)
			got, err := SessionFormatV2ToV3.MigrateHeader(source)
			expectNoError(t, err)
			want := source.With("version", 3)
			if preset == "code" {
				want.Set("agentPreset", "ptc")
			}
			expectEqual(t, got, want)
			if sf.Stringify(source) != before {
				t.Fatal("source header mutated")
			}
		})
	}

	for _, preset := range []string{"code", "ptc", "standard", "minimal", "custom-agent", "code-custom", "Code"} {
		t.Run("preserves admitted selection metadata ("+preset+")", func(t *testing.T) {
			event := sf.NewObject("type", "agent-preset/selected", "seq", 0, "time", -7, "ignorable", true, "data", sf.NewObject("agentPreset", preset))
			before := sf.Stringify(event)
			output, err := presetMigrate(t, event)
			expectNoError(t, err)
			want := preset
			if preset == "code" {
				want = "ptc"
			}
			expectEqual(t, output, event.With("data", data(event).With("agentPreset", want)))
			if sf.Stringify(event) != before {
				t.Fatal("source event mutated")
			}
		})
	}

	for _, d := range []string{`null`, `[]`, `{}`, `{"agentPreset":1}`} {
		t.Run("refuses a malformed durable selection ("+d+")", func(t *testing.T) {
			_, err := presetMigrate(t, sf.NewObject("type", "agent-preset/selected", "seq", 0, "time", 1, "data", j(d)))
			expectSessionFormatError(t, err)
		})
	}

	for _, fields := range []string{
		`{"extension":"code","data":{"agentPreset":"code"}}`,
		`{"data":{"agentPreset":"code","extension":{"agentPreset":"code"}}}`,
	} {
		t.Run("refuses unaudited selection fields ("+fields+")", func(t *testing.T) {
			_, err := presetMigrate(t, sf.NewObject("type", "agent-preset/selected", "seq", 0, "time", 1).With(objectPairs(o(fields))...))
			expectError(t, err, `unexpected field extension`)
		})
	}

	t.Run("refuses sparse source sequences", func(t *testing.T) {
		_, err := presetMigrate(t, sf.NewObject("type", "agent-preset/selected", "seq", 19, "time", 1, "data", j(`{"agentPreset":"code"}`)))
		expectError(t, err, `source events must be dense`)
	})

	t.Run("refuses unclassified preset-looking events even when ignorable", func(t *testing.T) {
		_, err := presetMigrate(t, sf.NewObject("type", "external/selected", "seq", 0, "time", 1, "ignorable", true, "data", j(`{"agentPreset":"code","code":"code"}`)))
		expectUnsupported(t, err)
	})
}
