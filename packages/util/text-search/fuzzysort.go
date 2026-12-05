// Go-only glue (no DSH counterpart): the subset of npm `fuzzysort` 4.0.2 that
// index.ts uses — `fuzzysort.prepare(target)` and `fuzzysort.single(search,
// prepared)` with `result.score` and `result.indexes` — transcribed from
// fuzzysort.js (single, algorithm, algorithm2, algorithmSpaces,
// calculateScore, prepTarget, prepQuery, the beginning scans, character
// remapping and normalizeScore). Strings are UTF-16 code units, as in
// JavaScript, so indexes and lengths agree with DSH.

package textsearch

import (
	"math"
	"slices"
)

const spaceBit = uint32(1) << 27

// fzTarget is a prepared fuzzysort target (its Result object).
type fzTarget struct {
	target               []uint16
	lower                []uint16 // _targetLower / _targetLowerCodes
	bitflags             uint32
	nextBeginningIndexes []int
	beginnings           []int
	beginningsLen        int
	singleMatchCode      int
	singleMatchIndex     int
	singleMatchStrict    bool
	score                float64
	indexes              []int
}

// fzQuery is a prepared fuzzysort search.
type fzQuery struct {
	lower    []uint16
	bitflags uint32
	hasSpace bool
	parts    []*fzQuery
}

// fzResult is a materialized match.
type fzResult struct {
	score   float64 // normalized, as result.score
	indexes []int   // sorted ascending, as result.indexes
}

var remappings = func() map[uint16]uint16 {
	from := toU16("\\\"`‘’‚‛“”„‟«»‹›‐–—−⁄∕…øØłŁđĐðÐıħĦŧŦ")
	to := toU16("/''''''''''''''----//.oOlLdDdDihHtT")
	m := map[uint16]uint16{}
	for i := range from {
		m[from[i]] = to[i]
	}
	return m
}()

func remapCharacter(c uint16) uint16 {
	if mapped, ok := remappings[c]; ok {
		return mapped
	}
	if c < 128 {
		return c
	}
	if c >= 0xd800 && c <= 0xdfff {
		return c // a lone surrogate normalizes to itself
	}
	var kept []rune
	for _, r := range nfkdRunes([]rune{rune(c)}) {
		if r < 0x300 || r > 0x36f {
			kept = append(kept, r)
		}
	}
	if units := encodeU16(kept); len(units) == 1 {
		return units[0]
	}
	return c
}

func remapChars(value []uint16) []uint16 {
	needs := false
	for _, c := range value {
		if c >= 0x80 || c == '\\' || c == '"' || c == '`' {
			needs = true
			break
		}
	}
	if !needs {
		return value
	}
	out := make([]uint16, len(value))
	for i, c := range value {
		if c >= 0x80 || c == '\\' || c == '"' || c == '`' {
			c = remapCharacter(c)
		}
		out[i] = c
	}
	return out
}

func lowerInfoRemapped(value []uint16) *fzQuery {
	lower := jsLowerU16(value)
	info := &fzQuery{lower: lower}
	for _, code := range lower {
		if code == 32 {
			info.hasSpace = true
			info.bitflags |= spaceBit
			continue
		}
		var bit uint
		switch {
		case code >= 97 && code <= 122:
			bit = uint(code - 97)
		case code >= 48 && code <= 57:
			bit = 26
		case code <= 127:
			bit = 30
		default:
			bit = 31
		}
		info.bitflags |= 1 << bit
	}
	return info
}

// fzPrepare is fuzzysort.prepare.
func fzPrepare(target []uint16) *fzTarget {
	info := lowerInfoRemapped(remapChars(target))
	return &fzTarget{target: target, lower: info.lower, bitflags: info.bitflags, score: math.Inf(-1), singleMatchCode: -1, singleMatchIndex: -1}
}

func isJSSpace(c uint16) bool {
	switch c {
	case '\t', '\n', '\v', '\f', '\r', ' ', 0xa0, 0x1680, 0x2028, 0x2029, 0x202f, 0x205f, 0x3000, 0xfeff:
		return true
	}
	return c >= 0x2000 && c <= 0x200a
}

func trimU16(s []uint16) []uint16 {
	for len(s) > 0 && isJSSpace(s[0]) {
		s = s[1:]
	}
	for len(s) > 0 && isJSSpace(s[len(s)-1]) {
		s = s[:len(s)-1]
	}
	return s
}

func fzPrepQuery(search []uint16) *fzQuery {
	info := lowerInfoRemapped(trimU16(remapChars(search)))
	info.bitflags &^= spaceBit
	if info.hasSpace {
		var seen [][]uint16
		for _, part := range splitSpaces(info.lower) {
			if !slices.ContainsFunc(seen, func(s []uint16) bool { return slices.Equal(s, part) }) {
				seen = append(seen, part)
			}
		}
		for _, part := range seen {
			info.parts = append(info.parts, fzPrepQuery(part))
		}
	}
	return info
}

// splitSpaces is `value.split(/\s+/)`.
func splitSpaces(value []uint16) [][]uint16 {
	var parts [][]uint16
	start := 0
	for i := 0; i < len(value); {
		if !isJSSpace(value[i]) {
			i++
			continue
		}
		parts = append(parts, value[start:i])
		for i < len(value) && isJSSpace(value[i]) {
			i++
		}
		start = i
	}
	return append(parts, value[start:])
}

// fzSingle is fuzzysort.single(search, prepared); nil when it does not match.
func fzSingle(search []uint16, target *fzTarget) *fzResult {
	if len(search) == 0 {
		return nil
	}
	query := fzPrepQuery(search)
	if query.bitflags&target.bitflags != query.bitflags {
		return nil
	}
	var matched *fzTarget
	if !query.hasSpace && len(query.lower) == 2 {
		matched = algorithm2(query, target)
	} else {
		matched = algorithm(query, target, false, false, true)
	}
	if matched == nil {
		return nil
	}
	indexes := append([]int(nil), matched.indexes...)
	slices.Sort(indexes)
	return &fzResult{score: normalizeScore(matched.score), indexes: indexes}
}

func normalizeScore(value float64) float64 {
	if math.IsInf(value, -1) {
		return 0
	}
	if value > 1 {
		return value
	}
	return math.Pow(math.E, (math.Pow(-value+1, .04307)-1)*-2)
}

func codeAt(codes []uint16, i int) int {
	if i < 0 || i >= len(codes) {
		return -1
	}
	return int(codes[i])
}

func indexOfU16(hay, needle []uint16, from int) int {
	if from < 0 {
		from = 0
	}
	for i := from; i+len(needle) <= len(hay); i++ {
		if slices.Equal(hay[i:i+len(needle)], needle) {
			return i
		}
	}
	return -1
}

// scanBeginnings visits each word beginning of the remapped target.
func scanBeginnings(prepared *fzTarget, visit func(int)) {
	target := remapChars(prepared.target)
	wasUpper, wasAlnum := false, false
	count := 0
	for i, code := range target {
		upper := code >= 65 && code <= 90
		alnum := upper || (code >= 97 && code <= 122) || (code >= 48 && code <= 57)
		beginning := (upper && !wasUpper) || !wasAlnum || !alnum
		wasUpper, wasAlnum = upper, alnum
		if beginning {
			count++
			visit(i)
		}
	}
	prepared.beginningsLen = count
}

func prepareSingleMatch(prepared *fzTarget, searchCode, fallbackIndex int) {
	matchI, strict := fallbackIndex, false
	scanBeginnings(prepared, func(i int) {
		if !strict && searchCode == codeAt(prepared.lower, i) {
			matchI, strict = i, true
		}
	})
	prepared.singleMatchCode, prepared.singleMatchIndex, prepared.singleMatchStrict = searchCode, matchI, strict
}

func makeBeginnings(prepared *fzTarget) []int {
	beginnings := []int{}
	scanBeginnings(prepared, func(i int) { beginnings = append(beginnings, i) })
	return beginnings
}

func makeNextBeginnings(prepared *fzTarget) []int {
	next := make([]int, len(prepared.target))
	fill := 0
	scanBeginnings(prepared, func(i int) {
		for ; fill < i; fill++ {
			next[fill] = i
		}
	})
	for ; fill < len(prepared.target); fill++ {
		next[fill] = len(prepared.target)
	}
	return next
}

// nextAt reads _nextBeginningIndexes; an index past the target (possible
// only when lowercasing lengthened it) reads as the end.
func nextAt(next []int, i int) int {
	if i < 0 || i >= len(next) {
		return len(next)
	}
	return next[i]
}

func lowerBound(values []int, start, end, value int) int {
	for start < end {
		middle := (start + end) >> 1
		if values[middle] < value {
			start = middle + 1
		} else {
			end = middle
		}
	}
	return start
}

func isBeginning(indexes []int, start, end, index int) bool {
	found := lowerBound(indexes, start, end, index)
	return found < end && indexes[found] == index
}

func algorithm2(search *fzQuery, target *fzTarget) *fzTarget {
	targetCodes := target.lower
	targetLen := len(targetCodes)
	firstCode, secondCode := int(search.lower[0]), int(search.lower[1])

	first := 0
	for codeAt(targetCodes, first) != firstCode {
		if first++; first >= targetLen {
			return nil
		}
	}
	second := first + 1
	for codeAt(targetCodes, second) != secondCode {
		if second++; second >= targetLen {
			return nil
		}
	}

	if target.beginnings == nil {
		target.beginnings = makeBeginnings(target)
	}
	beginnings := target.beginnings
	start, end := 0, len(beginnings)

	substringI := indexOfU16(target.lower, search.lower, first)
	substring := substringI != -1
	low := lowerBound(beginnings, start, end, substringI)
	substringStart := substring && low < end && beginnings[low] == substringI
	strict := substringStart && substringI == first

	if !strict {
		firstBeginning := start
		for firstBeginning < end && beginnings[firstBeginning] < first {
			firstBeginning++
		}
		for backtracks := 0; firstBeginning < end; {
			strictFirst := beginnings[firstBeginning]
			if codeAt(targetCodes, strictFirst) != firstCode {
				firstBeginning++
				continue
			}
			consecutive := strictFirst + 1
			if codeAt(targetCodes, consecutive) == secondCode {
				first, second, strict = strictFirst, consecutive, true
				break
			}
			secondBeginning := firstBeginning + 1
			for secondBeginning < end && beginnings[secondBeginning] <= consecutive {
				secondBeginning++
			}
			for secondBeginning < end && codeAt(targetCodes, beginnings[secondBeginning]) != secondCode {
				secondBeginning++
			}
			if secondBeginning < end {
				first, second, strict = strictFirst, beginnings[secondBeginning], true
				break
			}
			if backtracks++; backtracks > 200 {
				break
			}
			firstBeginning++
		}
	}

	if substring && !substringStart {
		for low < end && beginnings[low] <= substringI {
			low++
		}
		for ; low < end; low++ {
			index := beginnings[low]
			if codeAt(targetCodes, index) == firstCode && codeAt(targetCodes, index+1) == secondCode {
				substringI, substringStart = index, true
				break
			}
		}
	}

	if substring && (!strict || substringStart) {
		first, second = substringI, substringI+1
	}

	resultScore := 0.0
	if second-first != 1 {
		resultScore = float64(first - second*2 - 11)
	}
	if first != 0 {
		resultScore -= float64(first*first) * .2
	}
	if !strict {
		resultScore *= 1000
	} else if end-start > 24 {
		resultScore *= float64((end - start - 24) * 10)
	}
	lengthPenalty := float64(targetLen-2) / 2
	resultScore -= lengthPenalty
	if substring {
		resultScore /= 5
	}
	if substringStart {
		resultScore /= 5
	}
	resultScore -= lengthPenalty
	substringEnd := substring && second == first+1 && (second+1 == targetLen || isBeginning(beginnings, start, end, second+1))
	if substringEnd {
		target.score = resultScore + math.Min(4, -resultScore/2)
	} else {
		target.score = resultScore
	}
	target.indexes = []int{first, second}
	return target
}

// algorithm is fuzzysort's general matcher with beginnings=null.
func algorithm(search *fzQuery, target *fzTarget, spaces, changed, singleMatch bool) *fzTarget {
	if !spaces && search.hasSpace {
		return algorithmSpaces(search, target)
	}
	searchCodes := search.lower
	targetCodes := target.lower
	searchLen, targetLen := len(searchCodes), len(targetCodes)
	if searchLen == 0 {
		return nil
	}
	simpleMatch := make([]int, searchLen)
	searchCode := int(searchCodes[0])
	searchI, targetI := 0, 0
	for {
		if searchCode == codeAt(targetCodes, targetI) {
			simpleMatch[searchI] = targetI
			if searchI++; searchI == searchLen {
				break
			}
			searchCode = int(searchCodes[searchI])
		}
		if targetI++; targetI >= targetLen {
			return nil
		}
	}

	if searchLen == 1 && !changed && singleMatch {
		var matchI int
		var strict bool
		if target.singleMatchCode == searchCode {
			matchI, strict = target.singleMatchIndex, target.singleMatchStrict
		} else if target.nextBeginningIndexes != nil {
			next := target.nextBeginningIndexes
			targetI = 0
			if simpleMatch[0] != 0 {
				targetI = nextAt(next, simpleMatch[0]-1)
			}
			for targetI < targetLen && searchCode != codeAt(targetCodes, targetI) {
				targetI = nextAt(next, targetI)
			}
			strict = targetI < targetLen
			matchI = simpleMatch[0]
			if strict {
				matchI = targetI
			}
		} else {
			prepareSingleMatch(target, searchCode, simpleMatch[0])
			matchI, strict = target.singleMatchIndex, target.singleMatchStrict
		}
		resultScore := 0.0
		if matchI != 0 {
			resultScore = -float64(matchI*matchI) * .2
		}
		if !strict {
			resultScore *= 1000
		} else if target.beginningsLen > 24 {
			resultScore *= float64((target.beginningsLen - 24) * 10)
		}
		target.score = resultScore - float64(targetLen-1)
		target.indexes = []int{matchI}
		return target
	}

	searchI = 0
	strict := false
	strictMatch := make([]int, searchLen)
	strictLen := 0
	if target.nextBeginningIndexes == nil {
		target.nextBeginningIndexes = makeNextBeginnings(target)
	}
	next := target.nextBeginningIndexes
	beginningLen := target.beginningsLen
	if changed {
		beginningLen = 0
	}
	if beginningLen == 0 {
		beginningLen = 1
		for i := nextAt(next, 0); i < targetLen; i = nextAt(next, i) {
			beginningLen++
		}
		if !changed {
			target.beginningsLen = beginningLen
		}
	}

	substringI := -1
	if searchLen > 1 {
		substringI = indexOfU16(target.lower, search.lower, simpleMatch[0])
	}
	isSubstring := substringI != -1
	substringStart := isSubstring && (substringI == 0 || nextAt(next, substringI-1) == substringI)

	if substringStart && substringI == simpleMatch[0] {
		strict = true
	} else {
		targetI = 0
		if simpleMatch[0] != 0 {
			targetI = nextAt(next, simpleMatch[0]-1)
		}
		backtracks := 0
		if targetI != targetLen {
			for {
				if targetI >= targetLen {
					if searchI <= 0 {
						break
					}
					if backtracks++; backtracks > 200 {
						break
					}
					searchI--
					strictLen--
					previous := strictMatch[strictLen]
					targetI = nextAt(next, previous)
				} else if int(searchCodes[searchI]) == codeAt(targetCodes, targetI) {
					strictMatch[strictLen] = targetI
					strictLen++
					if searchI++; searchI == searchLen {
						strict = true
						break
					}
					targetI++
				} else {
					targetI = nextAt(next, targetI)
				}
			}
		}
	}

	if isSubstring && !substringStart {
		for i := 0; i < len(next); i = next[i] {
			if i <= substringI {
				continue
			}
			s := 0
			for s < searchLen && int(searchCodes[s]) == codeAt(targetCodes, i+s) {
				s++
			}
			if s == searchLen {
				substringI, substringStart = i, true
				break
			}
		}
	}

	var matches []int
	switch {
	case !strict:
		if isSubstring {
			for i := 0; i < searchLen; i++ {
				simpleMatch[i] = substringI + i
			}
		}
		matches = simpleMatch
	case substringStart:
		for i := 0; i < searchLen; i++ {
			simpleMatch[i] = substringI + i
		}
		matches = simpleMatch
	default:
		matches = strictMatch
	}

	matchEnd := matches[searchLen-1] + 1
	substringEnd := isSubstring && matchEnd-matches[0] == searchLen && (matchEnd == targetLen || nextAt(next, matchEnd-1) == matchEnd)
	target.score = calculateScore(matches, searchLen, targetLen, strict, beginningLen, isSubstring, substringStart, substringEnd)
	target.indexes = append([]int(nil), matches[:searchLen]...)
	return target
}

func calculateScore(matches []int, searchLen, targetLen int, strict bool, beginningLen int, substring, substringStart, substringEnd bool) float64 {
	score := 0.0
	groups := 0
	for i := 1; i < searchLen; i++ {
		if matches[i]-matches[i-1] != 1 {
			score -= float64(matches[i])
			groups++
		}
	}
	unmatchedDistance := matches[searchLen-1] - matches[0] - (searchLen - 1)
	score -= float64((12 + unmatchedDistance) * groups)
	if matches[0] != 0 {
		score -= float64(matches[0]*matches[0]) * .2
	}
	if !strict {
		score *= 1000
	} else if beginningLen > 24 {
		score *= float64((beginningLen - 24) * 10)
	}
	lengthPenalty := float64(targetLen-searchLen) / 2
	score -= lengthPenalty
	substringBonus := float64(1 + searchLen*searchLen)
	if substring {
		score /= substringBonus
	}
	if substringStart {
		score /= substringBonus
	}
	score -= lengthPenalty
	if substringEnd {
		return score + math.Min(4, -score/2)
	}
	return score
}

// algorithmSpaces is fuzzysort's multi-word matcher (partial=false).
func algorithmSpaces(search *fzQuery, target *fzTarget) *fzTarget {
	var seen []int
	seenSet := map[int]bool{}
	score := 0.0
	var result *fzTarget
	previousFirst := 0
	searches := search.parts
	type change struct{ index, previous int }
	var changes []change
	reset := func() {
		for i := len(changes) - 1; i >= 0; i-- {
			target.nextBeginningIndexes[changes[i].index] = changes[i].previous
		}
	}
	for i, part := range searches {
		result = algorithm(part, target, false, len(changes) != 0, false)
		if result == nil {
			reset()
			return nil
		}
		if i < len(searches)-1 {
			indexes := result.indexes
			consecutive := true
			for j := 0; j < len(indexes)-1; j++ {
				if indexes[j+1]-indexes[j] != 1 {
					consecutive = false
					break
				}
			}
			if consecutive {
				beginning := indexes[len(indexes)-1] + 1
				next := target.nextBeginningIndexes
				if beginning-1 < len(next) {
					previous := next[beginning-1]
					for j := beginning - 1; j >= 0 && next[j] == previous; j-- {
						next[j] = beginning
						changes = append(changes, change{j, previous})
					}
				}
			}
		}
		partScore := result.score / float64(len(searches))
		score += partScore
		if result.indexes[0] < previousFirst {
			score -= float64(previousFirst-result.indexes[0]) * 2
		}
		previousFirst = result.indexes[0]
		for _, index := range result.indexes {
			if !seenSet[index] {
				seenSet[index] = true
				seen = append(seen, index)
			}
		}
	}
	reset()
	if target.bitflags&spaceBit != 0 {
		if spaced := algorithm(search, target, true, false, true); spaced != nil && spaced.score > score {
			return spaced
		}
	}
	result.indexes = seen
	result.score = score
	return result
}
