// Go-only: decoder for AWS's binary event-stream framing
// (application/vnd.amazon.eventstream), the response format of Bedrock's
// ConverseStream. Frames carry a CRC-protected prelude, typed headers and a
// JSON payload; exception frames use :message-type=exception.

package llmpiai

import (
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
)

// bedrockFrame is one decoded event-stream message.
type bedrockFrame struct {
	headers       map[string]string
	eventType     string
	exceptionType string
	messageType   string
	payload       []byte
}

// readBedrockEventStream decodes frames until the stream ends or yield stops.
func readBedrockEventStream(body io.Reader, yield func(bedrockFrame) bool) error {
	for {
		var prelude [12]byte
		if _, err := io.ReadFull(body, prelude[:]); err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
		totalLength := binary.BigEndian.Uint32(prelude[0:4])
		headerLength := binary.BigEndian.Uint32(prelude[4:8])
		preludeCRC := binary.BigEndian.Uint32(prelude[8:12])
		if crc32.ChecksumIEEE(prelude[0:8]) != preludeCRC {
			return fmt.Errorf("Bedrock event stream: prelude checksum mismatch")
		}
		if totalLength < 16 || headerLength > totalLength-16 {
			return fmt.Errorf("Bedrock event stream: invalid frame length %d", totalLength)
		}
		frameBytes := make([]byte, totalLength-12)
		if _, err := io.ReadFull(body, frameBytes); err != nil {
			return err
		}
		messageCRC := binary.BigEndian.Uint32(frameBytes[len(frameBytes)-4:])
		checksumInput := make([]byte, 0, 8+len(frameBytes)-4)
		checksumInput = append(checksumInput, prelude[:]...)
		checksumInput = append(checksumInput, frameBytes[:len(frameBytes)-4]...)
		if crc32.ChecksumIEEE(checksumInput) != messageCRC {
			return fmt.Errorf("Bedrock event stream: message checksum mismatch")
		}
		headerBytes := frameBytes[:headerLength]
		payload := frameBytes[headerLength : len(frameBytes)-4]
		headers, err := decodeBedrockHeaders(headerBytes)
		if err != nil {
			return err
		}
		frame := bedrockFrame{
			headers:       headers,
			eventType:     headers[":event-type"],
			exceptionType: headers[":exception-type"],
			messageType:   headers[":message-type"],
			payload:       payload,
		}
		if !yield(frame) {
			return nil
		}
	}
}

// decodeBedrockHeaders decodes the typed header block.
func decodeBedrockHeaders(data []byte) (map[string]string, error) {
	headers := map[string]string{}
	offset := 0
	for offset < len(data) {
		nameLength := int(data[offset])
		offset++
		if offset+nameLength > len(data) {
			return nil, fmt.Errorf("Bedrock event stream: truncated header name")
		}
		name := string(data[offset : offset+nameLength])
		offset += nameLength
		if offset >= len(data) {
			return nil, fmt.Errorf("Bedrock event stream: truncated header type")
		}
		valueType := data[offset]
		offset++
		var value string
		switch valueType {
		case 0: // true
			value = "true"
		case 1: // false
			value = "false"
		case 2, 8: // byte, timestamp (int64)
			if valueType == 2 {
				if offset+1 > len(data) {
					return nil, fmt.Errorf("Bedrock event stream: truncated header value")
				}
				value = fmt.Sprintf("%d", int8(data[offset]))
				offset++
			} else {
				if offset+8 > len(data) {
					return nil, fmt.Errorf("Bedrock event stream: truncated header value")
				}
				value = fmt.Sprintf("%d", int64(binary.BigEndian.Uint64(data[offset:])))
				offset += 8
			}
		case 3: // short
			if offset+2 > len(data) {
				return nil, fmt.Errorf("Bedrock event stream: truncated header value")
			}
			value = fmt.Sprintf("%d", int16(binary.BigEndian.Uint16(data[offset:])))
			offset += 2
		case 4: // int
			if offset+4 > len(data) {
				return nil, fmt.Errorf("Bedrock event stream: truncated header value")
			}
			value = fmt.Sprintf("%d", int32(binary.BigEndian.Uint32(data[offset:])))
			offset += 4
		case 5: // long
			if offset+8 > len(data) {
				return nil, fmt.Errorf("Bedrock event stream: truncated header value")
			}
			value = fmt.Sprintf("%d", int64(binary.BigEndian.Uint64(data[offset:])))
			offset += 8
		case 6, 7, 9: // byte array, string, uuid
			if offset+2 > len(data) {
				return nil, fmt.Errorf("Bedrock event stream: truncated header value")
			}
			length := int(binary.BigEndian.Uint16(data[offset:]))
			offset += 2
			if offset+length > len(data) {
				return nil, fmt.Errorf("Bedrock event stream: truncated header value")
			}
			value = string(data[offset : offset+length])
			offset += length
		default:
			return nil, fmt.Errorf("Bedrock event stream: unknown header value type %d", valueType)
		}
		headers[name] = value
	}
	return headers, nil
}
