// Port of DSH packages/llm/llm-deepseek/src/sse.ts.
//
// SSE framing (eventsource-parser 3.x semantics behind a TextDecoderStream);
// JSON errors remain provider failures.

package llmdeepseek

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"iter"

	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

// sseEvent is one decoded provider event: its fields and its raw data, from
// which order-sensitive members (tool input) are re-read.
type sseEvent struct {
	fields map[string]any
	raw    []byte
}

func (e sseEvent) typ() string {
	text, _ := e.fields["type"].(string)
	return text
}

// sseFrame is one dispatched SSE event.
type sseFrame struct {
	event    string
	hasEvent bool
	data     string
}

// sseParser is the eventsource-parser line machine: complete lines only, an
// unterminated tail is never flushed.
type sseParser struct {
	pending   []byte
	started   bool
	data      bytes.Buffer
	dataLines int
	event     string
	hasEvent  bool
	onComment func()
}

// feed consumes one byte chunk and returns the frames it completed.
func (p *sseParser) feed(chunk []byte) []sseFrame {
	if !p.started {
		// TextDecoderStream strips one leading byte-order mark.
		if len(p.pending)+len(chunk) < 3 && bytes.HasPrefix([]byte("\xEF\xBB\xBF"), append(append([]byte{}, p.pending...), chunk...)) {
			p.pending = append(p.pending, chunk...)
			return nil
		}
		chunk = append(append([]byte{}, p.pending...), chunk...)
		p.pending = nil
		p.started = true
		chunk = bytes.TrimPrefix(chunk, []byte("\xEF\xBB\xBF"))
	}
	input := append(p.pending, chunk...)
	var frames []sseFrame
	start := 0
	for start < len(input) {
		cr := bytes.IndexByte(input[start:], '\r')
		lf := bytes.IndexByte(input[start:], '\n')
		end := -1
		switch {
		case cr >= 0 && lf >= 0:
			end = min(cr, lf)
		case cr >= 0:
			if start+cr == len(input)-1 {
				end = -1 // a trailing CR may be the first half of CRLF
			} else {
				end = cr
			}
		case lf >= 0:
			end = lf
		}
		if end < 0 {
			break
		}
		if frame, ok := p.line(input[start : start+end]); ok {
			frames = append(frames, frame)
		}
		start += end + 1
		if input[start-1] == '\r' && start < len(input) && input[start] == '\n' {
			start++
		}
	}
	p.pending = append([]byte{}, input[start:]...)
	return frames
}

func (p *sseParser) line(line []byte) (sseFrame, bool) {
	if len(line) == 0 {
		if p.dataLines == 0 {
			p.reset()
			return sseFrame{}, false
		}
		frame := sseFrame{event: p.event, hasEvent: p.hasEvent, data: p.data.String()}
		p.reset()
		return frame, true
	}
	if line[0] == ':' {
		if p.onComment != nil {
			p.onComment()
		}
		return sseFrame{}, false
	}
	field, value := line, []byte{}
	if colon := bytes.IndexByte(line, ':'); colon >= 0 {
		field, value = line[:colon], line[colon+1:]
		if len(value) > 0 && value[0] == ' ' {
			value = value[1:]
		}
	}
	switch string(field) {
	case "data":
		if p.dataLines > 0 {
			p.data.WriteByte('\n')
		}
		p.data.Write(value)
		p.dataLines++
	case "event":
		p.event, p.hasEvent = string(value), len(value) > 0
	}
	// `id`, `retry`, and unknown fields do not affect Messages framing.
	return sseFrame{}, false
}

func (p *sseParser) reset() {
	p.data.Reset()
	p.dataLines = 0
	p.event, p.hasEvent = "", false
}

// parseSSE decodes complete SSE frames without treating an unterminated tail
// as an event. activity pulses the idle watchdog for events and heartbeat
// comments. It yields JSON events, including message_stop; the translator
// owns completion.
func parseSSE(body io.Reader, activity func()) iter.Seq2[sseEvent, error] {
	return func(yield func(sseEvent, error) bool) {
		parser := &sseParser{onComment: activity}
		buffer := make([]byte, 32*1024)
		for {
			n, readErr := body.Read(buffer)
			if n > 0 {
				for _, frame := range parser.feed(buffer[:n]) {
					activity()
					event, err := decodeFrame(frame)
					if err != nil {
						yield(sseEvent{}, err)
						return
					}
					if !yield(event, nil) {
						return
					}
				}
			}
			if readErr != nil {
				if !errors.Is(readErr, io.EOF) {
					yield(sseEvent{}, readErr)
				}
				return
			}
		}
	}
}

func decodeFrame(frame sseFrame) (sseEvent, error) {
	var raw any
	if err := json.Unmarshal([]byte(frame.data), &raw); err != nil {
		return sseEvent{}, llm.NewLlmError("DeepSeek Messages SSE contains invalid JSON", "MALFORMED_RESPONSE", nil)
	}
	fields, err := object(raw, "MALFORMED_RESPONSE")
	if err != nil {
		return sseEvent{}, err
	}
	eventType, isString := fields["type"].(string)
	if !isString || (frame.hasEvent && frame.event != eventType) {
		return sseEvent{}, llm.NewLlmError("DeepSeek Messages SSE event type mismatch", "MALFORMED_RESPONSE", nil)
	}
	if eventType == "error" {
		return sseEvent{}, ProviderError(fields, nil, nil)
	}
	return sseEvent{fields: fields, raw: []byte(frame.data)}, nil
}
