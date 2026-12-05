// Go-only glue (no DSH counterpart): the subset of npm `semver` 7.8.5 that
// index.ts uses — `semver.validRange(range)` and `semver.rcompare(a, b)` in
// strict (non-loose, no includePrerelease) mode. The token regexes, the
// range desugaring (hyphen, comparator trim, tilde, caret, x-range, star,
// >=0.0.0) and the comparator/version checks are transcribed from
// node-semver's internal/re.js (its ReDoS-safe variants), classes/range.js,
// classes/comparator.js, classes/semver.js and internal/identifiers.js.

package pluginmarketindex

import (
	"errors"
	"math"
	"regexp"
	"strconv"
	"strings"
)

const (
	semverMaxLength          = 256
	semverMaxSafeBuildLength = semverMaxLength - 6
	semverMaxSafeInteger     = 9007199254740991
)

// jsWhitespace is JavaScript's `\s` (WhiteSpace and LineTerminator).
const jsWhitespace = `[\t\n\v\f\r \x{a0}\x{1680}\x{2000}-\x{200a}\x{2028}\x{2029}\x{202f}\x{205f}\x{3000}\x{feff}]`

// safe applies node-semver's makeSafeRegex, then spells JavaScript's `\s`
// and `\d`.
func safe(value string) string {
	for _, r := range []struct {
		token string
		max   int
	}{{`\s`, 1}, {`\d`, semverMaxLength}, {`[a-zA-Z0-9-]`, semverMaxSafeBuildLength}} {
		value = strings.ReplaceAll(value, r.token+"*", r.token+"{0,"+strconv.Itoa(r.max)+"}")
		value = strings.ReplaceAll(value, r.token+"+", r.token+"{1,"+strconv.Itoa(r.max)+"}")
	}
	return spell(value)
}

func spell(value string) string {
	value = strings.ReplaceAll(value, `[v=\s]`, `[v=`+jsWhitespace[1:len(jsWhitespace)-1]+`]`)
	value = strings.ReplaceAll(value, `\s`, jsWhitespace)
	return strings.ReplaceAll(value, `\d`, `[0-9]`)
}

var (
	srcNumericIdentifier      = `0|[1-9]\d*`
	srcNumericIdentifierLoose = `\d+`
	srcNonNumericIdentifier   = `\d*[a-zA-Z-][a-zA-Z0-9-]*`
	srcMainVersion            = `(` + srcNumericIdentifier + `)\.(` + srcNumericIdentifier + `)\.(` + srcNumericIdentifier + `)`
	srcMainVersionLoose       = `(` + srcNumericIdentifierLoose + `)\.(` + srcNumericIdentifierLoose + `)\.(` + srcNumericIdentifierLoose + `)`
	srcPrereleaseIdentifier   = `(?:` + srcNonNumericIdentifier + `|` + srcNumericIdentifier + `)`
	srcPrereleaseIdentLoose   = `(?:` + srcNonNumericIdentifier + `|` + srcNumericIdentifierLoose + `)`
	srcPrerelease             = `(?:-(` + srcPrereleaseIdentifier + `(?:\.` + srcPrereleaseIdentifier + `)*))`
	srcPrereleaseLoose        = `(?:-?(` + srcPrereleaseIdentLoose + `(?:\.` + srcPrereleaseIdentLoose + `)*))`
	srcBuildIdentifier        = `[a-zA-Z0-9-]+`
	srcBuild                  = `(?:\+(` + srcBuildIdentifier + `(?:\.` + srcBuildIdentifier + `)*))`
	srcFullPlain              = `v?` + srcMainVersion + srcPrerelease + `?` + srcBuild + `?`
	srcLoosePlain             = `[v=\s]*` + srcMainVersionLoose + srcPrereleaseLoose + `?` + srcBuild + `?`
	srcGTLT                   = `((?:<|>)?=?)`
	srcXRangeIdentifier       = srcNumericIdentifier + `|x|X|\*`
	srcXRangePlain            = `[v=\s]*(` + srcXRangeIdentifier + `)(?:\.(` + srcXRangeIdentifier + `)(?:\.(` + srcXRangeIdentifier + `)(?:` + srcPrerelease + `)?` + srcBuild + `?)?)?`
	srcLoneTilde              = `(?:~>?)`
	srcLoneCaret              = `(?:\^)`

	reFull           = regexp.MustCompile(safe(`^` + srcFullPlain + `$`))
	reBuild          = regexp.MustCompile(safe(srcBuild))
	reBuildStrip     = regexp.MustCompile(spell(srcBuild)) // unbounded, as range.js BUILDSTRIPRE
	reXRange         = regexp.MustCompile(safe(`^` + srcGTLT + `\s*` + srcXRangePlain + `$`))
	reTildeTrim      = regexp.MustCompile(safe(`(\s*)` + srcLoneTilde + `\s+`))
	reTilde          = regexp.MustCompile(safe(`^` + srcLoneTilde + srcXRangePlain + `$`))
	reCaretTrim      = regexp.MustCompile(safe(`(\s*)` + srcLoneCaret + `\s+`))
	reCaret          = regexp.MustCompile(safe(`^` + srcLoneCaret + srcXRangePlain + `$`))
	reComparator     = regexp.MustCompile(safe(`^` + srcGTLT + `\s*(` + srcFullPlain + `)$|^$`))
	reComparatorTrim = regexp.MustCompile(safe(`(\s*)` + srcGTLT + `\s*(` + srcLoosePlain + `|` + srcXRangePlain + `)`))
	reHyphenRange    = regexp.MustCompile(safe(`^\s*(` + srcXRangePlain + `)\s+-\s+(` + srcXRangePlain + `)\s*$`))
	reStar           = regexp.MustCompile(safe(`(<|>)?=?\s*\*`))
	reGTE0           = regexp.MustCompile(safe(`^\s*>=\s*0\.0\.0\s*$`))
	reSpaces         = regexp.MustCompile(spell(`\s+`))
	reNumeric        = regexp.MustCompile(`^[0-9]+$`)
)

// jsTrim is String.prototype.trim.
func jsTrim(s string) string {
	return strings.TrimFunc(s, func(r rune) bool {
		switch r {
		case '\t', '\n', '\v', '\f', '\r', ' ', 0xa0, 0x1680, 0x2028, 0x2029, 0x202f, 0x205f, 0x3000, 0xfeff:
			return true
		}
		return r >= 0x2000 && r <= 0x200a
	})
}

// jsNumber is unary `+` on a numeric string.
func jsNumber(s string) float64 {
	f, err := strconv.ParseFloat(s, 64)
	if err != nil && !errors.Is(err, strconv.ErrRange) {
		return math.NaN()
	}
	return f
}

// jsNumberString is Number.prototype.toString for the integers semver forms.
func jsNumberString(f float64) string {
	if f == math.Trunc(f) && math.Abs(f) < 1e21 {
		return strconv.FormatFloat(f, 'f', -1, 64)
	}
	return strconv.FormatFloat(f, 'g', -1, 64)
}

func plusOne(s string) string { return jsNumberString(jsNumber(s) + 1) }

// groups returns a regexp's submatches, "" for groups that did not take part
// (JavaScript `undefined`, which semver treats like "").
func groups(re *regexp.Regexp, s string) ([]string, []int) {
	loc := re.FindStringSubmatchIndex(s)
	if loc == nil {
		return nil, nil
	}
	out := make([]string, len(loc)/2)
	for i := range out {
		if loc[2*i] >= 0 {
			out[i] = s[loc[2*i]:loc[2*i+1]]
		}
	}
	return out, loc
}

// replaceFirst is String.prototype.replace with a non-global regexp and a
// replacer function.
func replaceFirst(re *regexp.Regexp, s string, replace func(m []string) string) string {
	m, loc := groups(re, s)
	if m == nil {
		return s
	}
	return s[:loc[0]] + replace(m) + s[loc[1]:]
}

func isX(id string) bool { return id == "" || strings.ToLower(id) == "x" || id == "*" }

// semverVersion is a parsed strict version (classes/semver.js).
type semverVersion struct {
	major, minor, patch float64
	prerelease          []semverIdentifier
	version             string
}

type semverIdentifier struct {
	numeric bool
	number  float64
	text    string
}

func (id semverIdentifier) String() string {
	if id.numeric {
		return jsNumberString(id.number)
	}
	return id.text
}

func parseSemver(version string) (*semverVersion, error) {
	if len(version) > semverMaxLength {
		return nil, errors.New("version is longer than 256 characters")
	}
	m, _ := groups(reFull, jsTrim(version))
	if m == nil {
		return nil, errors.New("Invalid Version: " + version)
	}
	v := &semverVersion{major: jsNumber(m[1]), minor: jsNumber(m[2]), patch: jsNumber(m[3])}
	if v.major > semverMaxSafeInteger {
		return nil, errors.New("Invalid major version")
	}
	if v.minor > semverMaxSafeInteger {
		return nil, errors.New("Invalid minor version")
	}
	if v.patch > semverMaxSafeInteger {
		return nil, errors.New("Invalid patch version")
	}
	if m[4] != "" {
		for _, id := range strings.Split(m[4], ".") {
			if reNumeric.MatchString(id) {
				if num := jsNumber(id); num >= 0 && num < semverMaxSafeInteger {
					v.prerelease = append(v.prerelease, semverIdentifier{numeric: true, number: num})
					continue
				}
			}
			v.prerelease = append(v.prerelease, semverIdentifier{text: id})
		}
	}
	v.version = jsNumberString(v.major) + "." + jsNumberString(v.minor) + "." + jsNumberString(v.patch)
	if len(v.prerelease) > 0 {
		parts := make([]string, len(v.prerelease))
		for i, id := range v.prerelease {
			parts[i] = id.String()
		}
		v.version += "-" + strings.Join(parts, ".")
	}
	return v, nil
}

func compareIdentifiers(a, b semverIdentifier) int {
	if a.numeric && b.numeric {
		return compareFloat(a.number, b.number)
	}
	as, bs := a.String(), b.String()
	anum, bnum := reNumeric.MatchString(as), reNumeric.MatchString(bs)
	if anum && bnum {
		return compareFloat(jsNumber(as), jsNumber(bs))
	}
	switch {
	case as == bs:
		return 0
	case anum && !bnum:
		return -1
	case bnum && !anum:
		return 1
	case utf16Less(as, bs):
		return -1
	}
	return 1
}

func compareFloat(a, b float64) int {
	switch {
	case a == b:
		return 0
	case a < b:
		return -1
	}
	return 1
}

// utf16Less is JavaScript's `<` on strings (UTF-16 code unit order).
func utf16Less(a, b string) bool {
	ar, br := []rune(a), []rune(b)
	for i := 0; i < len(ar) && i < len(br); i++ {
		if ar[i] == br[i] {
			continue
		}
		return utf16Key(ar[i]) < utf16Key(br[i])
	}
	return len(ar) < len(br)
}

func utf16Key(r rune) rune {
	if r >= 0x10000 {
		return 0xd800 + (r-0x10000)>>10
	}
	return r
}

func (v *semverVersion) compare(other *semverVersion) int {
	if other.version == v.version {
		return 0
	}
	if c := compareFloat(v.major, other.major); c != 0 {
		return c
	}
	if c := compareFloat(v.minor, other.minor); c != 0 {
		return c
	}
	if c := compareFloat(v.patch, other.patch); c != 0 {
		return c
	}
	switch {
	case len(v.prerelease) > 0 && len(other.prerelease) == 0:
		return -1
	case len(v.prerelease) == 0 && len(other.prerelease) > 0:
		return 1
	case len(v.prerelease) == 0 && len(other.prerelease) == 0:
		return 0
	}
	for i := 0; ; i++ {
		switch {
		case i >= len(v.prerelease) && i >= len(other.prerelease):
			return 0
		case i >= len(other.prerelease):
			return 1
		case i >= len(v.prerelease):
			return -1
		}
		a, b := v.prerelease[i], other.prerelease[i]
		if a.numeric == b.numeric && a.String() == b.String() {
			continue
		}
		return compareIdentifiers(a, b)
	}
}

// semverRcompare is `semver.rcompare(a, b)`: compare(b, a).
func semverRcompare(a, b string) (int, error) {
	left, err := parseSemver(b)
	if err != nil {
		return 0, err
	}
	right, err := parseSemver(a)
	if err != nil {
		return 0, err
	}
	return left.compare(right), nil
}

// semverValidRange is `semver.validRange(range)`: the normalized range, or
// ok=false where node-semver returns null.
func semverValidRange(value string) (string, bool) {
	raw := reSpaces.ReplaceAllString(jsTrim(value), " ")
	var sets [][]string
	for _, part := range strings.Split(raw, "||") {
		set, err := parseRangeSet(jsTrim(part))
		if err != nil {
			return "", false
		}
		if len(set) > 0 {
			sets = append(sets, set)
		}
	}
	if len(sets) == 0 {
		return "", false
	}
	if len(sets) > 1 {
		first := sets[0]
		var kept [][]string
		for _, set := range sets {
			if set[0] != "<0.0.0-0" {
				kept = append(kept, set)
			}
		}
		sets = kept
		if len(sets) == 0 {
			sets = [][]string{first}
		} else if len(sets) > 1 {
			for _, set := range sets {
				if len(set) == 1 && set[0] == "" {
					sets = [][]string{set}
					break
				}
			}
		}
	}
	parts := make([]string, len(sets))
	for i, set := range sets {
		trimmed := make([]string, len(set))
		for k, comparator := range set {
			trimmed[k] = jsTrim(comparator)
		}
		parts[i] = strings.Join(trimmed, " ")
	}
	formatted := strings.Join(parts, "||")
	if formatted == "" {
		formatted = "*"
	}
	return formatted, true
}

// parseRangeSet is Range#parseRange; it returns the comparator values.
func parseRangeSet(value string) ([]string, error) {
	value = reBuildStrip.ReplaceAllString(value, "")
	value = replaceFirst(reHyphenRange, value, hyphenReplace)
	value = reComparatorTrim.ReplaceAllString(value, "${1}${2}${3}")
	value = reTildeTrim.ReplaceAllString(value, "${1}~")
	value = reCaretTrim.ReplaceAllString(value, "${1}^")
	pieces := strings.Split(value, " ")
	for i, piece := range pieces {
		pieces[i] = parseComparator(piece)
	}
	list := reSpaces.Split(strings.Join(pieces, " "), -1)
	var order []string
	seen := map[string]bool{}
	for _, item := range list {
		item = reGTE0.ReplaceAllLiteralString(jsTrim(item), "")
		comparator, err := comparatorValue(item)
		if err != nil {
			return nil, err
		}
		if comparator == "<0.0.0-0" {
			return []string{comparator}, nil
		}
		if !seen[comparator] {
			seen[comparator] = true
			order = append(order, comparator)
		}
	}
	if len(order) > 1 && seen[""] {
		order = deleteValue(order, "")
	}
	return order, nil
}

func deleteValue(list []string, value string) []string {
	out := list[:0]
	for _, item := range list {
		if item != value {
			out = append(out, item)
		}
	}
	return out
}

// comparatorValue is `new Comparator(comp).value`.
func comparatorValue(comp string) (string, error) {
	comp = strings.Join(reSpaces.Split(jsTrim(comp), -1), " ")
	m, _ := groups(reComparator, comp)
	if m == nil {
		return "", errors.New("Invalid comparator: " + comp)
	}
	operator := m[1]
	if operator == "=" {
		operator = ""
	}
	if m[2] == "" {
		return "", nil
	}
	version, err := parseSemver(m[2])
	if err != nil {
		return "", err
	}
	return operator + version.version, nil
}

func parseComparator(comp string) string {
	comp = replaceFirst(reBuild, comp, func([]string) string { return "" })
	comp = mapWords(jsTrim(comp), func(c string) string { return replaceFirst(reCaret, c, caretReplace) })
	comp = mapWords(jsTrim(comp), func(c string) string { return replaceFirst(reTilde, c, tildeReplace) })
	comp = mapWords(comp, replaceXRange)
	return replaceFirst(reStar, jsTrim(comp), func([]string) string { return "" })
}

func mapWords(comp string, f func(string) string) string {
	words := reSpaces.Split(comp, -1)
	for i, word := range words {
		words[i] = f(word)
	}
	return strings.Join(words, " ")
}

func tildeReplace(g []string) string {
	M, m, p, pr := g[1], g[2], g[3], g[4]
	switch {
	case isX(M):
		return ""
	case isX(m):
		return ">=" + M + ".0.0 <" + plusOne(M) + ".0.0-0"
	case isX(p):
		return ">=" + M + "." + m + ".0 <" + M + "." + plusOne(m) + ".0-0"
	case pr != "":
		return ">=" + M + "." + m + "." + p + "-" + pr + " <" + M + "." + plusOne(m) + ".0-0"
	}
	return ">=" + M + "." + m + "." + p + " <" + M + "." + plusOne(m) + ".0-0"
}

func caretReplace(g []string) string {
	M, m, p, pr := g[1], g[2], g[3], g[4]
	switch {
	case isX(M):
		return ""
	case isX(m):
		return ">=" + M + ".0.0 <" + plusOne(M) + ".0.0-0"
	case isX(p):
		if M == "0" {
			return ">=" + M + "." + m + ".0 <" + M + "." + plusOne(m) + ".0-0"
		}
		return ">=" + M + "." + m + ".0 <" + plusOne(M) + ".0.0-0"
	case pr != "":
		if M == "0" {
			if m == "0" {
				return ">=" + M + "." + m + "." + p + "-" + pr + " <" + M + "." + m + "." + plusOne(p) + "-0"
			}
			return ">=" + M + "." + m + "." + p + "-" + pr + " <" + M + "." + plusOne(m) + ".0-0"
		}
		return ">=" + M + "." + m + "." + p + "-" + pr + " <" + plusOne(M) + ".0.0-0"
	}
	if M == "0" {
		if m == "0" {
			return ">=" + M + "." + m + "." + p + " <" + M + "." + m + "." + plusOne(p) + "-0"
		}
		return ">=" + M + "." + m + "." + p + " <" + M + "." + plusOne(m) + ".0-0"
	}
	return ">=" + M + "." + m + "." + p + " <" + plusOne(M) + ".0.0-0"
}

func replaceXRange(comp string) string {
	comp = jsTrim(comp)
	return replaceFirst(reXRange, comp, func(g []string) string {
		ret, gtlt, M, m, p := g[0], g[1], g[2], g[3], g[4]
		if (isX(M) && !isX(m)) || (isX(m) && p != "" && !isX(p)) {
			return comp
		}
		xM := isX(M)
		xm := xM || isX(m)
		xp := xm || isX(p)
		anyX := xp
		if gtlt == "=" && anyX {
			gtlt = ""
		}
		pr := ""
		switch {
		case xM:
			if gtlt == ">" || gtlt == "<" {
				ret = "<0.0.0-0"
			} else {
				ret = "*"
			}
		case gtlt != "" && anyX:
			if xm {
				m = "0"
			}
			p = "0"
			if gtlt == ">" {
				gtlt = ">="
				if xm {
					M = plusOne(M)
					m = "0"
					p = "0"
				} else {
					m = plusOne(m)
					p = "0"
				}
			} else if gtlt == "<=" {
				gtlt = "<"
				if xm {
					M = plusOne(M)
				} else {
					m = plusOne(m)
				}
			}
			if gtlt == "<" {
				pr = "-0"
			}
			ret = gtlt + M + "." + m + "." + p + pr
		case xm:
			ret = ">=" + M + ".0.0" + pr + " <" + plusOne(M) + ".0.0-0"
		case xp:
			ret = ">=" + M + "." + m + ".0" + pr + " <" + M + "." + plusOne(m) + ".0-0"
		}
		return ret
	})
}

func hyphenReplace(g []string) string {
	from, fM, fm, fp, fpr := g[1], g[2], g[3], g[4], g[5]
	to, tM, tm, tp, tpr := g[7], g[8], g[9], g[10], g[11]
	switch {
	case isX(fM):
		from = ""
	case isX(fm):
		from = ">=" + fM + ".0.0"
	case isX(fp):
		from = ">=" + fM + "." + fm + ".0"
	case fpr != "":
		from = ">=" + from
	default:
		from = ">=" + from
	}
	switch {
	case isX(tM):
		to = ""
	case isX(tm):
		to = "<" + plusOne(tM) + ".0.0-0"
	case isX(tp):
		to = "<" + tM + "." + plusOne(tm) + ".0-0"
	case tpr != "":
		to = "<=" + tM + "." + tm + "." + tp + "-" + tpr
	default:
		to = "<=" + to
	}
	return jsTrim(from + " " + to)
}
