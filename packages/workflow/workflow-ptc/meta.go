// Port of DSH packages/workflow/workflow-ptc/src/meta.ts.
//
// Meta validation checks caller-provided DATA against the WorkflowMeta
// contract and rejects every violation by name. Meta arrives as schema-checked
// JSON data, never evaluated script text; model-written JavaScript executes
// inside the confined PTC process.

package workflowptc

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/zeokeel/zeokeel/packages/workflow/workflow"
)

// metaFields are the recognized `meta` members.
var metaFields = map[string]bool{"name": true, "description": true, "whenToUse": true, "phases": true}

// phaseFields are the recognized `meta.phases[i]` members.
var phaseFields = map[string]bool{"title": true, "detail": true, "provider": true, "model": true}

// ValidateMeta validates a caller-provided meta value against the
// WorkflowMeta contract and returns a normalized copy. It fails with
// `META_INVALID` naming every violation.
func ValidateMeta(value any) (workflow.WorkflowMeta, error) {
	meta, violations := validateMetaShape(value)
	if len(violations) > 0 {
		return workflow.WorkflowMeta{}, workflow.NewWorkflowError("invalid meta: "+strings.Join(violations, "; "), workflow.META_INVALID, nil)
	}
	return meta, nil
}

// validateMetaShape collects meta shape violations for a plain JSON value.
func validateMetaShape(value any) (workflow.WorkflowMeta, []string) {
	violations := []string{}
	record, ok := value.(map[string]any)
	if !ok {
		if value == nil {
			return workflow.WorkflowMeta{}, []string{"meta must be an object"}
		}
		if _, isSlice := value.([]any); isSlice {
			return workflow.WorkflowMeta{}, []string{"meta must be an object"}
		}
		return workflow.WorkflowMeta{}, []string{"meta must be an object"}
	}
	for key := range record {
		if !metaFields[key] {
			violations = append(violations, "meta."+key+" is not a recognized field (name/description/whenToUse/phases)")
		}
	}
	name, nameOK := record["name"].(string)
	if !nameOK || name == "" {
		violations = append(violations, "meta.name must be a non-empty string")
	}
	description, descriptionOK := record["description"].(string)
	if !descriptionOK || description == "" {
		violations = append(violations, "meta.description must be a non-empty string")
	}
	whenToUse := ""
	whenToUseSet := false
	if raw, present := record["whenToUse"]; present {
		text, ok := raw.(string)
		if !ok {
			violations = append(violations, "meta.whenToUse must be a string")
		} else {
			whenToUse, whenToUseSet = text, true
		}
	}
	var phases []workflow.WorkflowPhase
	phasesSet := false
	if raw, present := record["phases"]; present {
		phasesSet = true
		list, ok := raw.([]any)
		if !ok {
			violations = append(violations, "meta.phases must be an array")
		} else {
			phases = make([]workflow.WorkflowPhase, 0, len(list))
			for index, item := range list {
				prefix := fmt.Sprintf("meta.phases[%d]", index)
				entry, ok := item.(map[string]any)
				if !ok {
					violations = append(violations, prefix+" must be an object")
					continue
				}
				for key := range entry {
					if !phaseFields[key] {
						violations = append(violations, prefix+"."+key+" is not a recognized field")
					}
				}
				title, titleOK := entry["title"].(string)
				if !titleOK || title == "" {
					violations = append(violations, prefix+".title must be a non-empty string")
				}
				phase := workflow.WorkflowPhase{Title: title}
				if value, present := entry["detail"]; present {
					text, ok := value.(string)
					if !ok {
						violations = append(violations, prefix+".detail must be a string")
					} else {
						phase.Detail = text
					}
				}
				if value, present := entry["provider"]; present {
					text, ok := value.(string)
					if !ok {
						violations = append(violations, prefix+".provider must be a string")
					} else {
						phase.Provider = text
					}
				}
				if value, present := entry["model"]; present {
					text, ok := value.(string)
					if !ok {
						violations = append(violations, prefix+".model must be a string")
					} else {
						phase.Model = text
					}
				}
				if len(violations) == 0 {
					phases = append(phases, phase)
				}
			}
		}
	}
	if len(violations) > 0 {
		return workflow.WorkflowMeta{}, violations
	}
	meta := workflow.WorkflowMeta{Name: name, Description: description}
	if whenToUseSet {
		meta.WhenToUse = whenToUse
	}
	if phasesSet {
		meta.Phases = phases
	}
	return meta, violations
}

// metaDataOf converts a typed meta block into the plain JSON data the shape
// validator consumes (the typed contract cannot carry unknown fields).
func metaDataOf(meta workflow.WorkflowMeta) (any, error) {
	raw, err := json.Marshal(meta)
	if err != nil {
		return nil, err
	}
	var data any
	if err := json.Unmarshal(raw, &data); err != nil {
		return nil, err
	}
	return data, nil
}
