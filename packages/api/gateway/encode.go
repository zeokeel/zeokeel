// Part of the port of DSH packages/api/gateway/src/index.ts: encodeRpcResult
// and encodeRuntimeResult. Every Bytes value in a unary result leaves the JSON
// value as `null` and travels as a binary attachment at its path.

package gateway

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"

	"github.com/zeokeel/zeokeel/packages/client/connection"
)

// Bytes is a binary value (DSH Uint8Array). In a unary result it travels as a
// multipart attachment and its JSON slot carries `null`.
type Bytes []byte

const bytesSentinel = "$zeokeel-gateway-bytes"

// MarshalJSON writes a sentinel object the result encoder replaces; outside a
// Gateway result it is a base64 string under the sentinel key.
func (b Bytes) MarshalJSON() ([]byte, error) {
	return json.Marshal(map[string]string{bytesSentinel: base64.StdEncoding.EncodeToString(b)})
}

// encodeRpcResult encodes one business result into the handler result: nil
// carries no `value`, Bytes become attachments.
func encodeRpcResult(value any) (connection.ConnectionRpcHandlerResult, error) {
	if value == nil {
		return connection.Success(nil), nil
	}
	encoded, err := connection.MarshalJSValue(value)
	if err != nil {
		return connection.ConnectionRpcHandlerResult{}, err
	}
	if !bytes.Contains(encoded, []byte(bytesSentinel)) {
		return connection.Success(json.RawMessage(encoded)), nil
	}
	tree, err := parseOrdered(encoded)
	if err != nil {
		return connection.ConnectionRpcHandlerResult{}, err
	}
	var attachments []connection.ConnectionRpcAttachment
	extractBytes(&tree, nil, &attachments)
	var out bytes.Buffer
	if err := tree.write(&out); err != nil {
		return connection.ConnectionRpcHandlerResult{}, err
	}
	result := connection.Success(json.RawMessage(out.Bytes()))
	result.Attachments = attachments
	return result, nil
}

// orderedNode is a JSON value with object member order preserved.
type orderedNode struct {
	raw     json.RawMessage // scalar
	object  []orderedMember
	array   []orderedNode
	isObj   bool
	isArray bool
}

type orderedMember struct {
	key   string
	value orderedNode
}

func parseOrdered(data []byte) (orderedNode, error) {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	return readOrdered(decoder)
}

func readOrdered(decoder *json.Decoder) (orderedNode, error) {
	token, err := decoder.Token()
	if err != nil {
		return orderedNode{}, err
	}
	switch t := token.(type) {
	case json.Delim:
		switch t {
		case '{':
			node := orderedNode{isObj: true, object: []orderedMember{}}
			for decoder.More() {
				keyToken, err := decoder.Token()
				if err != nil {
					return orderedNode{}, err
				}
				key, _ := keyToken.(string)
				value, err := readOrdered(decoder)
				if err != nil {
					return orderedNode{}, err
				}
				node.object = append(node.object, orderedMember{key, value})
			}
			_, err := decoder.Token()
			return node, err
		case '[':
			node := orderedNode{isArray: true, array: []orderedNode{}}
			for decoder.More() {
				value, err := readOrdered(decoder)
				if err != nil {
					return orderedNode{}, err
				}
				node.array = append(node.array, value)
			}
			_, err := decoder.Token()
			return node, err
		}
		return orderedNode{}, errors.New("gateway: unexpected JSON delimiter")
	case json.Number:
		return orderedNode{raw: json.RawMessage(t)}, nil
	case nil:
		return orderedNode{raw: json.RawMessage("null")}, nil
	default:
		encoded, err := connection.MarshalJSValue(t)
		return orderedNode{raw: encoded}, err
	}
}

func extractBytes(node *orderedNode, path []any, attachments *[]connection.ConnectionRpcAttachment) {
	switch {
	case node.isObj:
		if len(node.object) == 1 && node.object[0].key == bytesSentinel {
			var text string
			if json.Unmarshal(node.object[0].value.raw, &text) == nil {
				if decoded, err := base64.StdEncoding.DecodeString(text); err == nil {
					*attachments = append(*attachments, connection.ConnectionRpcAttachment{Path: append([]any(nil), path...), Bytes: decoded})
					*node = orderedNode{raw: json.RawMessage("null")}
					return
				}
			}
		}
		for i := range node.object {
			extractBytes(&node.object[i].value, append(path, node.object[i].key), attachments)
		}
	case node.isArray:
		for i := range node.array {
			extractBytes(&node.array[i], append(path, i), attachments)
		}
	}
}

func (n orderedNode) write(out io.Writer) error {
	var buffer bytes.Buffer
	n.writeTo(&buffer)
	_, err := out.Write(buffer.Bytes())
	return err
}

func (n orderedNode) writeTo(buffer *bytes.Buffer) {
	switch {
	case n.isObj:
		buffer.WriteByte('{')
		for i, member := range n.object {
			if i > 0 {
				buffer.WriteByte(',')
			}
			key, _ := connection.MarshalJSValue(member.key)
			buffer.Write(key)
			buffer.WriteByte(':')
			member.value.writeTo(buffer)
		}
		buffer.WriteByte('}')
	case n.isArray:
		buffer.WriteByte('[')
		for i, item := range n.array {
			if i > 0 {
				buffer.WriteByte(',')
			}
			item.writeTo(buffer)
		}
		buffer.WriteByte(']')
	default:
		buffer.Write(n.raw)
	}
}
