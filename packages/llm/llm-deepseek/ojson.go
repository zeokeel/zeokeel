// Go-only: order-preserving JSON values. DSH re-serializes parsed provider
// and history JSON with JSON.stringify, which keeps object key order (the
// last duplicate value at the first key's position); Go maps do not.

package llmdeepseek

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"strconv"
)

// jsonNode is one parsed JSON value with object key order retained.
type jsonNode struct {
	kind   byte // '{', '[', 's' string, 'n' number, 'b' bool, '0' null
	str    string
	num    float64
	b      bool
	keys   []string
	fields map[string]*jsonNode
	items  []*jsonNode
}

var errJSONTrailing = errors.New("unexpected data after top-level JSON value")

// parseOrderedJSON parses raw like JSON.parse, keeping object key order.
func parseOrderedJSON(raw []byte) (*jsonNode, error) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	node, err := readNode(decoder)
	if err != nil {
		return nil, err
	}
	if _, err := decoder.Token(); err != io.EOF {
		return nil, errJSONTrailing
	}
	return node, nil
}

func readNode(decoder *json.Decoder) (*jsonNode, error) {
	token, err := decoder.Token()
	if err != nil {
		return nil, err
	}
	return nodeFrom(decoder, token)
}

func nodeFrom(decoder *json.Decoder, token json.Token) (*jsonNode, error) {
	switch value := token.(type) {
	case json.Delim:
		switch value {
		case '{':
			node := &jsonNode{kind: '{', keys: []string{}, fields: map[string]*jsonNode{}}
			for decoder.More() {
				keyToken, err := decoder.Token()
				if err != nil {
					return nil, err
				}
				key, _ := keyToken.(string)
				child, err := readNode(decoder)
				if err != nil {
					return nil, err
				}
				if _, exists := node.fields[key]; !exists {
					node.keys = append(node.keys, key)
				}
				node.fields[key] = child
			}
			if _, err := decoder.Token(); err != nil {
				return nil, err
			}
			return node, nil
		case '[':
			node := &jsonNode{kind: '[', items: []*jsonNode{}}
			for decoder.More() {
				child, err := readNode(decoder)
				if err != nil {
					return nil, err
				}
				node.items = append(node.items, child)
			}
			if _, err := decoder.Token(); err != nil {
				return nil, err
			}
			return node, nil
		}
		return nil, errors.New("unexpected JSON delimiter")
	case string:
		return &jsonNode{kind: 's', str: value}, nil
	case json.Number:
		number, err := strconv.ParseFloat(string(value), 64)
		if err != nil {
			var numErr *strconv.NumError
			if !errors.As(err, &numErr) || numErr.Err != strconv.ErrRange {
				return nil, err
			}
		}
		return &jsonNode{kind: 'n', num: number}, nil
	case bool:
		return &jsonNode{kind: 'b', b: value}, nil
	case nil:
		return &jsonNode{kind: '0'}, nil
	}
	return nil, errors.New("unexpected JSON token")
}

// encode writes the value like JSON.stringify.
func (n *jsonNode) encode(buf *bytes.Buffer) {
	switch n.kind {
	case '{':
		buf.WriteByte('{')
		for i, key := range n.keys {
			if i > 0 {
				buf.WriteByte(',')
			}
			buf.Write(mustJSJSON(key))
			buf.WriteByte(':')
			n.fields[key].encode(buf)
		}
		buf.WriteByte('}')
	case '[':
		buf.WriteByte('[')
		for i, item := range n.items {
			if i > 0 {
				buf.WriteByte(',')
			}
			item.encode(buf)
		}
		buf.WriteByte(']')
	case 's':
		buf.Write(mustJSJSON(n.str))
	case 'n':
		encoded, err := json.Marshal(n.num)
		if err != nil { // ±Infinity: JSON.stringify writes null
			buf.WriteString("null")
			return
		}
		buf.Write(encoded)
	case 'b':
		buf.WriteString(strconv.FormatBool(n.b))
	default:
		buf.WriteString("null")
	}
}

// MarshalJSON implements json.Marshaler.
func (n *jsonNode) MarshalJSON() ([]byte, error) {
	var buf bytes.Buffer
	n.encode(&buf)
	return buf.Bytes(), nil
}

// stringify re-serializes raw JSON like JSON.stringify(JSON.parse(raw)).
func stringifyJSON(raw []byte) ([]byte, *jsonNode, error) {
	node, err := parseOrderedJSON(raw)
	if err != nil {
		return nil, nil, err
	}
	var buf bytes.Buffer
	node.encode(&buf)
	return buf.Bytes(), node, nil
}
