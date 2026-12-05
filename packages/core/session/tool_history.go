// Port of DSH packages/core/session/src/tool-history.ts.
//
// Stateful reconstruction of historical tool definitions for request projection.

package session

import (
	"fmt"
	"slices"

	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
)

type historicalTool struct {
	schema llm.ToolSchema
	// json is the logged definition's JSON text (DSH JSON.stringify).
	json string
}

// ToolHistoryProjection folds committed headers and developer messages
// independently of model capability.
type ToolHistoryProjection struct {
	headers     map[SessionSeq][]historicalTool
	declared    map[string]historicalTool
	active      []historicalTool
	available   map[string]bool
	hasBaseline bool
	history     llm.ToolHistory
}

// NewToolHistoryProjection returns an empty projection.
func NewToolHistoryProjection() *ToolHistoryProjection {
	return &ToolHistoryProjection{
		headers:   map[SessionSeq][]historicalTool{},
		declared:  map[string]historicalTool{},
		available: map[string]bool{},
		history:   llm.ToolHistory{Tools: []llm.ToolSchema{}, Updates: []llm.ToolHistoryUpdate{}},
	}
}

func headerTools(event SessionEvent) []historicalTool {
	list, _ := isArray(get(get(event.Data, "header"), "tools"))
	tools := make([]historicalTool, 0, len(list))
	for _, item := range list {
		raw, err := sf.MarshalJS(item)
		if err != nil {
			continue
		}
		var schema llm.ToolSchema
		if jsonUnmarshal(raw, &schema) != nil {
			continue
		}
		tools = append(tools, historicalTool{schema: schema, json: string(raw)})
	}
	return tools
}

func schemas(tools []historicalTool) []llm.ToolSchema {
	out := make([]llm.ToolSchema, len(tools))
	for i, t := range tools {
		out[i] = t.schema
	}
	return out
}

// Apply consumes the next committed event in log order.
func (p *ToolHistoryProjection) Apply(event SessionEvent) error {
	switch event.Type {
	case EventRequestHeader:
		tools := headerTools(event)
		p.headers[event.Seq] = tools
		redeclared := false
		for _, tool := range tools {
			if before, ok := p.declared[tool.schema.Name]; ok && before.json != tool.json {
				redeclared = true
				break
			}
		}
		if !p.hasBaseline || get(event.Data, "reason") == string(HeaderSeries) || get(event.Data, "startsSeries") == true || redeclared {
			p.hasBaseline = true
			p.declared = map[string]historicalTool{}
			p.available = map[string]bool{}
			for _, tool := range tools {
				p.declared[tool.schema.Name] = tool
				p.available[tool.schema.Name] = true
			}
			p.history = llm.ToolHistory{Tools: schemas(tools), Updates: []llm.ToolHistoryUpdate{}}
		}
		p.active = tools
	case EventDeveloperMessage:
		message := get(event.Data, "message")
		var definitions []historicalTool
		if headerSeq := get(event.Data, "headerSeq"); !sf.IsUndefined(headerSeq) {
			n, _ := sf.AsNumber(headerSeq)
			definitions = p.headers[SessionSeq(n)]
		}
		content, _ := isArray(get(message, "content"))
		additions := []historicalTool{}
		for _, block := range content {
			if get(block, "type") != "tool-addition" {
				continue
			}
			name := get(block, "toolName")
			index := slices.IndexFunc(definitions, func(t historicalTool) bool { return t.schema.Name == name })
			if index < 0 {
				return fmt.Errorf("tool history: missing definition for %v", name)
			}
			additions = append(additions, definitions[index])
		}
		for _, tool := range additions {
			p.declared[tool.schema.Name] = tool
		}
		for _, block := range content {
			name, _ := isString(get(block, "toolName"))
			switch get(block, "type") {
			case "tool-addition":
				p.available[name] = true
			case "tool-removal":
				delete(p.available, name)
			}
		}
		id, _ := isString(get(message, "id"))
		p.history = llm.ToolHistory{
			Tools:   p.history.Tools,
			Updates: append(slices.Clone(p.history.Updates), llm.ToolHistoryUpdate{MessageID: llm.MessageID(id), Additions: schemas(additions)}),
		}
	}
	return nil
}

// Snapshot reads an immutable snapshot of the initial declarations and the
// historically resolved additions for the current series. The returned
// value shares slices with the projection; callers must not mutate it.
func (p *ToolHistoryProjection) Snapshot() llm.ToolHistory {
	// Sessions written before tool-update emission have headers without matching updates.
	mismatch := len(p.active) != len(p.available)
	for _, tool := range p.active {
		if !p.available[tool.schema.Name] {
			mismatch = true
		}
	}
	if mismatch {
		return llm.ToolHistory{Tools: schemas(p.active), Updates: []llm.ToolHistoryUpdate{}}
	}
	return p.history
}
