// Port of DSH packages/test-support/session-snapshot/src/normalize.ts.
//
// The DSH normalizers are "JSON.parse → mutate → JSON.stringify" pipelines: the
// output bytes include JavaScript's own-key order, number formatting, string
// escaping, and the fact that a mutated member keeps its original position.
// Go maps cannot express that, so this port runs on the lossless JSON value
// model in packages/session/session-format (`Value`, `Object`, `ParseJSON`,
// `Stringify`), which is the repository's existing ordered-JSON capability
// (see its PARITY.md, "JSON value model"). No second ordered-JSON layer is
// introduced here.

package sessionsnapshot

import (
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"

	session "github.com/zeokeel/zeokeel/packages/core/session"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
	llmreplay "github.com/zeokeel/zeokeel/packages/test-support/llm-replay"
)

// Normalization tokens written into expected fixtures.
const (
	TokenSessionID           = "{{sessionId}}"
	TokenMessageID           = "{{messageId}}"
	TokenUsedTokens          = "{{usedTokens}}"
	TokenCwd                 = "{{cwd}}"
	TokenSystem              = "{{system}}"
	TokenTools               = "{{tools}}"
	TokenEventTime           = "{{eventTime}}"
	TokenEventOmittedBytes   = "{{eventOmittedBytes}}"
	TokenSourceSessionFormat = "{{sourceSessionFormatVersion}}"
)

// CwdPathMode selects how cwd-rooted path separators are represented after the
// cwd is tokenized.
type CwdPathMode string

// CwdPathMode values.
const (
	// CwdPathModeCanonical writes `/` for shared goldens.
	CwdPathModeCanonical CwdPathMode = "canonical"
	// CwdPathModeNative preserves captured separators for a platform golden.
	CwdPathModeNative CwdPathMode = "native"
)

// Identity modes.
const (
	// IdentityModeLegacy redacts typed ids and arbitrary UUID-like prose.
	IdentityModeLegacy = "legacy"
	// IdentityModePreserve keeps already-redacted typed ids unchanged.
	IdentityModePreserve = "preserve"
)

// NormalizeContext holds the run's volatile values.
type NormalizeContext struct {
	// SessionIDs are the session ids the run issued (`{{sessionId}}`).
	SessionIDs []string
	// Cwd is the generated cwd (`{{cwd}}`).
	Cwd string
	// CwdAliases are other filesystem spellings of the same cwd.
	CwdAliases []string
}

// NormalizeOptions are the controls shared by stdout and session-log
// normalization.
type NormalizeOptions struct {
	// CwdPathMode defaults to canonical.
	CwdPathMode CwdPathMode
	// IdentityMode defaults to legacy.
	IdentityMode string
}

// SessionSnapshotComparisonOptions are the comparison controls for complete
// primary and child Session logs.
type SessionSnapshotComparisonOptions struct {
	// CwdPathMode defaults to canonical.
	CwdPathMode CwdPathMode
	// NativeWriterOutput marks captured native writer output rather than
	// source-versus-migrated-artifact comparisons.
	NativeWriterOutput bool
}

func (options NormalizeOptions) cwdPathMode() CwdPathMode {
	if options.CwdPathMode == "" {
		return CwdPathModeCanonical
	}
	return options.CwdPathMode
}

func (options NormalizeOptions) identityMode() string {
	if options.IdentityMode == "" {
		return IdentityModeLegacy
	}
	return options.IdentityMode
}

var packedChunkRowTypes = map[string]bool{
	"text-chunks": true, "reasoning-chunks": true, "tool-call-chunks": true,
}

func isPackedFixtureRow(record *sf.Object) bool {
	kind, ok := sf.AsString(record.At("type"))
	return ok && packedChunkRowTypes[kind]
}

// omitFixtureEnvelope deletes the persistence-only envelope members.
func omitFixtureEnvelope(record *sf.Object) {
	record.Delete("seq")
	record.Delete("time")
	record.Delete("seq0")
	record.Delete("time0")
}

// jsSpaceClass is JavaScript's `\s` (WhiteSpace + LineTerminator). Go's `\s`
// is ASCII-only, so the class is spelled out wherever DSH's regexes use `\s`.
const jsSpaceClass = `\t\n\x0b\f\r \x{00a0}\x{1680}\x{2000}-\x{200a}\x{2028}\x{2029}\x{202f}\x{205f}\x{3000}\x{feff}`

var (
	// cwdRootedPathRe is `/\{\{cwd\}\}(?:[\\/][^\s<>"'`]+)+/g`.
	cwdRootedPathRe              = regexp.MustCompile(`\{\{cwd\}\}(?:[\\/][^` + jsSpaceClass + "<>\"'\x60]+)+")
	pathTagRe                    = regexp.MustCompile(`(<path>)([^<]*)(</path>)`)
	additionalInstructionsPathRe = regexp.MustCompile(`(Additional instructions from: )([^\r\n]+)`)
	// embeddedEventTimeRe is `^(  "time": )\d+(?=,\r?$)` with the lookahead
	// turned into a captured terminator.
	embeddedEventTimeRe     = regexp.MustCompile(`(?m)^(  "time": )\d+(,\r?$)`)
	eventReadOmittedBytesRe = regexp.MustCompile(`(\r?\n\r?\n\(Omitted )\d+( bytes\.)`)
	eventReadTargetRegionRe = regexp.MustCompile(`(?m)^Session [^\r\n]+ — [^\r\n]+\r?\nTarget event seq \d+:\r?\n` + "```json\r?\n" + `\{\r?\n[\s\S]*?(?:\r?\n` + "```" + `(?:\r?\n|$)|\r?\n\r?\n\(Omitted )`)
	uuidRe                  = regexp.MustCompile(`(?i)[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`)
	shortJobIDRe            = regexp.MustCompile(`(?i)-[0-9a-f]{16}$`)
	reservedJobTokenRe      = regexp.MustCompile(`\{\{id:[1-9]\d*\}\}`)
	// localSpillPathRe and snapshotSpillPathRe replace DSH's lookahead with a
	// captured terminator.
	localSpillPathRe    = regexp.MustCompile(`\{\{cwd\}\}[\\/]+\.spill[\\/]+session-[0-9a-f]{12}[\\/]+[0-9a-f]{12}-([A-Za-z0-9._~-]+?)(\. Use read with offset/limit|[` + jsSpaceClass + `)"]|\\+"|$)`)
	snapshotSpillPathRe = regexp.MustCompile(`(?:[A-Za-z]:)?[\\/]+(?:tmp|t)[\\/]+(?:dsh-acp-snap-[0-9a-f]{9}|dsh-acp-snapshot-spill)[\\/]+session-[0-9a-f]{12}[\\/]+[0-9a-f]{12}-([A-Za-z0-9._~-]+?)(\. Use read with offset/limit|[` + jsSpaceClass + `)"]|\\+"|$)`)
	fileURIPathPrefixRe = regexp.MustCompile(`(?i)(?:^|[^a-z0-9+.-])file:///?$`)
	pathTextBoundaryRe  = regexp.MustCompile(`[` + jsSpaceClass + `<>'"` + "\x60" + `()\[\]{},;:!?=]`)
	absoluteCwdBase     = `((?:[A-Za-z]:)?[\\/](?:[^\\/` + jsSpaceClass + `<>\"]+[\\/])*`
	absoluteCwdTail     = `)($|[\\/` + jsSpaceClass + `<>'"()\[\]{},;:!?=])`
)

// extractSnapshotSpillPaths extracts every snapshot-mode spill path keyed by
// spill filename; the last match wins per name.
func extractSnapshotSpillPaths(content string) map[string]string {
	result := map[string]string{}
	for _, match := range snapshotSpillPathRe.FindAllStringSubmatch(content, -1) {
		// DSH's lookahead leaves the terminator out of the match; the pattern
		// here captures it, so the matched path stops before it.
		path := match[0][:len(match[0])-len(match[2])]
		result[match[1]] = path
	}
	return result
}

// ExtractSnapshotSpillPaths returns every snapshot-mode spill path keyed by
// spill filename (DSH extractSnapshotSpillPaths).
func ExtractSnapshotSpillPaths(content string) map[string]string {
	return extractSnapshotSpillPaths(content)
}

// canonicalizeEmbeddedPaths converts separators only inside generated
// path-bearing text markers.
func canonicalizeEmbeddedPaths(value string) string {
	out := replaceAllSubmatches(value, pathTagRe, func(groups []string) string {
		return groups[1] + strings.ReplaceAll(groups[2], `\`, "/") + groups[3]
	})
	return replaceAllSubmatches(out, additionalInstructionsPathRe, func(groups []string) string {
		return groups[1] + strings.ReplaceAll(groups[2], `\`, "/")
	})
}

// replaceAllSubmatches rewrites every match with the replacement built from its
// groups (the whole match is groups[0]).
func replaceAllSubmatches(value string, re *regexp.Regexp, build func(groups []string) string) string {
	indexes := re.FindAllStringSubmatchIndex(value, -1)
	if len(indexes) == 0 {
		return value
	}
	var out strings.Builder
	cursor := 0
	for _, index := range indexes {
		groups := make([]string, len(index)/2)
		for i := range groups {
			if index[2*i] >= 0 {
				groups[i] = value[index[2*i]:index[2*i+1]]
			}
		}
		out.WriteString(value[cursor:index[0]])
		out.WriteString(build(groups))
		cursor = index[1]
	}
	out.WriteString(value[cursor:])
	return out.String()
}

// cwdSpellings returns every known spelling of the generated cwd, most
// specific first.
func cwdSpellings(ctx NormalizeContext) []string {
	spellings := make([]string, 0, len(ctx.CwdAliases)+1)
	seen := map[string]bool{}
	for _, spelling := range append([]string{ctx.Cwd}, ctx.CwdAliases...) {
		if spelling == "" || seen[spelling] {
			continue
		}
		seen[spelling] = true
		spellings = append(spellings, spelling)
	}
	macAliases := make([]string, 0, len(spellings))
	for _, spelling := range spellings {
		if strings.HasPrefix(spelling, "/") && !strings.HasPrefix(spelling, "/private/") {
			macAliases = append(macAliases, "/private"+spelling)
		}
	}
	all := make([]string, 0, len(spellings)+len(macAliases))
	all = append(all, spellings...)
	for _, alias := range macAliases {
		if !seen[alias] {
			seen[alias] = true
			all = append(all, alias)
		}
	}
	sort.SliceStable(all, func(i, j int) bool { return len(all[i]) > len(all[j]) })
	return all
}

// isCwdMatch reports whether an embedded cwd match starts and ends at a
// path/text boundary.
func isCwdMatch(value string, start, length int) bool {
	startsAtBoundary := true
	if start > 0 {
		before, _ := utf8.DecodeLastRuneInString(value[:start])
		startsAtBoundary = boundaryRune(before) || fileURIPathPrefixRe.MatchString(value[:start])
	}
	if !startsAtBoundary {
		return false
	}
	end := start + length
	if end >= len(value) {
		return true
	}
	after, width := utf8.DecodeRuneInString(value[end:])
	if after == '/' || after == '\\' || boundaryRune(after) {
		return true
	}
	if after != '.' {
		return false
	}
	next := end + width
	if next >= len(value) {
		return true
	}
	afterPunctuation, _ := utf8.DecodeRuneInString(value[next:])
	return boundaryRune(afterPunctuation)
}

// boundaryRune reports whether r is in PATH_TEXT_BOUNDARY_RE.
func boundaryRune(r rune) bool {
	return pathTextBoundaryRe.MatchString(string(r))
}

// replaceCwdSpelling replaces one cwd spelling without matching a longer path
// segment that merely shares its prefix.
func replaceCwdSpelling(value, spelling, replacement string) string {
	if spelling == "" {
		return value
	}
	var out strings.Builder
	cursor := 0
	for cursor < len(value) {
		match := strings.Index(value[cursor:], spelling)
		if match < 0 {
			out.WriteString(value[cursor:])
			return out.String()
		}
		match += cursor
		end := match + len(spelling)
		if isCwdMatch(value, match, len(spelling)) {
			out.WriteString(value[cursor:match])
			out.WriteString(replacement)
		} else {
			out.WriteString(value[cursor:end])
		}
		cursor = end
	}
	return out.String()
}

// replaceCwd replaces every known cwd spelling with one stable token.
func replaceCwd(value string, ctx NormalizeContext) string {
	out := value
	for _, spelling := range cwdSpellings(ctx) {
		out = replaceCwdSpelling(out, spelling, TokenCwd)
	}
	return out
}

// scrubString replaces cwd, session ids, and any stray UUID with stable tokens.
func scrubString(value string, ctx NormalizeContext, cwdPathMode CwdPathMode, identityMode string) string {
	out := replaceCwd(value, ctx)
	// Filesystem APIs can report one directory with several spellings. Replace
	// every known spelling longest-first (cwdSpellings) so a shorter alias
	// cannot corrupt a longer one before it is tokenized; macOS additionally
	// symlinks /tmp → /private/tmp, so collapse a residual prefixed token.
	out = strings.ReplaceAll(out, "/private"+TokenCwd, TokenCwd)
	if cwdPathMode == CwdPathModeCanonical {
		// Restrict separator conversion to paths rooted at the cwd token. A
		// global backslash rewrite would corrupt regexes, commands, and
		// model-authored text.
		out = cwdRootedPathRe.ReplaceAllStringFunc(out, func(path string) string {
			return strings.ReplaceAll(path, `\`, "/")
		})
		out = canonicalizeEmbeddedPaths(out)
	}
	out = replaceAllSubmatches(out, localSpillPathRe, func(groups []string) string {
		return "{{spillLocator:" + groups[1] + "}}" + groups[2]
	})
	out = replaceAllSubmatches(out, snapshotSpillPathRe, func(groups []string) string {
		return "{{spillLocator:" + groups[1] + "}}" + groups[2]
	})
	// Exact event-read results render the target as pretty JSON inside a
	// distinctive envelope. Restrict time scrubbing to that fenced target so
	// neighbor, model, bash, and unrelated tool text remains regression-visible.
	if eventReadTargetRegionRe.MatchString(out) {
		out = eventReadTargetRegionRe.ReplaceAllStringFunc(out, func(target string) string {
			return embeddedEventTimeRe.ReplaceAllString(target, "${1}"+TokenEventTime+"${2}")
		})
		out = eventReadOmittedBytesRe.ReplaceAllString(out, "${1}"+TokenEventOmittedBytes+"${2}")
	}
	if identityMode == IdentityModeLegacy {
		for _, id := range ctx.SessionIDs {
			if id == "" {
				continue
			}
			out = strings.ReplaceAll(out, id, TokenSessionID)
		}
		out = uuidRe.ReplaceAllString(out, TokenSessionID)
	}
	return out
}

// scrubValue recursively scrubs a parsed JSON value (strings replaced,
// structure kept).
func scrubValue(value sf.Value, ctx NormalizeContext, cwdPathMode CwdPathMode, identityMode, key string) sf.Value {
	switch typed := value.(type) {
	case string:
		if identityMode == IdentityModeLegacy && key == "messageId" {
			return TokenMessageID
		}
		scrubbed := scrubString(typed, ctx, cwdPathMode, identityMode)
		if cwdPathMode == CwdPathModeCanonical && key == "path" {
			return strings.ReplaceAll(scrubbed, `\`, "/")
		}
		return scrubbed
	case []sf.Value:
		out := make([]sf.Value, len(typed))
		for i, item := range typed {
			out[i] = scrubValue(item, ctx, cwdPathMode, identityMode, "")
		}
		return out
	case *sf.Object:
		out := sf.NewObject()
		typed.Range(func(memberKey string, member sf.Value) bool {
			out.Set(memberKey, scrubValue(member, ctx, cwdPathMode, identityMode, memberKey))
			return true
		})
		if update, ok := sf.AsString(typed.At("sessionUpdate")); ok && update == "usage_update" {
			if _, isNumber := sf.AsNumber(typed.At("used")); isNumber {
				out.Set("used", TokenUsedTokens)
			}
		}
		return out
	}
	return value
}

// tokenizeFixtureString replaces any absolute spelling whose final segment is
// the generated cwd basename.
func tokenizeFixtureString(value string, ctx NormalizeContext, basename string) string {
	exact := replaceCwd(value, ctx)
	absoluteCwd := regexp.MustCompile(absoluteCwdBase + regexp.QuoteMeta(basename) + absoluteCwdTail)
	out := absoluteCwd.ReplaceAllString(exact, TokenCwd+"${2}")
	return strings.ReplaceAll(out, "/private"+TokenCwd, TokenCwd)
}

// tokenizeFixtureValue recursively replaces generated-cwd spellings.
func tokenizeFixtureValue(value sf.Value, ctx NormalizeContext, basename string) sf.Value {
	switch typed := value.(type) {
	case string:
		return tokenizeFixtureString(typed, ctx, basename)
	case []sf.Value:
		out := make([]sf.Value, len(typed))
		for i, item := range typed {
			out[i] = tokenizeFixtureValue(item, ctx, basename)
		}
		return out
	case *sf.Object:
		out := sf.NewObject()
		typed.Range(func(key string, member sf.Value) bool {
			out.Set(key, tokenizeFixtureValue(member, ctx, basename))
			return true
		})
		return out
	}
	return value
}

// TokenizeSessionFixtureCwd stores one generated workspace as `{{cwd}}` while
// retaining every other session value. A nil workspaceCwd uses the header cwd.
func TokenizeSessionFixtureCwd(rawLog string, workspaceCwd *string) (string, error) {
	lines := splitKeepingCarriageReturns(rawLog)
	firstLine := ""
	found := false
	for _, line := range lines {
		if jsTrim(line) != "" {
			firstLine, found = line, true
			break
		}
	}
	cwd := ""
	if workspaceCwd != nil {
		cwd = *workspaceCwd
	} else if found {
		header, err := parseJSONObject(firstLine)
		if err != nil {
			return "", fmt.Errorf("acp-snapshot: session header is not a JSON object")
		}
		if text, ok := sf.AsString(header.At("cwd")); ok {
			cwd = text
		}
	}
	basename := cwd
	if index := strings.LastIndexAny(basename, `/\`); index >= 0 {
		basename = basename[index+1:]
	}
	if basename == "" {
		return "", errors.New("acp-snapshot: cannot tokenize a cwd without a basename")
	}
	ctx := NormalizeContext{Cwd: cwd}
	out := make([]string, len(lines))
	for i, line := range lines {
		if jsTrim(line) == "" {
			out[i] = line
			continue
		}
		parsed, err := sf.ParseJSON([]byte(line))
		if err != nil {
			return "", err
		}
		out[i] = sf.Stringify(tokenizeFixtureValue(parsed, ctx, basename))
	}
	return strings.Join(out, "\n"), nil
}

// NormalizeStdout normalizes a raw stdout transcript (newline-delimited
// JSON-RPC frames) whose `id` values are rewritten to a per-transcript
// sequence, one compact frame per line.
func NormalizeStdout(rawStdout string, ctx NormalizeContext, options NormalizeOptions) (string, error) {
	cwdPathMode := options.cwdPathMode()
	identityMode := options.identityMode()
	idSeq := map[string]float64{}
	stableID := func(id sf.Value) float64 {
		key := sf.Stringify(id)
		if n, ok := idSeq[key]; ok {
			return n
		}
		n := float64(len(idSeq) + 1)
		idSeq[key] = n
		return n
	}
	frames := make([]string, 0)
	for _, line := range splitKeepingCarriageReturns(rawStdout) {
		if jsTrim(line) == "" {
			continue
		}
		frame, err := parseJSONObject(line)
		if err != nil {
			return "", err
		}
		if id, ok := frame.Get("id"); ok && id != nil {
			frame.Set("id", stableID(id))
		}
		scrubbed, _ := scrubValue(frame, ctx, cwdPathMode, identityMode, "").(*sf.Object)
		frames = append(frames, sf.Stringify(scrubbed))
	}
	// JSON.stringify per frame, joined with newlines and terminated by one
	// (DSH emits "\n" even for an empty transcript).
	return strings.Join(frames, "\n") + "\n", nil
}

// NormalizeSessionLog normalizes a session JSONL log into a stable expected
// output: volatile header fields, clocks, and strings are zeroed/tokenized and
// the result stays JSONL with one compact record per line.
func NormalizeSessionLog(rawLog string, ctx NormalizeContext, options NormalizeOptions) (string, error) {
	cwdPathMode := options.cwdPathMode()
	identityMode := options.identityMode()
	parsed := make([]*sf.Object, 0)
	for _, line := range splitKeepingCarriageReturns(rawLog) {
		if jsTrim(line) == "" {
			continue
		}
		record, err := parseJSONObject(line)
		if err != nil {
			return "", err
		}
		parsed = append(parsed, record)
	}
	jobTokens := map[string]string{}
	jobTokenOrder := make([]string, 0)
	reservedTokens := map[string]bool{}
	for _, token := range reservedJobTokenRe.FindAllString(rawLog, -1) {
		reservedTokens[token] = true
	}
	nextJobToken := 1
	if identityMode == IdentityModeLegacy {
		for _, record := range parsed {
			kind, _ := sf.AsString(record.At("type"))
			if kind != "job/registered" && kind != "job/settled" {
				continue
			}
			data, ok := sf.AsObject(record.At("data"))
			if !ok {
				continue
			}
			id, ok := sf.AsString(data.At("jobId"))
			if !ok || (!uuidRe.MatchString(id) && !shortJobIDRe.MatchString(id)) {
				continue
			}
			if _, seen := jobTokens[id]; seen {
				continue
			}
			var token string
			for {
				token = fmt.Sprintf("{{id:%d}}", nextJobToken)
				nextJobToken++
				if !reservedTokens[token] {
					break
				}
			}
			jobTokens[id] = token
			jobTokenOrder = append(jobTokenOrder, id)
		}
	}
	var replaceJobs func(value sf.Value) sf.Value
	replaceJobs = func(value sf.Value) sf.Value {
		switch typed := value.(type) {
		case string:
			out := typed
			for _, id := range jobTokenOrder {
				out = strings.ReplaceAll(out, id, jobTokens[id])
			}
			return out
		case []sf.Value:
			out := make([]sf.Value, len(typed))
			for i, item := range typed {
				out[i] = replaceJobs(item)
			}
			return out
		case *sf.Object:
			out := sf.NewObject()
			typed.Range(func(key string, member sf.Value) bool {
				out.Set(key, replaceJobs(member))
				return true
			})
			return out
		}
		return value
	}
	records := make([]*sf.Object, 0, len(parsed))
	for _, raw := range parsed {
		record := raw
		if len(jobTokens) > 0 {
			record, _ = replaceJobs(raw).(*sf.Object)
		}
		if kind, _ := sf.AsString(record.At("type")); kind == "session" {
			if record.Has("createdAt") {
				record.Set("createdAt", 0.0)
			}
		} else if isPackedFixtureRow(record) {
			if record.Has("time0") {
				record.Set("time0", 0.0)
			}
			if data, ok := sf.AsObject(record.At("data")); ok {
				if gaps, ok := data.At("dt").([]sf.Value); ok {
					zeroed := make([]sf.Value, len(gaps))
					for i := range zeroed {
						zeroed[i] = 0.0
					}
					data.Set("dt", zeroed)
				}
			}
		} else if record.Has("time") {
			record.Set("time", 0.0)
		}
		if kind, _ := sf.AsString(record.At("type")); kind == "assistant/message" || kind == "assistant/attempt" {
			if data, ok := sf.AsObject(record.At("data")); ok {
				if stream, ok := data.At("stream").([]sf.Value); ok {
					for _, member := range stream {
						timed, ok := sf.AsObject(member)
						if !ok {
							continue
						}
						if _, isNumber := sf.AsNumber(timed.At("time")); isNumber {
							timed.Set("time", 0.0)
						}
						if _, isNumber := sf.AsNumber(timed.At("time0")); isNumber {
							timed.Set("time0", 0.0)
						}
						if gaps, ok := timed.At("dt").([]sf.Value); ok {
							zeroed := make([]sf.Value, len(gaps))
							for i := range zeroed {
								zeroed[i] = 0.0
							}
							timed.Set("dt", zeroed)
						}
					}
				}
			}
		}
		if kind, _ := sf.AsString(record.At("type")); kind == "hook/result" {
			if data, ok := sf.AsObject(record.At("data")); ok && data.Has("durationMs") {
				data.Set("durationMs", 0.0)
			}
		}
		normalizeFeedbackClocks(record)
		normalizeTimelineClocks(record)
		if kind, _ := sf.AsString(record.At("type")); kind == "job/registered" || kind == "job/settled" {
			if data, ok := sf.AsObject(record.At("data")); ok {
				if data.Has("startedAt") {
					data.Set("startedAt", 0.0)
				}
				if data.Has("finishedAt") {
					data.Set("finishedAt", 0.0)
				}
			}
		}
		if kind, _ := sf.AsString(record.At("type")); kind == "goal/change" {
			if data, ok := sf.AsObject(record.At("data")); ok {
				if data.Has("createdAt") {
					data.Set("createdAt", 0.0)
				}
				if data.Has("updatedAt") {
					data.Set("updatedAt", 0.0)
				}
			}
		}
		if kind, _ := sf.AsString(record.At("type")); kind == "subagent/catalog" {
			if data, ok := sf.AsObject(record.At("data")); ok && data.Has("childCreatedAt") {
				data.Set("childCreatedAt", 0.0)
			}
		}
		if record.Has("sourceEventSeqs") {
			decoded, err := session.DecodeSeqRanges(record.At("sourceEventSeqs"), session.MaxSafeInteger)
			if err != nil {
				return "", err
			}
			seqs := make([]sf.Value, len(decoded))
			for i, seq := range decoded {
				seqs[i] = float64(seq)
			}
			record.Set("sourceEventSeqs", seqs)
		}
		scrubbed, _ := scrubValue(record, ctx, cwdPathMode, identityMode, "").(*sf.Object)
		records = append(records, scrubbed)
	}
	lines := make([]string, len(records))
	for i, record := range records {
		lines[i] = sf.Stringify(record)
	}
	return strings.Join(lines, "\n") + "\n", nil
}

// normalizeFeedbackClocks normalizes service-owned feedback clocks without
// touching user-authored payloads.
func normalizeFeedbackClocks(record *sf.Object) {
	kind, _ := sf.AsString(record.At("type"))
	if kind != "feedback/message-put" {
		return
	}
	data, ok := sf.AsObject(record.At("data"))
	if !ok {
		return
	}
	item, ok := sf.AsObject(data.At("item"))
	if !ok {
		return
	}
	if item.Has("createdAt") {
		item.Set("createdAt", 0.0)
	}
	if item.Has("updatedAt") {
		item.Set("updatedAt", 0.0)
	}
}

// normalizeTimelineClocks normalizes only Timeline-owned task clocks and their
// card receipts.
func normalizeTimelineClocks(record *sf.Object) {
	data, ok := sf.AsObject(record.At("data"))
	if !ok {
		return
	}
	zero := func(value sf.Value, keys ...string) {
		fields, ok := sf.AsObject(value)
		if !ok {
			return
		}
		for _, key := range keys {
			if _, isNumber := sf.AsNumber(fields.At(key)); isNumber {
				fields.Set(key, 0.0)
			}
		}
	}
	kind, _ := sf.AsString(record.At("type"))
	switch kind {
	case "plugin:timeline/tree":
		tree, _ := sf.AsObject(data.At("tree"))
		if tree != nil {
			zero(tree, "createdAt", "lastTaskUpdate")
			if tasks, ok := tree.At("tasks").([]sf.Value); ok {
				for _, task := range tasks {
					zero(task, "createdAt", "updatedAt")
				}
			}
		}
		zero(data.At("receipt"), "at", "previousAt")
	case "tool/result":
		meta, ok := sf.AsObject(data.At("meta"))
		if !ok {
			return
		}
		zero(meta.At("timeline"), "at", "previousAt")
	}
}

// scrubSystemPrompt tokenizes system text while retaining whitespace
// separators and source attribution.
func scrubSystemPrompt(data *sf.Object) bool {
	message, ok := sf.AsObject(data.At("message"))
	if !ok {
		return false
	}
	blocks, ok := message.At("content").([]sf.Value)
	if !ok {
		return false
	}
	changed := false
	for _, block := range blocks {
		fields, ok := sf.AsObject(block)
		if !ok {
			continue
		}
		text, ok := sf.AsString(fields.At("text"))
		if !ok {
			continue
		}
		trimmed := jsTrim(text)
		if trimmed == "" {
			continue
		}
		start := strings.Index(text, trimmed)
		if start < 0 {
			continue
		}
		fields.Set("text", text[:start]+TokenSystem+text[start+len(trimmed):])
		changed = true
	}
	return changed
}

// modelRequestScrubOptions selects the model-request payloads a scrubber
// replaces.
type modelRequestScrubOptions struct {
	system bool
	tools  bool
}

// scrubModelRequestContent transforms the selected model-request payloads;
// lines without content to scrub pass through byte-for-byte.
func scrubModelRequestContent(rawLog string, options modelRequestScrubOptions) (string, error) {
	lines := splitKeepingCarriageReturns(rawLog)
	records := make([]*sf.Object, len(lines))
	for i, line := range lines {
		if jsTrim(line) == "" {
			continue
		}
		record, err := parseJSONObject(line)
		if err != nil {
			return "", err
		}
		records[i] = record
	}
	retainToolNames := false
	for _, record := range records {
		if record == nil {
			continue
		}
		if kind, _ := sf.AsString(record.At("type")); kind == "developer/message" {
			retainToolNames = true
			break
		}
	}
	out := make([]string, len(lines))
	for index, line := range lines {
		record := records[index]
		if record == nil {
			out[index] = line
			continue
		}
		data, ok := sf.AsObject(record.At("data"))
		if !ok {
			out[index] = line
			continue
		}
		kind, _ := sf.AsString(record.At("type"))
		if options.system && kind == "system/message" {
			if scrubSystemPrompt(data) {
				out[index] = sf.Stringify(record)
			} else {
				out[index] = line
			}
			continue
		}
		if options.tools && kind == "request/header" {
			header, ok := sf.AsObject(data.At("header"))
			if !ok || !header.Has("tools") {
				out[index] = line
				continue
			}
			if tools, isArray := header.At("tools").([]sf.Value); retainToolNames && isArray {
				names := make([]sf.Value, 0, len(tools))
				for _, tool := range tools {
					if name, ok := sf.AsString(tool); ok {
						names = append(names, name)
						continue
					}
					if fields, ok := sf.AsObject(tool); ok {
						names = append(names, fields.At("name"))
						continue
					}
					names = append(names, nil)
				}
				header.Set("tools", names)
			} else {
				header.Set("tools", TokenTools)
			}
			out[index] = sf.Stringify(record)
			continue
		}
		out[index] = line
	}
	return strings.Join(out, "\n"), nil
}

// ScrubSystemPrompts replaces system text with `{{system}}`.
func ScrubSystemPrompts(rawLog string) (string, error) {
	return scrubModelRequestContent(rawLog, modelRequestScrubOptions{system: true})
}

// ScrubToolSchemas replaces tool schemas with `{{tools}}`.
func ScrubToolSchemas(rawLog string) (string, error) {
	return scrubModelRequestContent(rawLog, modelRequestScrubOptions{tools: true})
}

// ScrubModelRequestBulk replaces all bulky model-request content.
func ScrubModelRequestBulk(rawLog string) (string, error) {
	return scrubModelRequestContent(rawLog, modelRequestScrubOptions{system: true, tools: true})
}

// ScrubSessionSnapshot projects a persisted session log while tokenizing prompt
// text and schema bulk.
func ScrubSessionSnapshot(rawLog string) (string, error) {
	scrubbed, err := scrubModelRequestContent(rawLog, modelRequestScrubOptions{system: true, tools: true})
	if err != nil {
		return "", err
	}
	lines := splitKeepingCarriageReturns(scrubbed)
	recordIndex := 0
	out := make([]string, len(lines))
	for index, line := range lines {
		if jsTrim(line) == "" {
			out[index] = line
			continue
		}
		record, err := parseJSONObject(line)
		if err != nil {
			return "", err
		}
		if recordIndex == 0 {
			if kind, _ := sf.AsString(record.At("type")); kind != "session" {
				return "", errors.New("session snapshot must start with a session header")
			}
			recordIndex++
			out[index] = line
			continue
		}
		recordIndex++
		omitFixtureEnvelope(record)
		if record.Has("sourceEventSeqs") {
			decoded, err := session.DecodeSeqRanges(record.At("sourceEventSeqs"), session.MaxSafeInteger)
			if err != nil {
				return "", err
			}
			seqs := make([]sf.Value, len(decoded))
			for i, seq := range decoded {
				seqs[i] = float64(seq)
			}
			record.Set("sourceEventSeqs", seqs)
		}
		normalizeFeedbackClocks(record)
		normalizeTimelineClocks(record)
		out[index] = sf.Stringify(record)
	}
	return strings.Join(out, "\n"), nil
}

// projectSessionSnapshot canonicalizes projected v3 body records. Compact
// streams are nested event data, so persistence flush boundaries cannot change
// the row layout.
func projectSessionSnapshot(rawLog string) (string, error) {
	lines := nonEmptyLines(rawLog)
	if len(lines) == 0 {
		return "", errors.New("session snapshot must start with a session header")
	}
	header := lines[0]
	body := make([]string, 0, len(lines)-1)
	for _, line := range lines[1:] {
		record, err := parseJSONObject(line)
		if err != nil {
			return "", err
		}
		omitFixtureEnvelope(record)
		body = append(body, sf.Stringify(record))
	}
	return strings.Join(append([]string{header}, body...), "\n") + "\n", nil
}

// NormalizeSessionSnapshot normalizes and projects persisted session JSONL for
// a committed fixture: ordinary log normalization plus request-header scrubbing
// and persistence-envelope projection.
func NormalizeSessionSnapshot(rawLog string, ctx NormalizeContext, options NormalizeOptions) (string, error) {
	normalized, err := NormalizeSessionLog(rawLog, ctx, options)
	if err != nil {
		return "", err
	}
	scrubbed, err := ScrubSessionSnapshot(normalized)
	if err != nil {
		return "", err
	}
	return projectSessionSnapshot(scrubbed)
}

// NormalizeSessionSnapshots normalizes one scenario's primary and child logs
// with shared typed identity redaction.
func NormalizeSessionSnapshots(rawLogs []string, ctx NormalizeContext, options SessionSnapshotComparisonOptions) ([]string, error) {
	normalizeOptions := NormalizeOptions{CwdPathMode: options.CwdPathMode, IdentityMode: IdentityModePreserve}
	comparable := make([]string, len(rawLogs))
	for i, log := range rawLogs {
		hasVersion, err := hasSessionFormatVersion(log)
		if err != nil {
			return nil, err
		}
		if !hasVersion {
			comparable[i], err = NormalizeSessionFormatMetadata(log, nil)
			if err != nil {
				return nil, err
			}
			continue
		}
		current, err := llmreplay.PrepareSessionSnapshotFixtureForComparison(log)
		if err != nil {
			return nil, err
		}
		var sourceVersion *int
		if options.NativeWriterOutput {
			version, err := SessionHeaderVersion(log, "source Session snapshot")
			if err != nil {
				return nil, err
			}
			sourceVersion = &version
		}
		comparable[i], err = NormalizeSessionFormatMetadata(current, sourceVersion)
		if err != nil {
			return nil, err
		}
	}
	redacted := RedactSessionSnapshotIDs(comparable)
	preserveContext := NormalizeContext{Cwd: ctx.Cwd, CwdAliases: ctx.CwdAliases}
	out := make([]string, len(redacted))
	for i, log := range redacted {
		normalized, err := NormalizeSessionLog(log, preserveContext, normalizeOptions)
		if err != nil {
			return nil, err
		}
		scrubbed, err := ScrubSessionSnapshot(normalized)
		if err != nil {
			return nil, err
		}
		out[i], err = projectSessionSnapshot(scrubbed)
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

// NormalizeSessionFormatMetadata omits the artifact header generation after
// official migration for comparison. A non-nil sourceVersion tokenizes only
// delivery markers for that original input generation.
func NormalizeSessionFormatMetadata(rawLog string, sourceVersion *int) (string, error) {
	lines := splitKeepingCarriageReturns(rawLog)
	out := make([]string, len(lines))
	for index, line := range lines {
		if jsTrim(line) == "" {
			out[index] = line
			continue
		}
		record, err := parseJSONObject(line)
		if err != nil {
			return "", err
		}
		kind, _ := sf.AsString(record.At("type"))
		switch {
		case kind == "session" && record.Has("version"):
			record.Delete("version")
		case sourceVersion != nil && kind == "session-log-deepseek/delivery-accepted":
			data, ok := sf.AsObject(record.At("data"))
			if !ok {
				out[index] = line
				continue
			}
			version, isNumber := sf.AsNumber(data.At("sessionFormatVersion"))
			if !isNumber || version != float64(*sourceVersion) {
				out[index] = line
				continue
			}
			data.Set("sessionFormatVersion", TokenSourceSessionFormat)
		default:
			out[index] = line
			continue
		}
		out[index] = sf.Stringify(record)
	}
	return strings.Join(out, "\n"), nil
}

// hasSessionFormatVersion reports whether a fixture declares a released
// Session format and therefore participates in migration burn-in.
func hasSessionFormatVersion(rawLog string) (bool, error) {
	lines := splitKeepingCarriageReturns(rawLog)
	for _, line := range lines {
		if jsTrim(line) == "" {
			continue
		}
		header, err := sf.ParseJSON([]byte(line))
		if err != nil {
			return false, errors.New("session snapshot must start with a session header")
		}
		object, ok := sf.AsObject(header)
		if !ok {
			return false, errors.New("session snapshot must start with a session header")
		}
		if kind, _ := sf.AsString(object.At("type")); kind != "session" {
			return false, errors.New("session snapshot must start with a session header")
		}
		return object.Has("version"), nil
	}
	return false, errors.New("session snapshot must start with a session header")
}

// splitKeepingCarriageReturns is JavaScript's `text.split('\n')`: it keeps a
// trailing empty line and any `\r` before the separator.
func splitKeepingCarriageReturns(text string) []string {
	return strings.Split(text, "\n")
}

// nonEmptyLines returns the lines whose JavaScript trim is non-empty, in order.
func nonEmptyLines(text string) []string {
	out := make([]string, 0)
	for _, line := range splitKeepingCarriageReturns(text) {
		if jsTrim(line) != "" {
			out = append(out, line)
		}
	}
	return out
}

// jsTrim implements JavaScript's `String.prototype.trim` (WhiteSpace +
// LineTerminator).
func jsTrim(text string) string {
	return strings.TrimFunc(text, func(r rune) bool {
		switch r {
		case '\t', '\n', '\v', '\f', '\r', ' ', '\u00a0', '\u1680', '\u2028', '\u2029', '\u202f', '\u205f', '\u3000', '\ufeff':
			return true
		}
		return r >= '\u2000' && r <= '\u200a'
	})
}

// parseJSONObject parses one JSON object line with JSON.parse semantics.
func parseJSONObject(line string) (*sf.Object, error) {
	value, err := sf.ParseJSON([]byte(line))
	if err != nil {
		return nil, err
	}
	object, ok := sf.AsObject(value)
	if !ok {
		return nil, errors.New("session snapshot line is not a JSON object")
	}
	return object, nil
}
