// Port of DSH packages/util/chunked-list/src/index.ts.
//
// Persistent append-only lists with bounded copying and JSON checkpoint
// validation.

package chunkedlist

import (
	"bytes"
	"encoding/json"
	"fmt"
	"iter"
	"slices"
)

// ChunkCapacity is the maximum number of values in one chunk.
const ChunkCapacity = 64

// ChunkedList is the newest chunk of an immutable list; nil represents the
// empty list. Values within each chunk follow insertion order. Callers treat
// nodes, slices, and stored values as immutable; operations share values and
// older chunks. The JSON shape is DSH's checkpoint: `{"values":[…],"previous":{…}}`
// with `previous` omitted on the oldest chunk.
type ChunkedList[T any] struct {
	Values   []T             `json:"values"`
	Previous *ChunkedList[T] `json:"previous,omitempty"`
}

// AppendChunkedList appends without modifying the input, copying at most one
// 64-value chunk, and returns a new list sharing the unchanged older chunks.
func AppendChunkedList[T any](head *ChunkedList[T], value T) *ChunkedList[T] {
	if head == nil || len(head.Values) == ChunkCapacity {
		return &ChunkedList[T]{Values: []T{value}, Previous: head}
	}
	values := make([]T, 0, len(head.Values)+1)
	values = append(append(values, head.Values...), value)
	return &ChunkedList[T]{Values: values, Previous: head.Previous}
}

// IterateChunkedList visits all values in insertion order, with O(N) time and
// O(N / 64) scratch space.
func IterateChunkedList[T any](head *ChunkedList[T]) iter.Seq[T] {
	return func(yield func(T) bool) {
		var chunks []*ChunkedList[T]
		for chunk := head; chunk != nil; chunk = chunk.Previous {
			chunks = append(chunks, chunk)
		}
		for _, chunk := range slices.Backward(chunks) {
			for _, value := range chunk.Values {
				if !yield(value) {
					return
				}
			}
		}
	}
}

// ValueDecoder is the caller-owned validation for each stored value (DSH's
// `valueSchema`): decode and validate one JSON value.
type ValueDecoder[T any] func(raw json.RawMessage) (T, error)

// ParseChunkedList validates a nonempty list checkpoint, including every
// stored value and chunk size, rejecting empty or oversized chunks and unknown
// fields (DSH `chunkedListSchema(valueSchema).parse`).
func ParseChunkedList[T any](data []byte, decodeValue ValueDecoder[T]) (*ChunkedList[T], error) {
	return parseChunk(json.RawMessage(data), decodeValue, "")
}

func parseChunk[T any](data json.RawMessage, decodeValue ValueDecoder[T], path string) (*ChunkedList[T], error) {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	var raw struct {
		Values   *[]json.RawMessage `json:"values"`
		Previous json.RawMessage    `json:"previous"`
	}
	if err := decoder.Decode(&raw); err != nil {
		return nil, fmt.Errorf("chunked-list: invalid checkpoint%s: %w", path, err)
	}
	if raw.Values == nil {
		return nil, fmt.Errorf("chunked-list: invalid checkpoint%s: values is required", path)
	}
	if n := len(*raw.Values); n < 1 || n > ChunkCapacity {
		return nil, fmt.Errorf("chunked-list: invalid checkpoint%s: values must hold 1..%d entries, got %d", path, ChunkCapacity, n)
	}
	values := make([]T, len(*raw.Values))
	for index, item := range *raw.Values {
		value, err := decodeValue(item)
		if err != nil {
			return nil, fmt.Errorf("chunked-list: invalid checkpoint%s.values[%d]: %w", path, index, err)
		}
		values[index] = value
	}
	list := &ChunkedList[T]{Values: values}
	if len(raw.Previous) > 0 && string(raw.Previous) != "null" {
		previous, err := parseChunk(raw.Previous, decodeValue, path+".previous")
		if err != nil {
			return nil, err
		}
		list.Previous = previous
	}
	return list, nil
}

// StrictJSON is a ValueDecoder that decodes one value with encoding/json.
func StrictJSON[T any](raw json.RawMessage) (T, error) {
	var value T
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	err := decoder.Decode(&value)
	return value, err
}
