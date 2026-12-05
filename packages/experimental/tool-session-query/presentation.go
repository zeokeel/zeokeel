// Port of DSH packages/experimental/tool-session-query/src/presentation.ts.
//
// Model text rendering and generic tool-call presentation.

package toolsessionquery

import (
	"strconv"
	"strings"
	"time"

	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	sq "github.com/zeokeel/zeokeel/packages/session-query/session-query"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
)

// searchCollection is a drained, possibly capped, authorized result list.
type searchCollection[T any] struct {
	items  []T
	capped bool
}

const resultCapNotice = "Result cap reached. Narrow the query or add filters to find additional matches."

func formatSessionSearch(collected searchCollection[sq.SessionSearchHit], titles map[session.SessionID]titleView, authorizedParents map[session.SessionID]bool) string {
	if len(collected.items) == 0 {
		return formatEmptySessionSearch()
	}
	lines := []string{"Session search results (" + strconv.Itoa(len(collected.items)) + "):"}
	for index, hit := range collected.items {
		parent := "root"
		if hit.Header.ParentSession != "" {
			parent = "[outside workspace]"
			if authorizedParents[hit.Header.ParentSession] {
				parent = string(hit.Header.ParentSession)
			}
		}
		lines = append(lines,
			"",
			strconv.Itoa(index+1)+". Session "+string(hit.Header.ID)+" — "+titleText(titleOf(titles, hit.Header.ID)),
			"   Created: "+formatTime(hit.Header.CreatedAt),
			"   Parent: "+parent,
			"   Availability: "+availabilityText(hit.SessionRecord),
			"   Best match: seq "+strconv.Itoa(int(hit.BestMatch.Seq))+" | "+hit.BestMatch.Type+" | "+hit.BestMatch.Surface+" | "+formatTime(hit.BestMatch.Time),
			"   Snippet: "+hit.BestMatch.Snippet,
		)
	}
	if collected.capped {
		lines = append(lines, "", resultCapNotice)
	}
	return strings.Join(lines, "\n")
}

func formatEmptySessionSearch() string { return "No prior session matches found." }

func formatEventSearch(sessionID session.SessionID, title titleView, collected searchCollection[sq.SessionEventSearchHit]) string {
	lines := []string{"Session " + string(sessionID) + " — " + titleText(title)}
	if len(collected.items) == 0 {
		lines = append(lines, "", "No prior event matches found.")
		return strings.Join(lines, "\n")
	}
	lines = append(lines, "", "Event search results ("+strconv.Itoa(len(collected.items))+"):")
	for index, hit := range collected.items {
		lines = append(lines,
			strconv.Itoa(index+1)+". seq "+strconv.Itoa(int(hit.Seq))+" | "+hit.Type+" | "+hit.Surface+" | "+formatTime(hit.Time),
			"   Snippet: "+hit.Snippet,
		)
	}
	if collected.capped {
		lines = append(lines, "", resultCapNotice)
	}
	return strings.Join(lines, "\n")
}

func formatSessionTrace(trace *sq.SessionLineageTrace, ancestors []sq.SessionRecord, ancestorBoundary bool, descendants []*authorizedDescendant, titles map[session.SessionID]titleView) string {
	target := trace.Target
	lines := []string{
		"Session " + string(target.Header.ID) + " — " + titleText(titleOf(titles, target.Header.ID)),
		"Created: " + formatTime(target.Header.CreatedAt),
		"Availability: " + availabilityText(target),
		"",
		"Ancestors (nearest first):",
	}
	if len(ancestors) == 0 && !ancestorBoundary {
		lines = append(lines, "- none (target is a root session)")
	}
	for _, record := range ancestors {
		lines = append(lines, "- "+string(record.Header.ID)+" — "+titleText(titleOf(titles, record.Header.ID))+" | "+
			formatTime(record.Header.CreatedAt)+" | "+availabilityText(record))
	}
	if ancestorBoundary {
		lines = append(lines, "- [outside workspace boundary]")
	}
	lines = append(lines, "", "Descendants:")
	if len(descendants) == 0 {
		lines = append(lines, "- none")
	} else {
		lines = renderDescendants(lines, descendants, titles)
	}
	return strings.Join(lines, "\n")
}

func renderDescendants(lines []string, nodes []*authorizedDescendant, titles map[session.SessionID]titleView) []string {
	for _, visit := range visitDescendants(nodes) {
		indent := strings.Repeat("  ", visit.depth)
		if visit.node == nil {
			lines = append(lines, indent+"- [outside workspace subtree]")
			continue
		}
		record := visit.node.record
		id := record.Header.ID
		lines = append(lines, indent+"- "+string(id)+" — "+titleText(titleOf(titles, id))+" | "+
			formatTime(record.Header.CreatedAt)+" | "+availabilityText(record))
	}
	return lines
}

func formatEventTrace(sessionID session.SessionID, title titleView, trace *sq.SessionEventTraceObservation) string {
	replacedBy := "none"
	if trace.ReplacedBy != nil {
		replacedBy = strconv.Itoa(int(*trace.ReplacedBy))
	}
	return strings.Join([]string{
		"Session " + string(sessionID) + " — " + titleText(title),
		"Target: seq " + strconv.Itoa(int(trace.Target.Seq)) + " | " + trace.Target.Type + " | " + trace.Target.Surface + " | " + formatTime(trace.Target.Time),
		"Replaced by: " + replacedBy,
		"Replacement chain: " + seqList(trace.ReplacementChain),
		"Events replaced by target: " + seqList(trace.ReplacedEventSeqs),
		"Events cited directly as sources: " + seqList(trace.SourceEventSeqs),
		"Direct derived events: " + seqList(trace.DerivedEventSeqs),
	}, "\n")
}

func formatEventRead(sessionID session.SessionID, title titleView, window *sq.SessionEventWindow) string {
	var before, after []session.SessionEvent
	for _, event := range window.Events {
		if event.Seq < window.Target.Seq {
			before = append(before, event)
		}
		if event.Seq > window.Target.Seq {
			after = append(after, event)
		}
	}
	lines := []string{
		"Session " + string(sessionID) + " — " + titleText(title),
		"Target event seq " + strconv.Itoa(int(window.Target.Seq)) + ":",
		"```json",
		sf.StringifyIndent(window.Target.ToObject(), "  "),
		"```",
	}
	if len(before) > 0 {
		lines = append(lines, "", "Before:")
		for _, event := range before {
			lines = append(lines, formatNeighbor(event))
		}
	}
	if len(after) > 0 {
		lines = append(lines, "", "After:")
		for _, event := range after {
			lines = append(lines, formatNeighbor(event))
		}
	}
	return strings.Join(lines, "\n")
}

func formatNeighbor(event session.SessionEvent) string {
	text := sq.ExtractSessionEventText(event)
	line := "- seq " + strconv.Itoa(int(event.Seq)) + " | " + event.Type + " | " + formatTime(event.Time)
	if len(text) == 0 {
		return line + " | (no semantic text)"
	}
	return line + "\n  " + strings.ReplaceAll(text, "\n", "\n  ")
}

func availabilityText(record sq.SessionRecord) string {
	parts := []string{}
	if record.Live {
		parts = append(parts, "live")
	}
	if record.Persisted {
		parts = append(parts, "persisted")
	}
	if len(parts) == 0 {
		return "unavailable"
	}
	return strings.Join(parts, ", ")
}

func seqList(values []session.SessionSeq) string {
	if len(values) == 0 {
		return "none"
	}
	parts := make([]string, len(values))
	for index, value := range values {
		parts[index] = strconv.Itoa(int(value))
	}
	return strings.Join(parts, ", ")
}

// formatTime is `new Date(value).toISOString()`.
func formatTime(value int64) string {
	return time.UnixMilli(value).UTC().Format("2006-01-02T15:04:05.000Z")
}

// formatNumber renders a number the way a JS template literal does.
func formatNumber(value float64) string {
	return strconv.FormatFloat(value, 'f', -1, 64)
}

func presentSessionSearchCall(args SessionSearchArgs) tools.ToolCallView {
	return tools.GenericCallView{Kind: tools.KindSearch, Title: "Search prior sessions", RawInput: args.Query}
}

func presentEventSearchCall(args EventSearchArgs) tools.ToolCallView {
	return tools.GenericCallView{Kind: tools.KindSearch, Title: "Search session events", RawInput: args.Query}
}

func presentSessionTraceCall(args SessionTargetArgs) tools.ToolCallView {
	if args.SessionID == nil {
		return tools.GenericCallView{Kind: tools.KindRead, Title: "Trace current session"}
	}
	return tools.GenericCallView{Kind: tools.KindRead, Title: "Trace session " + *args.SessionID, RawInput: *args.SessionID}
}

// eventTargetRawInput is `{ session_id?, seq }` in DSH key order.
type eventTargetRawInput struct {
	SessionID *string `json:"session_id,omitempty"`
	Seq       float64 `json:"seq"`
}

func presentEventTargetCall(action string, sessionID *string, seq float64) tools.ToolCallView {
	return tools.GenericCallView{
		Kind:     tools.KindRead,
		Title:    action + " " + formatNumber(seq),
		RawInput: eventTargetRawInput{SessionID: sessionID, Seq: seq},
	}
}
