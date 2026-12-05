// Go-only glue (no DSH counterpart): the subset of npm `semver` 7.8.5 that
// plugin-compatibility.ts uses — `semver.valid(version)` and
// `semver.satisfies(version, range, { includePrerelease: true })`.
//
// The parse, the range desugaring (hyphen, caret, tilde, x-range, star) and
// the comparator checks are transcribed from node-semver's classes/range.js,
// classes/comparator.js and classes/semver.js. With `includePrerelease` the
// prerelease-membership test node-semver applies to a comparator set is
// skipped, so satisfying a range is exactly "some `||` alternative matches
// every comparator".

package appboot

import (
	"strconv"
	"strings"
)

// semverVersion is a parsed strict version (build metadata retained for the
// canonical-spelling check).
type semverVersion struct {
	major, minor, patch int64
	prerelease          []string
	build               []string
}

// isNumericIdentifier reports a prerelease identifier made only of digits.
func isNumericIdentifier(value string) bool {
	if value == "" {
		return false
	}
	for _, r := range value {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// compareSemver is node-semver's Semver#compare (build metadata ignored).
func compareSemver(left, right *semverVersion) int {
	for _, pair := range [][2]int64{{left.major, right.major}, {left.minor, right.minor}, {left.patch, right.patch}} {
		if pair[0] != pair[1] {
			if pair[0] < pair[1] {
				return -1
			}
			return 1
		}
	}
	switch {
	case len(left.prerelease) == 0 && len(right.prerelease) == 0:
		return 0
	case len(left.prerelease) == 0:
		return 1
	case len(right.prerelease) == 0:
		return -1
	}
	for i := 0; i < len(left.prerelease) && i < len(right.prerelease); i++ {
		if left.prerelease[i] == right.prerelease[i] {
			continue
		}
		return compareIdentifier(left.prerelease[i], right.prerelease[i])
	}
	switch {
	case len(left.prerelease) == len(right.prerelease):
		return 0
	case len(left.prerelease) < len(right.prerelease):
		return -1
	}
	return 1
}

// compareIdentifier is node-semver's compareIdentifiers.
func compareIdentifier(left, right string) int {
	leftNumeric, rightNumeric := isNumericIdentifier(left), isNumericIdentifier(right)
	switch {
	case leftNumeric && rightNumeric:
		a, _ := strconv.ParseInt(left, 10, 64)
		b, _ := strconv.ParseInt(right, 10, 64)
		if a < b {
			return -1
		}
		if a > b {
			return 1
		}
		return 0
	case leftNumeric:
		return -1
	case rightNumeric:
		return 1
	case left < right:
		return -1
	case left > right:
		return 1
	}
	return 0
}

// numericPart parses one numeric version part without leading zeros.
func numericPart(value string) (int64, bool) {
	if value == "" || (len(value) > 1 && value[0] == '0') {
		return 0, false
	}
	number, err := strconv.ParseInt(value, 10, 64)
	if err != nil || number < 0 {
		return 0, false
	}
	return number, true
}

// validIdentifierList validates dot-separated prerelease or build identifiers.
func validIdentifierList(value string, prerelease bool) bool {
	if value == "" {
		return false
	}
	for _, identifier := range strings.Split(value, ".") {
		if identifier == "" {
			return false
		}
		numeric := true
		for _, r := range identifier {
			if r >= '0' && r <= '9' {
				continue
			}
			numeric = false
			if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r == '-') {
				return false
			}
		}
		if prerelease && numeric && len(identifier) > 1 && identifier[0] == '0' {
			return false
		}
	}
	return true
}

// parseSemver parses a strict semantic version (no loose forms, no leading
// `v`).
func parseSemver(value string) (*semverVersion, bool) {
	if value == "" || len(value) > 256 || strings.TrimSpace(value) != value {
		return nil, false
	}
	body, prerelease, build := value, "", ""
	if index := strings.IndexByte(body, '+'); index >= 0 {
		build = body[index+1:]
		body = body[:index]
		if !validIdentifierList(build, false) {
			return nil, false
		}
	}
	if index := strings.IndexByte(body, '-'); index >= 0 {
		prerelease = body[index+1:]
		body = body[:index]
		if !validIdentifierList(prerelease, true) {
			return nil, false
		}
	}
	parts := strings.Split(body, ".")
	if len(parts) != 3 {
		return nil, false
	}
	version := &semverVersion{}
	for index, target := range []*int64{&version.major, &version.minor, &version.patch} {
		number, ok := numericPart(parts[index])
		if !ok {
			return nil, false
		}
		*target = number
	}
	if prerelease != "" {
		version.prerelease = strings.Split(prerelease, ".")
	}
	if build != "" {
		version.build = strings.Split(build, ".")
	}
	return version, true
}

// SemverValid is `semver.valid(version)`.
func SemverValid(value string) bool {
	_, ok := parseSemver(value)
	return ok
}

// partialVersion is one range part; a nil component is an x component.
type partialVersion struct {
	major, minor, patch *int64
	prerelease          []string
	build               []string
}

// text renders the partial version the way node-semver's desugaring does.
func (p partialVersion) text(withBuild bool) string {
	var b strings.Builder
	b.WriteString(strconv.FormatInt(*p.major, 10))
	b.WriteByte('.')
	if p.minor == nil {
		b.WriteString("0")
	} else {
		b.WriteString(strconv.FormatInt(*p.minor, 10))
	}
	b.WriteByte('.')
	if p.patch == nil {
		b.WriteString("0")
	} else {
		b.WriteString(strconv.FormatInt(*p.patch, 10))
	}
	if len(p.prerelease) > 0 {
		b.WriteString("-")
		b.WriteString(strings.Join(p.prerelease, "."))
	}
	if withBuild && len(p.build) > 0 {
		b.WriteString("+")
		b.WriteString(strings.Join(p.build, "."))
	}
	return b.String()
}

// isXComponent reports an x/star component.
func isXComponent(value string) bool {
	return value == "" || value == "x" || value == "X" || value == "*"
}

// parsePartial parses one range part (`v?1[.2[.3]][-pre][+build]`, x allowed).
func parsePartial(value string) (partialVersion, bool) {
	var partial partialVersion
	body := strings.TrimPrefix(value, "v")
	build, prerelease := "", ""
	if index := strings.IndexByte(body, '+'); index >= 0 {
		build = body[index+1:]
		body = body[:index]
		if !validIdentifierList(build, false) {
			return partial, false
		}
	}
	if index := strings.IndexByte(body, '-'); index >= 0 {
		prerelease = body[index+1:]
		body = body[:index]
		if !validIdentifierList(prerelease, true) {
			return partial, false
		}
	}
	if body == "" {
		return partial, false
	}
	parts := strings.Split(body, ".")
	if len(parts) > 3 {
		return partial, false
	}
	// node-semver's invalidXRangeOrder: an x component may only be followed by
	// x components.
	for index, part := range parts {
		if isXComponent(part) {
			for _, later := range parts[index:] {
				if !isXComponent(later) {
					return partial, false
				}
			}
			break
		}
		number, ok := numericPart(part)
		if !ok {
			return partial, false
		}
		value := number
		switch index {
		case 0:
			partial.major = &value
		case 1:
			partial.minor = &value
		default:
			partial.patch = &value
		}
	}
	if partial.major == nil {
		return partial, true
	}
	if partial.patch == nil {
		// A prerelease belongs to a complete version only.
		partial.prerelease = nil
	} else if prerelease != "" {
		partial.prerelease = strings.Split(prerelease, ".")
	}
	if build != "" {
		partial.build = strings.Split(build, ".")
	}
	return partial, true
}

// semverComparator is one parsed comparator: an operator and its version.
type semverComparator struct {
	operator string
	version  semverVersion
	any      bool
}

// semverSet is one `||` alternative: every comparator must match.
type semverSet []semverComparator

// matches reports whether the version satisfies every comparator of the set.
func (set semverSet) matches(version *semverVersion) bool {
	for _, comparator := range set {
		if comparator.any {
			continue
		}
		order := compareSemver(version, &comparator.version)
		satisfied := false
		switch comparator.operator {
		case "=":
			satisfied = order == 0
		case ">":
			satisfied = order > 0
		case ">=":
			satisfied = order >= 0
		case "<":
			satisfied = order < 0
		case "<=":
			satisfied = order <= 0
		}
		if !satisfied {
			return false
		}
	}
	return true
}

// SemverSatisfies is `semver.satisfies(version, range, { includePrerelease: true })`.
func SemverSatisfies(version, rangeSpec string) bool {
	parsed, ok := parseSemver(version)
	if !ok {
		return false
	}
	sets, ok := parseSemverRange(rangeSpec)
	if !ok {
		return false
	}
	for _, set := range sets {
		if set.matches(parsed) {
			return true
		}
	}
	return false
}

// parseSemverRange desugars one range into its `||` alternatives. An empty
// range is `*` (node-semver's `validRange(”)`), so every version satisfies it;
// callers that treat a blank range as unmet check it themselves.
func parseSemverRange(rangeSpec string) ([]semverSet, bool) {
	if strings.TrimSpace(rangeSpec) == "" {
		return []semverSet{{{any: true}}}, true
	}
	alternatives := strings.Split(rangeSpec, "||")
	sets := make([]semverSet, 0, len(alternatives))
	for _, alternative := range alternatives {
		set, ok := parseSemverSet(strings.TrimSpace(alternative))
		if !ok {
			return nil, false
		}
		sets = append(sets, set)
	}
	return sets, true
}

// parseSemverSet desugars one whitespace-separated comparator list.
func parseSemverSet(text string) (semverSet, bool) {
	if text == "" {
		return semverSet{{any: true}}, true
	}
	tokens := strings.Fields(text)
	if lower, upper, ok := splitHyphenRange(text); ok {
		expanded, ok := hyphenRange(lower, upper)
		if !ok {
			return nil, false
		}
		tokens = expanded
	}
	comparators := semverSet{}
	for _, token := range tokens {
		parts, ok := desugarComparator(token)
		if !ok {
			return nil, false
		}
		for _, part := range parts {
			comparator, ok := parseComparator(part)
			if !ok {
				return nil, false
			}
			comparators = append(comparators, comparator)
		}
	}
	if len(comparators) == 0 {
		comparators = append(comparators, semverComparator{any: true})
	}
	return comparators, true
}

// splitHyphenRange splits `lower - upper`, node-semver's HYPHENRANGE.
func splitHyphenRange(text string) (string, string, bool) {
	lower, upper, found := strings.Cut(text, " - ")
	if !found {
		return "", "", false
	}
	lower, upper = strings.TrimSpace(lower), strings.TrimSpace(upper)
	if strings.Contains(lower, " ") || strings.Contains(upper, " ") {
		return "", "", false
	}
	return lower, upper, true
}

// hyphenRange desugars `lower - upper` (node-semver hyphenReplace).
func hyphenRange(lowerText, upperText string) ([]string, bool) {
	from, ok := parsePartial(lowerText)
	if !ok {
		return nil, false
	}
	to, ok := parsePartial(upperText)
	if !ok {
		return nil, false
	}
	tokens := []string{}
	switch {
	case from.major == nil:
	case from.minor == nil, from.patch == nil:
		// includePrerelease appends -0, so the whole x-range participates.
		tokens = append(tokens, ">="+from.text(true)+"-0")
	case len(from.prerelease) > 0:
		tokens = append(tokens, ">="+from.text(true))
	default:
		tokens = append(tokens, ">="+from.text(true)+"-0")
	}
	switch {
	case to.major == nil:
	case to.minor == nil:
		tokens = append(tokens, "<"+strconv.FormatInt(*to.major+1, 10)+".0.0-0")
	case to.patch == nil:
		tokens = append(tokens, "<"+strconv.FormatInt(*to.major, 10)+"."+strconv.FormatInt(*to.minor+1, 10)+".0-0")
	case len(to.prerelease) > 0:
		tokens = append(tokens, "<="+to.text(false))
	default:
		// includePrerelease: the exclusive bound is the next patch's -0.
		tokens = append(tokens, "<"+strconv.FormatInt(*to.major, 10)+"."+strconv.FormatInt(*to.minor, 10)+"."+strconv.FormatInt(*to.patch+1, 10)+"-0")
	}
	return tokens, true
}

// desugarComparator expands one comparator token into concrete comparator
// texts (node-semver's replaceCaret, replaceTilde, replaceXRange and
// replaceStars, in that order).
func desugarComparator(token string) ([]string, bool) {
	operator := ""
	for _, candidate := range []string{">=", "<=", ">", "<", "=", "~", "^"} {
		if strings.HasPrefix(token, candidate) {
			operator = candidate
			token = strings.TrimSpace(token[len(candidate):])
			break
		}
	}
	partial, ok := parsePartial(token)
	if !ok {
		return nil, false
	}
	switch operator {
	case "^":
		return caretRange(partial)
	case "~":
		return tildeRange(partial)
	}
	return xRange(operator, partial)
}

// caretRange is node-semver's replaceCaret with includePrerelease.
func caretRange(partial partialVersion) ([]string, bool) {
	if partial.major == nil {
		return nil, true
	}
	lower := ">=" + partial.text(false)
	switch {
	case partial.minor == nil:
		return []string{lower + "-0", "<" + strconv.FormatInt(*partial.major+1, 10) + ".0.0-0"}, true
	case partial.patch == nil:
		if *partial.major == 0 {
			return []string{lower + "-0", "<0." + strconv.FormatInt(*partial.minor+1, 10) + ".0-0"}, true
		}
		return []string{lower + "-0", "<" + strconv.FormatInt(*partial.major+1, 10) + ".0.0-0"}, true
	}
	upper := ""
	switch {
	case *partial.major > 0:
		upper = "<" + strconv.FormatInt(*partial.major+1, 10) + ".0.0-0"
	case *partial.minor > 0:
		upper = "<0." + strconv.FormatInt(*partial.minor+1, 10) + ".0-0"
	default:
		upper = "<0.0." + strconv.FormatInt(*partial.patch+1, 10) + "-0"
	}
	return []string{lower, upper}, true
}

// tildeRange is node-semver's replaceTilde with includePrerelease.
func tildeRange(partial partialVersion) ([]string, bool) {
	if partial.major == nil {
		return nil, true
	}
	lower := ">=" + partial.text(false)
	switch {
	case partial.minor == nil:
		return []string{lower + "-0", "<" + strconv.FormatInt(*partial.major+1, 10) + ".0.0-0"}, true
	case partial.patch == nil:
		return []string{lower + "-0",
			"<" + strconv.FormatInt(*partial.major, 10) + "." + strconv.FormatInt(*partial.minor+1, 10) + ".0-0"}, true
	}
	return []string{lower, "<" + strconv.FormatInt(*partial.major, 10) + "." +
		strconv.FormatInt(*partial.minor+1, 10) + ".0-0"}, true
}

// xRange is node-semver's replaceXRange with includePrerelease.
func xRange(operator string, partial partialVersion) ([]string, bool) {
	if operator == "=" && partial.patch == nil {
		operator = ""
	}
	if partial.major == nil {
		if operator == ">" || operator == "<" {
			return []string{"<0.0.0-0"}, true
		}
		return nil, true
	}
	major, minor := *partial.major, int64(0)
	if partial.minor != nil {
		minor = *partial.minor
	}
	if partial.patch != nil {
		// A concrete version: every operator applies directly.
		version := partial.text(true)
		if operator == "" {
			operator = "="
		}
		return []string{operator + version}, true
	}
	switch operator {
	case ">":
		if partial.minor == nil {
			return []string{">=" + strconv.FormatInt(major+1, 10) + ".0.0-0"}, true
		}
		return []string{">=" + strconv.FormatInt(major, 10) + "." + strconv.FormatInt(minor+1, 10) + ".0-0"}, true
	case ">=":
		return []string{">=" + strconv.FormatInt(major, 10) + "." + strconv.FormatInt(minor, 10) + ".0-0"}, true
	case "<":
		return []string{"<" + strconv.FormatInt(major, 10) + "." + strconv.FormatInt(minor, 10) + ".0-0"}, true
	case "<=":
		if partial.minor == nil {
			return []string{"<" + strconv.FormatInt(major+1, 10) + ".0.0-0"}, true
		}
		return []string{"<" + strconv.FormatInt(major, 10) + "." + strconv.FormatInt(minor+1, 10) + ".0-0"}, true
	}
	if partial.minor == nil {
		return []string{">=" + strconv.FormatInt(major, 10) + ".0.0-0",
			"<" + strconv.FormatInt(major+1, 10) + ".0.0-0"}, true
	}
	return []string{">=" + strconv.FormatInt(major, 10) + "." + strconv.FormatInt(minor, 10) + ".0-0",
		"<" + strconv.FormatInt(major, 10) + "." + strconv.FormatInt(minor+1, 10) + ".0-0"}, true
}

// parseComparator parses one concrete comparator text.
func parseComparator(text string) (semverComparator, bool) {
	if text == "*" || text == "x" || text == "X" {
		return semverComparator{any: true}, true
	}
	operator := "="
	for _, candidate := range []string{">=", "<=", ">", "<", "="} {
		if strings.HasPrefix(text, candidate) {
			operator = candidate
			text = text[len(candidate):]
			break
		}
	}
	// node-semver drops `>=0.0.0` (and `>=0.0.0-0` with includePrerelease).
	if operator == ">=" && (text == "0.0.0" || text == "0.0.0-0") {
		return semverComparator{any: true}, true
	}
	version, ok := parseSemver(text)
	if !ok {
		return semverComparator{}, false
	}
	return semverComparator{operator: operator, version: *version}, true
}
