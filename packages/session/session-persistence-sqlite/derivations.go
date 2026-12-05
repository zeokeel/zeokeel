// Port of DSH packages/session/session-persistence-sqlite/src/derivations.ts.
//
// The derived tables every store maintains: model calls with their token
// usage, tool calls, tool results, and compactions. Each derivation reads
// only members the event already carries and validates them itself, because
// stored `data` is untrusted; an event without them yields no row.

package sessionpersistencesqlite

import (
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
)

func field(v sf.Value, key string) sf.Value {
	o, ok := sf.AsObject(v)
	if !ok {
		return sf.Undefined
	}
	return o.At(key)
}

func intField(v sf.Value, key string) (float64, bool) {
	value := field(v, key)
	if !sf.IsSafeInteger(value) {
		return 0, false
	}
	n, _ := sf.AsNumber(value)
	return n, true
}

// optionalInt: absent → nil; present must be an integer.
func optionalInt(v sf.Value, key string) (DerivedValue, bool) {
	value := field(v, key)
	if sf.IsUndefined(value) {
		return nil, true
	}
	if !sf.IsSafeInteger(value) {
		return nil, false
	}
	n, _ := sf.AsNumber(value)
	return n, true
}

func strField(v sf.Value, key string) (string, bool) {
	s, ok := field(v, key).(string)
	return s, ok
}

func isObject(v sf.Value) bool { _, ok := sf.AsObject(v); return ok }

// usage validates the token usage object and returns its five columns.
func tokens(v sf.Value) ([]DerivedValue, bool) {
	if !isObject(v) {
		return nil, false
	}
	input, ok1 := intField(v, "inputTokens")
	output, ok2 := intField(v, "outputTokens")
	read, ok3 := optionalInt(v, "cacheReadTokens")
	write, ok4 := optionalInt(v, "cacheWriteTokens")
	reasoning, ok5 := optionalInt(v, "reasoningTokens")
	if !(ok1 && ok2 && ok3 && ok4 && ok5) {
		return nil, false
	}
	return []DerivedValue{input, output, read, write, reasoning}, true
}

func eventTime(event *sf.Object) float64 { n, _ := sf.AsNumber(event.At("time")); return n }

// BuiltinDerivations returns the built-in derivations, in the order their
// views depend on each other.
func BuiltinDerivations(sql SqlFiles) []*Derivation {
	return []*Derivation{{
		Name: "llm_calls", Version: 1, Types: []string{"assistant/message", "compaction/summary"},
		Columns: []Column{{"time", "INTEGER NOT NULL"}, {"provider", "TEXT NOT NULL"}, {"model", "TEXT NOT NULL"}, {"turn", "INTEGER"}, {"step", "INTEGER"},
			{"input_tokens", "INTEGER NOT NULL"}, {"output_tokens", "INTEGER NOT NULL"}, {"cache_read_tokens", "INTEGER"},
			{"cache_write_tokens", "INTEGER"}, {"reasoning_tokens", "INTEGER"}},
		Derive: func(event *sf.Object) ([]DerivedValue, bool, error) {
			data := event.At("data")
			if !isObject(data) {
				return nil, false, nil
			}
			if event.At("type") == "compaction/summary" {
				provider, ok1 := strField(data, "provider")
				model, ok2 := strField(data, "model")
				usage, ok3 := tokens(field(data, "usage"))
				if !(ok1 && ok2 && ok3) {
					return nil, false, nil
				}
				return append([]DerivedValue{eventTime(event), provider, model, nil, nil}, usage...), true, nil
			}
			turn, ok1 := intField(data, "turn")
			step, ok2 := intField(data, "step")
			usage, ok3 := tokens(field(data, "usage"))
			source := field(field(data, "message"), "source")
			provider, ok4 := strField(source, "provider")
			model, ok5 := strField(source, "model")
			if !(ok1 && ok2 && ok3 && ok4 && ok5) {
				return nil, false, nil
			}
			return append([]DerivedValue{eventTime(event), provider, model, turn, step}, usage...), true, nil
		},
	}, {
		Name: "tool_calls", Version: 1, Types: []string{"tool/call"},
		Columns: []Column{{"time", "INTEGER NOT NULL"}, {"tool", "TEXT NOT NULL"}, {"turn", "INTEGER NOT NULL"}, {"step", "INTEGER NOT NULL"}},
		Derive: func(event *sf.Object) ([]DerivedValue, bool, error) {
			data := event.At("data")
			turn, ok1 := intField(data, "turn")
			step, ok2 := intField(data, "step")
			name, ok3 := strField(data, "name")
			if !(ok1 && ok2 && ok3) {
				return nil, false, nil
			}
			return []DerivedValue{eventTime(event), name, turn, step}, true, nil
		},
	}, {
		Name: "tool_results", Version: 1, Types: []string{"tool/result"},
		Columns: []Column{{"time", "INTEGER NOT NULL"}, {"call_seq", "INTEGER"}, {"is_error", "INTEGER NOT NULL"}, {"error_code", "TEXT"}},
		Indexes: [][]string{{"segment_id", "call_seq"}},
		Views:   []View{{Name: "session_tools", Select: func() string { return sql.Text("derived/session-tools") }}},
		Derive: func(event *sf.Object) ([]DerivedValue, bool, error) {
			data := event.At("data")
			message := field(data, "message")
			if !isObject(message) {
				return nil, false, nil
			}
			isError := field(message, "isError")
			if _, ok := isError.(bool); !ok && !sf.IsUndefined(isError) {
				return nil, false, nil
			}
			var code DerivedValue
			if failure := field(data, "error"); !sf.IsUndefined(failure) {
				c, ok := strField(failure, "code")
				if !ok {
					return nil, false, nil
				}
				code = c
			}
			// A result appended to the conversation cites its call; one that
			// replaces an earlier result cites that result.
			var call DerivedValue
			if event.At("surfaceOp") == "append" {
				if seqs, ok := sf.AsArray(event.At("sourceEventSeqs")); ok && len(seqs) > 0 {
					call = seqs[0]
				}
			}
			errorFlag := 0.0
			if isError == true {
				errorFlag = 1
			}
			return []DerivedValue{eventTime(event), call, errorFlag, code}, true, nil
		},
	}, {
		Name: "compactions", Version: 1, Types: []string{"compaction/prune", "compaction/summary"},
		Columns: []Column{{"time", "INTEGER NOT NULL"}, {"kind", "TEXT NOT NULL"}, {"shadowed_tokens", "INTEGER NOT NULL"},
			{"shadowed_start", "INTEGER NOT NULL"}, {"shadowed_end", "INTEGER NOT NULL"}},
		Derive: func(event *sf.Object) ([]DerivedValue, bool, error) {
			data := event.At("data")
			tokensCount, ok1 := intField(data, "shadowedTokenCount")
			start, ok2 := intField(field(data, "shadowedRange"), "start")
			end, ok3 := intField(field(data, "shadowedRange"), "end")
			if !(ok1 && ok2 && ok3) {
				return nil, false, nil
			}
			kind := "summary"
			if event.At("type") == "compaction/prune" {
				kind = "prune"
			}
			return []DerivedValue{eventTime(event), kind, tokensCount, start, end}, true, nil
		},
	}}
}
