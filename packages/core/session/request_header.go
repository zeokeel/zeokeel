// Port of DSH packages/core/session/src/request-header.ts.
//
// Request-header reconstruction utilities over full `request/header` session
// events: the latest canonical snapshot reconstructs the EpochHeader any
// request was built under; the loop uses HeaderEquals to avoid logging
// unchanged headers.

package session

import (
	"bytes"
	"encoding/json"
	"slices"

	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

// CanonicalHeader normalizes a header: an empty tool list and an adapter
// default record with no true marker become absent fields.
func CanonicalHeader(header EpochHeader) EpochHeader {
	out := EpochHeader{Config: header.Config}
	if d := header.AdapterDefaults; d != nil && (d.ReasoningEffort || d.MaxTokens) {
		out.AdapterDefaults = d
	}
	if len(header.Tools) > 0 {
		out.Tools = header.Tools
	}
	return out
}

func sameSchema(a, b llm.ToolSchema) bool {
	ab, errA := json.Marshal(a)
	bb, errB := json.Marshal(b)
	return errA == nil && errB == nil && bytes.Equal(ab, bb)
}

// HeaderEquals is field-wise equality over canonical headers; tool schemas
// compare in order.
func HeaderEquals(a, b EpochHeader) bool {
	var ad, bd llm.LlmCallConfigAdapterDefaults
	if a.AdapterDefaults != nil {
		ad = *a.AdapterDefaults
	}
	if b.AdapterDefaults != nil {
		bd = *b.AdapterDefaults
	}
	if !llm.CallConfigEquals(a.Config, b.Config) || ad != bd {
		return false
	}
	return slices.EqualFunc(a.Tools, b.Tools, sameSchema)
}

// FoldRequestHeader folds the header events of a log (or any prefix) into the
// EpochHeader in force after the last snapshot, continuing from `from` (nil
// before any header). It returns nil when no header event exists yet.
func FoldRequestHeader(events []SessionEvent, from *EpochHeader) *EpochHeader {
	state := from
	for _, event := range events {
		if event.Type != EventRequestHeader {
			continue
		}
		data, err := DecodeData[RequestHeaderData](event)
		if err != nil {
			continue
		}
		header := CanonicalHeader(data.Header)
		state = &header
	}
	return state
}
