// Go-only helpers for the token-meter port.
//
// DSH reads event payloads through plain JS property access; Go reads the
// same members from the lossless `sf.Value` payload. Keeping the accessors in
// one place makes the ports of measurement-projection.ts, usage-projection.ts
// and surface-projection.ts read like the DSH originals.

package tokenmeter

import (
	"encoding/json"
	"errors"
	"fmt"

	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
)

// dataMember reads one member of an event payload (Undefined when absent).
func dataMember(event session.SessionEvent, key string) sf.Value {
	record, ok := sf.AsObject(event.Data)
	if !ok {
		return sf.Undefined
	}
	return record.At(key)
}

// isSafeIndex reports a non-negative safe integer.
func isSafeIndex(value sf.Value) (int, bool) {
	number, ok := value.(float64)
	if !ok || !sf.IsSafeInteger(value) || number < 0 {
		return 0, false
	}
	return int(number), true
}

// decodeHeaderValue decodes a `header` payload member into an EpochHeader.
func decodeHeaderValue(value sf.Value) (session.EpochHeader, error) {
	var header session.EpochHeader
	raw, err := sf.MarshalJS(value)
	if err != nil {
		return header, err
	}
	return header, json.Unmarshal(raw, &header)
}

// eventStream decodes the `stream` member of an assistant event.
func eventStream(event session.SessionEvent) ([]llm.AssistantStreamRecord, error) {
	var records []llm.AssistantStreamRecord
	value := dataMember(event, "stream")
	if sf.IsUndefined(value) {
		return nil, nil
	}
	raw, err := sf.MarshalJS(value)
	if err != nil {
		return nil, err
	}
	return records, json.Unmarshal(raw, &records)
}

// rawMember returns one payload member as verbatim JSON (nil = absent).
func rawMember(event session.SessionEvent, key string) json.RawMessage {
	value := dataMember(event, key)
	if sf.IsUndefined(value) || value == nil {
		return nil
	}
	raw, err := sf.MarshalJS(value)
	if err != nil {
		return nil
	}
	return raw
}

// usageTokens sums disjoint provider usage buckets without double-counting
// reasoning output.
func usageTokens(usage llm.TokenUsage) int {
	total := usage.InputTokens + usage.OutputTokens
	if usage.CacheReadTokens != nil {
		total += *usage.CacheReadTokens
	}
	if usage.CacheWriteTokens != nil {
		total += *usage.CacheWriteTokens
	}
	return total
}

// usageTokensFromRaw reads `inputTokens`/`outputTokens`/`cacheReadTokens`/
// `cacheWriteTokens` from a recorded provider usage object.
func usageTokensFromRaw(raw json.RawMessage) (int, error) {
	if raw == nil {
		return 0, errors.New("token meter: recorded usage is absent")
	}
	var usage llm.TokenUsage
	if err := json.Unmarshal(raw, &usage); err != nil {
		return 0, fmt.Errorf("token meter: recorded usage is not a usage object: %w", err)
	}
	return usageTokens(usage), nil
}
