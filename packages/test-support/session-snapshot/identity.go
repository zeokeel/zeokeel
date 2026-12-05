// Port of DSH packages/test-support/session-snapshot/src/identity.ts.
//
// Relationship-preserving identity redaction for committed session snapshots.
// The pass is "JSON.parse → claim ids in own-key order → rewrite → JSON.stringify",
// so it runs on the lossless JSON value model in
// packages/session/session-format: token numbering follows JavaScript's
// own-key order and the written bytes keep the members' positions.

package sessionsnapshot

import (
	"regexp"
	"strings"

	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
)

// Identity kind tokens.
const (
	IdentitySession  = "session"
	IdentityMessage  = "message"
	IdentityApproval = "approval"
	IdentityWorkflow = "workflow"
	IdentityCommand  = "command"
	IdentityRPC      = "rpc"
	IdentityRetry    = "retry"
	IdentityID       = "id"
)

var (
	uuidFragmentPattern   = regexp.MustCompile(`[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`)
	shortJobIDPattern     = regexp.MustCompile(`-[0-9a-f]{16}$`)
	legacyTokenPattern    = regexp.MustCompile(`^\{\{(?:sessionId|messageId)\}\}$`)
	canonicalTokenPattern = regexp.MustCompile(`^\{\{(session|message|approval|workflow|command|rpc|retry|id):([1-9]\d*)\}\}$`)
	idKeyPattern          = regexp.MustCompile(`(?:^id$|Id$|Ids$)`)
	messageAsPattern      = regexp.MustCompile(`(?i)\bas message ([0-9a-f-]{36})\b`)
	anonymousUserPattern  = regexp.MustCompile(`(?i)\bAnonymous user: ([0-9a-f-]{36})\b`)
)

// parsedLog is one split session log.
type parsedLog struct {
	records         []*sf.Object
	trailingNewline bool
}

// parseIdentityLog splits JSONL text into records.
func parseIdentityLog(log string) parsedLog {
	lines := splitLines(log)
	records := make([]*sf.Object, 0, len(lines))
	for _, line := range lines {
		if strings.TrimSpace(line) == "" {
			continue
		}
		value, err := sf.ParseJSON([]byte(line))
		if err != nil {
			// DSH's JSON.parse would throw; a fixture that does not parse is
			// dropped here and the caller keeps its own error path.
			continue
		}
		if object, ok := sf.AsObject(value); ok {
			records = append(records, object)
		}
	}
	return parsedLog{records: records, trailingNewline: strings.HasSuffix(log, "\n")}
}

// messageIdentity reports a message block's id.
func messageIdentity(value *sf.Object) (string, bool) {
	id, idOK := sf.AsString(value.At("id"))
	_, roleOK := sf.AsString(value.At("role"))
	_, contentOK := value.At("content").([]sf.Value)
	source, sourceOK := sf.AsObject(value.At("source"))
	if !idOK || !roleOK || !contentOK || !sourceOK || source == nil {
		return "", false
	}
	return id, true
}

// redactedCandidate reports whether a string looks like a volatile identity.
func redactedCandidate(value string) bool {
	return uuidFragmentPattern.MatchString(value) || shortJobIDPattern.MatchString(value) ||
		legacyTokenPattern.MatchString(value) || canonicalTokenPattern.MatchString(value)
}

// redactor carries one redaction pass's token table.
type redactor struct {
	tokenByValue map[string]string
	ordered      []string
	nextByKind   map[string]int
}

// claim records one identity value and returns its token.
func (r *redactor) claim(value sf.Value, kind string, always bool) {
	text, ok := sf.AsString(value)
	if !ok || text == "" {
		return
	}
	if _, seen := r.tokenByValue[text]; seen {
		return
	}
	if !always && !redactedCandidate(text) {
		return
	}
	if match := canonicalTokenPattern.FindStringSubmatch(text); match != nil {
		ordinal := atoi(match[2])
		if r.nextByKind[match[1]] < ordinal {
			r.nextByKind[match[1]] = ordinal
		}
		r.tokenByValue[text] = text
		r.ordered = append(r.ordered, text)
		return
	}
	next := r.nextByKind[kind] + 1
	r.nextByKind[kind] = next
	r.tokenByValue[text] = "{{" + kind + ":" + itoa(next) + "}}"
	r.ordered = append(r.ordered, text)
}

// collect walks one decoded value and claims the identities it carries, in
// JavaScript own-key order.
func (r *redactor) collect(value sf.Value, recordType string) {
	switch typed := value.(type) {
	case string:
		for _, match := range messageAsPattern.FindAllStringSubmatch(typed, -1) {
			r.claim(match[1], IdentityMessage, false)
		}
		for _, match := range anonymousUserPattern.FindAllStringSubmatch(typed, -1) {
			r.claim(match[1], IdentityID, false)
		}
	case []sf.Value:
		for _, item := range typed {
			r.collect(item, recordType)
		}
	case *sf.Object:
		if id, ok := messageIdentity(typed); ok {
			r.claim(id, IdentityMessage, false)
		}
		typed.Range(func(key string, item sf.Value) bool {
			switch {
			case recordType == "approval/asked" || recordType == "approval/decided":
				// DSH's branch: an approval record only claims `id`; its other
				// keys never fall through to the id-key rules.
				if key == "id" {
					r.claim(item, IdentityApproval, false)
				}
			case key == "commandId":
				r.claim(item, IdentityCommand, true)
			case key == "rpcId":
				r.claim(item, IdentityRPC, true)
			case key == "retryId":
				r.claim(item, IdentityRetry, false)
			case key == "runId":
				r.claim(item, IdentityWorkflow, false)
			case idKeyPattern.MatchString(key):
				r.claim(item, IdentityID, false)
			}
			r.collect(item, recordType)
			return true
		})
	}
}

// replace rewrites every claimed identity occurrence.
func (r *redactor) replace(value sf.Value) sf.Value {
	switch typed := value.(type) {
	case string:
		if token, ok := r.tokenByValue[typed]; ok {
			return token
		}
		output := typed
		for _, source := range r.replacementOrder() {
			output = strings.ReplaceAll(output, source, r.tokenByValue[source])
		}
		return output
	case []sf.Value:
		out := make([]sf.Value, len(typed))
		for i, item := range typed {
			out[i] = r.replace(item)
		}
		return out
	case *sf.Object:
		out := sf.NewObject()
		typed.Range(func(key string, item sf.Value) bool {
			out.Set(key, r.replace(item))
			return true
		})
		return out
	}
	return value
}

// replacementOrder lists claimed strings longest-first, ties in claim order
// (DSH's stable sort by length).
func (r *redactor) replacementOrder() []string {
	sources := append([]string(nil), r.ordered...)
	sortByLengthDescending(sources)
	return sources
}

// sortByLengthDescending is one stable sort by descending length.
func sortByLengthDescending(values []string) {
	// Insertion sort keeps the stable-tie semantics without importing sort
	// semantics that would also reorder equal lengths by content.
	for i := 1; i < len(values); i++ {
		for j := i; j > 0 && len(values[j]) > len(values[j-1]); j-- {
			values[j], values[j-1] = values[j-1], values[j]
		}
	}
}

// RedactSessionSnapshotIDs replaces volatile opaque ids while preserving
// equality relationships across a parent and its child logs.
func RedactSessionSnapshotIDs(logs []string) []string {
	parsed := make([]parsedLog, 0, len(logs))
	for _, log := range logs {
		parsed = append(parsed, parseIdentityLog(log))
	}
	r := &redactor{tokenByValue: map[string]string{}, nextByKind: map[string]int{}}
	for _, log := range parsed {
		if len(log.records) == 0 {
			continue
		}
		header := log.records[0]
		if kind, _ := sf.AsString(header.At("type")); kind == "session" {
			r.claim(header.At("id"), IdentitySession, true)
		}
	}
	for _, log := range parsed {
		for _, record := range log.records {
			kind, _ := sf.AsString(record.At("type"))
			if kind == "feedback/message-put" {
				if data, ok := sf.AsObject(record.At("data")); ok {
					if item, ok := sf.AsObject(data.At("item")); ok {
						r.claim(item.At("version"), IdentityID, false)
					}
				}
			}
			r.collect(record, kind)
		}
	}
	redacted := make([]string, 0, len(parsed))
	for _, log := range parsed {
		lines := make([]string, 0, len(log.records))
		for _, record := range log.records {
			lines = append(lines, sf.Stringify(r.replace(record)))
		}
		content := strings.Join(lines, "\n")
		if log.trailingNewline && len(lines) > 0 {
			content += "\n"
		}
		redacted = append(redacted, content)
	}
	return redacted
}

// atoi parses a decimal ordinal.
func atoi(text string) int {
	value := 0
	for _, digit := range text {
		if digit < '0' || digit > '9' {
			return 0
		}
		value = value*10 + int(digit-'0')
	}
	return value
}

// itoa renders a decimal ordinal.
func itoa(value int) string {
	if value == 0 {
		return "0"
	}
	digits := make([]byte, 0, 12)
	for value > 0 {
		digits = append([]byte{byte('0' + value%10)}, digits...)
		value /= 10
	}
	return string(digits)
}

// splitLines splits on CRLF or LF.
func splitLines(text string) []string {
	return strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
}
