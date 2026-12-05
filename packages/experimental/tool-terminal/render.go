// Port of DSH packages/experimental/tool-terminal/src/render.ts.
//
// Model and UI rendering for persistent terminal tool results.

package toolterminal

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/zeokeel/zeokeel/packages/terminal/terminal"
	outputretention "github.com/zeokeel/zeokeel/packages/util/output-retention"
)

const truncatedMarker = "\n[output truncated]"

func retain(text string, maxBytes int, kind outputretention.TextRetentionKind) string {
	retainer, err := outputretention.NewTextRetainer(outputretention.TextRetentionStrategy{Kind: kind, MaxBytes: max(maxBytes, 0)})
	if err != nil {
		return ""
	}
	retainer.PushString(text)
	return retainer.Finish().Text
}

func fitWithSuffix(content, suffix string, maxBytes int) string {
	fixedBytes := len(suffix)
	if fixedBytes >= maxBytes {
		return retain(suffix, maxBytes, outputretention.TextTail)
	}
	return retain(content, maxBytes-fixedBytes, outputretention.TextTail) + suffix
}

func fitWithPrefix(prefix, content string, maxBytes int) string {
	fixed := prefix + truncatedMarker
	fixedBytes := len(fixed)
	if fixedBytes >= maxBytes {
		return retain(fixed, maxBytes, outputretention.TextHead)
	}
	return prefix + retain(content, maxBytes-fixedBytes, outputretention.TextTail) + truncatedMarker
}

func boundBodyWithSuffix(content, metadata string, upstreamTruncated bool, maxBytes int) string {
	suffix := metadata
	if upstreamTruncated {
		suffix += truncatedMarker
	}
	complete := content + suffix
	if len(complete) <= maxBytes {
		return complete
	}
	return fitWithSuffix(content, metadata+truncatedMarker, maxBytes)
}

// BoundTerminalText bounds one complete terminal acknowledgement while
// preserving UTF-8 cuts, with a truncation marker when it fits.
func BoundTerminalText(text string, maxBytes int) string {
	if len(text) <= maxBytes {
		return text
	}
	markerBytes := len(truncatedMarker)
	if markerBytes >= maxBytes {
		return retain(truncatedMarker, maxBytes, outputretention.TextTail)
	}
	return retain(text, maxBytes-markerBytes, outputretention.TextHead) + truncatedMarker
}

// nullable renders a JS `value ?? 'null'`.
func nullableInt(value *int) string {
	if value == nil {
		return "null"
	}
	return strconv.Itoa(*value)
}

func nullableString(value *string) string {
	if value == nil {
		return "null"
	}
	return *value
}

func renderStatus(status terminal.TerminalSessionStatus) string {
	if status.Kind == "running" {
		return "running"
	}
	return fmt.Sprintf("exited code=%s signal=%s", nullableInt(status.ExitCode), nullableString(status.Signal))
}

// RenderSpawn renders one created session and its bounded MOTD.
func RenderSpawn(result SpawnValue, maxBytes int) string {
	label := result.SessionID
	if result.Name != nil {
		label = fmt.Sprintf("%s (%s)", result.SessionID, *result.Name)
	}
	prefix := fmt.Sprintf("started terminal session %s [type: %s]\n", label, result.Type)
	motd := result.Motd
	if motd == "" {
		motd = "(no startup output)"
	}
	complete := prefix + motd
	if len(complete) <= maxBytes {
		return complete
	}
	return fitWithPrefix(prefix, motd, maxBytes)
}

// RenderSend renders one settled interactive send: terminal output plus
// wait/session markers.
func RenderSend(result terminal.TerminalSendResult, maxBytes int) string {
	output := result.Viewport
	if output == "" {
		output = "(no new output)"
	}
	return boundBodyWithSuffix(output,
		fmt.Sprintf("\n[wait: %s]\n[session: %s]", result.WaitReason, renderStatus(result.SessionStatus)),
		result.Truncated, maxBytes)
}

// RenderSendRead renders one incremental background operation read: the
// delta plus its upstream truncation marker. The generic task control applies
// the producer's complete-result cap after adding job status.
func RenderSendRead(read terminal.TerminalSendRead) string {
	separator := "\n"
	if strings.HasSuffix(read.Delta, "\n") || read.Delta == "" {
		separator = ""
	}
	if read.Truncated {
		return read.Delta + separator + "[output truncated]"
	}
	return read.Delta
}

// RenderRead renders one bounded historical page with pagination and
// truncation markers.
func RenderRead(result terminal.TerminalReadResult, maxBytes int) string {
	output := result.Text
	if output == "" {
		output = "(no retained output)"
	}
	return boundBodyWithSuffix(output,
		fmt.Sprintf("\n[lines: %d-%d of %d]", result.LineBegin, result.LineEnd, result.TotalLines),
		result.Truncated, maxBytes)
}

// RenderList renders owner-visible live sessions, one per line, or the empty
// marker.
func RenderList(sessions []SessionSnapshot, maxBytes int) string {
	if len(sessions) == 0 {
		return "(no terminal sessions)"
	}
	lines := make([]string, len(sessions))
	for i, session := range sessions {
		name := ""
		if session.Name != nil {
			name = fmt.Sprintf(" (%s)", *session.Name)
		}
		pid := ""
		if session.Pid != nil {
			pid = fmt.Sprintf(" pid=%d", *session.Pid)
		}
		lines[i] = fmt.Sprintf("%s%s [%s] %s%s", session.SessionID, name, session.Type, renderStatus(session.Status.TerminalSessionStatus), pid)
	}
	return boundBodyWithSuffix(strings.Join(lines, "\n"), "", false, maxBytes)
}
