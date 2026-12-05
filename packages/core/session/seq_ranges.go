// Port of DSH packages/core/session/src/seq-ranges.ts.
//
// Lossless range encoding for JSONL `sourceEventSeqs` arrays.

package session

import (
	"errors"
	"math"

	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
)

// EncodedSeq is a stored source sequence (float64) or an inclusive
// consecutive range ([]any{start, end}), as JSON values.
type EncodedSeq = sf.Value

func isStrictlyIncreasing(values []SessionSeq) bool {
	for i := 1; i < len(values); i++ {
		if values[i] <= values[i-1] {
			return false
		}
	}
	return true
}

// EncodeSeqRanges replaces profitable consecutive runs (three or more) with
// inclusive [start, end] pairs; a list that is not strictly increasing stays
// verbatim.
func EncodeSeqRanges(values []SessionSeq) []EncodedSeq {
	encoded := make([]EncodedSeq, 0, len(values))
	if !isStrictlyIncreasing(values) {
		for _, v := range values {
			encoded = append(encoded, float64(v))
		}
		return encoded
	}
	for start := 0; start < len(values); {
		end := start
		for end+1 < len(values) && values[end+1] == values[end]+1 {
			end++
		}
		if end-start >= 2 {
			encoded = append(encoded, []sf.Value{float64(values[start]), float64(values[end])})
		} else {
			for i := start; i <= end; i++ {
				encoded = append(encoded, float64(values[i]))
			}
		}
		start = end + 1
	}
	return encoded
}

// DecodeSeqRanges expands a JSON storage-form source sequence array. maxEntries
// is the largest list permitted by the owning event (use MaxSafeInteger for
// no bound).
func DecodeSeqRanges(value sf.Value, maxEntries int) ([]SessionSeq, error) {
	entries, ok := value.([]sf.Value)
	if !ok {
		return nil, errors.New("sourceEventSeqs must be an array")
	}
	decoded := []SessionSeq{}
	hasRange := false
	for _, entry := range entries {
		if n, isNum := sf.AsNumber(entry); isNum {
			if err := assertSeqValue(n); err != nil {
				return nil, err
			}
			if len(decoded) >= maxEntries {
				return nil, errors.New("sourceEventSeqs exceeds its event sequence")
			}
			decoded = append(decoded, SessionSeq(n))
			continue
		}
		pair, isArr := entry.([]sf.Value)
		if !isArr || len(pair) != 2 {
			return nil, errors.New("sourceEventSeqs range entries must be [start, end] pairs")
		}
		start, sok := sf.AsNumber(pair[0])
		if !sok {
			return nil, errors.New("sourceEventSeqs must contain non-negative safe integers")
		}
		if err := assertSeqValue(start); err != nil {
			return nil, err
		}
		end, eok := sf.AsNumber(pair[1])
		if !eok {
			return nil, errors.New("sourceEventSeqs must contain non-negative safe integers")
		}
		if err := assertSeqValue(end); err != nil {
			return nil, err
		}
		if end < start {
			return nil, errors.New("sourceEventSeqs ranges require start <= end")
		}
		length := end - start + 1
		if length > float64(maxEntries-len(decoded)) {
			return nil, errors.New("sourceEventSeqs range exceeds its event sequence")
		}
		for seq := int(start); seq <= int(end); seq++ {
			decoded = append(decoded, SessionSeq(seq))
		}
		hasRange = true
	}
	if hasRange && !isStrictlyIncreasing(decoded) {
		return nil, errors.New("sourceEventSeqs ranges must be strictly increasing")
	}
	return decoded, nil
}

func assertSeqValue(n float64) error {
	if n != math.Trunc(n) || math.Abs(n) > MaxSafeInteger || n < 0 {
		return errors.New("sourceEventSeqs must contain non-negative safe integers")
	}
	return nil
}
