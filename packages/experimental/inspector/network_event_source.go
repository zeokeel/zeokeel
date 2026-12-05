// Port of DSH packages/experimental/inspector/src/shared/network/event-source.ts.
//
// Incremental UTF-8 parser for Server-Sent Events carried by captured
// responses.

package inspector

import "strings"

// InspectorEventSourceMessage is one parsed Server-Sent Event independent of
// its CDP projection.
type InspectorEventSourceMessage struct {
	// EventName is the event type.
	EventName string
	// EventID is the last event id.
	EventID string
	// Data is the joined data payload.
	Data string
}

// InspectorEventSourceParser parses response bytes into consumer-neutral SSE
// messages.
type InspectorEventSourceParser struct {
	line               string
	eventName          string
	eventID            string
	data               string
	afterCarriagePoint bool
}

// NewInspectorEventSourceParser creates an empty incremental parser.
func NewInspectorEventSourceParser() *InspectorEventSourceParser {
	return &InspectorEventSourceParser{}
}

// Push consumes one response-body chunk.
func (p *InspectorEventSourceParser) Push(bytes []byte) []InspectorEventSourceMessage {
	return p.consume(string(bytes))
}

func (p *InspectorEventSourceParser) consume(chunk string) []InspectorEventSourceMessage {
	messages := []InspectorEventSourceMessage{}
	start := 0
	for index := 0; index < len(chunk); index++ {
		if p.afterCarriagePoint && chunk[index] == '\n' {
			p.afterCarriagePoint = false
			start = index + 1
			continue
		}
		p.afterCarriagePoint = false
		if chunk[index] != '\r' && chunk[index] != '\n' {
			continue
		}
		p.line += chunk[start:index]
		if message, ok := p.parseLine(); ok {
			messages = append(messages, message)
		}
		p.line = ""
		start = index + 1
		p.afterCarriagePoint = chunk[index] == '\r'
	}
	p.line += chunk[start:]
	return messages
}

func (p *InspectorEventSourceParser) parseLine() (InspectorEventSourceMessage, bool) {
	if len(p.line) == 0 {
		data := p.data
		p.data = ""
		eventName := p.eventName
		p.eventName = ""
		if len(data) == 0 {
			return InspectorEventSourceMessage{}, false
		}
		if eventName == "" {
			eventName = "message"
		}
		return InspectorEventSourceMessage{
			EventName: eventName, EventID: p.eventID, Data: strings.TrimSuffix(data, "\n"),
		}, true
	}
	if strings.HasPrefix(p.line, ":") {
		return InspectorEventSourceMessage{}, false
	}
	field := p.line
	value := ""
	if colon := strings.IndexByte(p.line, ':'); colon != -1 {
		field = p.line[:colon]
		value = p.line[colon+1:]
	}
	value = strings.TrimPrefix(value, " ")
	switch field {
	case "event":
		p.eventName = value
	case "data":
		p.data += value + "\n"
	case "id":
		if !strings.Contains(value, "\x00") {
			p.eventID = value
		}
	}
	return InspectorEventSourceMessage{}, false
}
