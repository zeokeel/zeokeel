// Port of DSH packages/session/session-format-catalog/tests/preset-migration.spec.ts.

package sessionformatcatalog

import (
	"fmt"
	"testing"

	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
)

func TestCatalogMigratesSeededPresetSelections(t *testing.T) {
	for _, version := range []int{0, 1, 2} {
		t.Run(fmt.Sprintf("v%d", version), func(t *testing.T) {
			header := o(t, fmt.Sprintf(`{"type":"session","version":%d,"id":"code","createdAt":1,"parentSession":"parent","delegationDepth":0,"agentPreset":"code"}`, version))
			if version == 2 {
				header.Set("isSeeded", true)
			} else {
				header.Set("seedLength", 2)
			}
			selections := []string{"code", "standard", "code", "minimal", "code"}
			var rows []sf.Value
			for index, preset := range selections {
				seq := index
				if version == 2 && index >= 2 {
					seq++
				}
				rows = append(rows, sf.NewObject("type", "agent-preset/selected", "seq", seq, "time", index+1, "data", sf.NewObject("agentPreset", preset)))
			}
			source := rows
			if version == 2 {
				source = append(append(append([]sf.Value{}, rows[:2]...), j(t, `{"type":"session/end-seed","seq":2,"time":2,"data":{"inherited":true}}`)), rows[2:]...)
			}
			before := sf.Stringify(sf.NewObject("header", header, "source", source))
			artifact, err := restoreAll(t, mustCatalogWithChildren(t), header, strictCurrent, source...)
			if err != nil {
				t.Fatal(err)
			}
			h := artifact.Header
			if !sf.StrictEqual(h.At("version"), SessionFormatVersion) || h.At("id") != "code" || h.At("agentPreset") != "ptc" || h.At("isSeeded") != true {
				t.Fatal(sf.Stringify(h))
			}
			if artifact.InheritedEventCount != 2 {
				t.Fatal(artifact.InheritedEventCount)
			}
			var seqs []sf.Value
			var presets []sf.Value
			for _, event := range artifact.Events {
				seqs = append(seqs, sf.EventSeq(event))
				if sf.EventType(event) == "agent-preset/selected" {
					presets = append(presets, sf.EventData(event))
				}
			}
			expectEqual(t, seqs, j(t, `[0,1,2,3,4,5]`))
			expectEqual(t, presets, j(t, `[{"agentPreset":"ptc"},{"agentPreset":"standard"},{"agentPreset":"ptc"},{"agentPreset":"minimal"},{"agentPreset":"ptc"}]`))
			if sf.EventType(artifact.Events[2]) != "session/end-seed" || !sf.DeepEqual(sf.EventData(artifact.Events[2]), j(t, `{"inherited":true}`)) {
				t.Fatal(sf.Stringify(artifact.Events[2]))
			}
			if sf.Stringify(sf.NewObject("header", header, "source", source)) != before {
				t.Fatal("input mutated")
			}
		})
	}
}

func TestCatalogKeepsV3CustomPresetNamedCode(t *testing.T) {
	header := j(t, `{"type":"session","version":3,"id":"native","createdAt":1,"isSeeded":false,"delegationDepth":0,"agentPreset":"code"}`)
	row := j(t, `{"type":"agent-preset/selected","seq":0,"time":1,"data":{"agentPreset":"code"}}`)
	artifact, err := restoreAll(t, mustCatalogWithChildren(t), header, strictCurrent, row)
	if err != nil {
		t.Fatal(err)
	}
	if artifact.Header.At("agentPreset") != "code" {
		t.Fatal(sf.Stringify(artifact.Header))
	}
	expectEqual(t, sf.EventsValue(artifact.Events), sf.Arr(row))
}
