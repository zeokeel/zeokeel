// Port of DSH packages/workflow/workflow-ptc/tests/meta.spec.ts.

package workflowptc_test

import (
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/packages/workflow/workflow"
	"github.com/zeokeel/zeokeel/packages/workflow/workflow-ptc"
)

func TestValidateMetaNormalizes(t *testing.T) {
	meta, err := workflowptc.ValidateMeta(map[string]any{
		"name": "review", "description": "review the diff", "whenToUse": "when a diff exists",
		"phases": []any{
			map[string]any{"title": "scan", "detail": "read the diff", "provider": "p", "model": "m"},
			map[string]any{"title": "report"},
		},
	})
	if err != nil {
		t.Fatalf("valid meta: %v", err)
	}
	if meta.Name != "review" || meta.Description != "review the diff" || meta.WhenToUse != "when a diff exists" {
		t.Fatalf("meta = %+v", meta)
	}
	if len(meta.Phases) != 2 || meta.Phases[0].Title != "scan" || meta.Phases[1].Detail != "" {
		t.Fatalf("phases = %+v", meta.Phases)
	}
	// Omitted optional fields stay absent.
	plain, err := workflowptc.ValidateMeta(map[string]any{"name": "n", "description": "d"})
	if err != nil || plain.WhenToUse != "" || plain.Phases != nil {
		t.Fatalf("plain = %+v (%v)", plain, err)
	}
}

func TestValidateMetaRejections(t *testing.T) {
	cases := []struct {
		name   string
		value  any
		expect []string
	}{
		{"not an object", "meta", []string{"meta must be an object"}},
		{"null", nil, []string{"meta must be an object"}},
		{"array", []any{}, []string{"meta must be an object"}},
		{"unknown field", map[string]any{"name": "n", "description": "d", "nope": true},
			[]string{"meta.nope is not a recognized field (name/description/whenToUse/phases)"}},
		{"missing name", map[string]any{"description": "d"}, []string{"meta.name must be a non-empty string"}},
		{"empty name", map[string]any{"name": "", "description": "d"}, []string{"meta.name must be a non-empty string"}},
		{"missing description", map[string]any{"name": "n"}, []string{"meta.description must be a non-empty string"}},
		{"whenToUse type", map[string]any{"name": "n", "description": "d", "whenToUse": 1},
			[]string{"meta.whenToUse must be a string"}},
		{"phases type", map[string]any{"name": "n", "description": "d", "phases": "x"},
			[]string{"meta.phases must be an array"}},
		{"phase not object", map[string]any{"name": "n", "description": "d", "phases": []any{1}},
			[]string{"meta.phases[0] must be an object"}},
		{"phase unknown field", map[string]any{"name": "n", "description": "d",
			"phases": []any{map[string]any{"title": "t", "extra": 1}}},
			[]string{"meta.phases[0].extra is not a recognized field"}},
		{"phase title", map[string]any{"name": "n", "description": "d", "phases": []any{map[string]any{}}},
			[]string{"meta.phases[0].title must be a non-empty string"}},
		{"phase detail", map[string]any{"name": "n", "description": "d",
			"phases": []any{map[string]any{"title": "t", "detail": 1}}},
			[]string{"meta.phases[0].detail must be a string"}},
		{"phase provider", map[string]any{"name": "n", "description": "d",
			"phases": []any{map[string]any{"title": "t", "provider": 1}}},
			[]string{"meta.phases[0].provider must be a string"}},
		{"phase model", map[string]any{"name": "n", "description": "d",
			"phases": []any{map[string]any{"title": "t", "model": 1}}},
			[]string{"meta.phases[0].model must be a string"}},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			_, err := workflowptc.ValidateMeta(test.value)
			if err == nil {
				t.Fatal("expected META_INVALID")
			}
			workflowError, ok := err.(*workflow.WorkflowError)
			if !ok || workflowError.Code != workflow.META_INVALID {
				t.Fatalf("error = %v", err)
			}
			for _, fragment := range test.expect {
				if !strings.Contains(err.Error(), fragment) {
					t.Fatalf("%v does not mention %q", err, fragment)
				}
			}
		})
	}
}
