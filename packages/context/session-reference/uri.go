// Port of DSH packages/context/session-reference/src/uri.ts.
//
// Canonical session URI and inline mention encoding.

package sessionreference

import (
	"encoding/base64"
	"encoding/json"
	"regexp"
	"strings"

	"github.com/zeokeel/zeokeel/packages/core/session"
)

// SESSION_REFERENCE_SCHEME is the URI scheme reserved for harness session
// snapshots.
const SESSION_REFERENCE_SCHEME = "dsh-session:"

// EncodeSessionReferenceURI encodes a session id as a canonical lossless URI
// (base64url of its JSON string).
func EncodeSessionReferenceURI(sessionID session.SessionID) string {
	encoded, _ := json.Marshal(string(sessionID))
	return SESSION_REFERENCE_SCHEME + base64.RawURLEncoding.EncodeToString(encoded)
}

var base64UrlPayload = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

// DecodeSessionReferenceURI decodes and canonicalizes one session-reference
// URI.
func DecodeSessionReferenceURI(uri string) (session.SessionID, error) {
	if !strings.HasPrefix(uri, SESSION_REFERENCE_SCHEME) {
		return "", invalidURI(uri, nil)
	}
	payload := uri[len(SESSION_REFERENCE_SCHEME):]
	if !base64UrlPayload.MatchString(payload) {
		return "", invalidURI(uri, nil)
	}
	decoded, err := base64.RawURLEncoding.DecodeString(payload)
	if err != nil {
		return "", invalidURI(uri, err)
	}
	var parsed any
	if err := json.Unmarshal(decoded, &parsed); err != nil {
		return "", invalidURI(uri, err)
	}
	text, ok := parsed.(string)
	if !ok {
		return "", invalidURI(uri, nil)
	}
	id := session.SessionID(text)
	if EncodeSessionReferenceURI(id) != uri {
		return "", invalidURI(uri, nil)
	}
	return id, nil
}

// FormatSessionReferenceMention renders a host-neutral Markdown mention
// carrying the canonical URI.
func FormatSessionReferenceMention(reference SessionReferenceInput) string {
	label := string(reference.SessionID)
	if reference.Label != nil {
		label = *reference.Label
	}
	return "@[" + escapeLabel(label) + "](" + EncodeSessionReferenceURI(reference.SessionID) + ")"
}

// ParsedSessionReferenceText is the result of extracting canonical mentions
// from plain text.
type ParsedSessionReferenceText struct {
	// Text has opaque tokens replaced by readable `@label` spans.
	Text string
	// References are the structured references in first-appearance order,
	// before service deduplication.
	References []SessionReferenceInput
}

var sessionReferencePattern = regexp.MustCompile(`@\[((?:\\.|[^\\\]])*)\]\((dsh-session:[^\s)]*)\)|(dsh-session:[A-Za-z0-9_-]+)`)

// ParseSessionReferenceText extracts Markdown mentions and bare canonical
// URIs from one text value.
func ParseSessionReferenceText(text string) (ParsedSessionReferenceText, error) {
	references := []SessionReferenceInput{}
	var out strings.Builder
	last := 0
	for _, match := range sessionReferencePattern.FindAllStringSubmatchIndex(text, -1) {
		out.WriteString(text[last:match[0]])
		labelGroup, uriGroup := -1, -1
		if match[2] >= 0 {
			labelGroup = 2
			uriGroup = 4
		} else {
			uriGroup = 6
		}
		uri := text[match[uriGroup]:match[uriGroup+1]]
		id, err := DecodeSessionReferenceURI(uri)
		if err != nil {
			return ParsedSessionReferenceText{}, err
		}
		label := string(id)
		if labelGroup >= 0 {
			label = unescapeLabel(text[match[labelGroup]:match[labelGroup+1]])
		}
		references = append(references, SessionReferenceInput{SessionID: id, Label: &label})
		out.WriteString("@" + label)
		last = match[1]
	}
	out.WriteString(text[last:])
	return ParsedSessionReferenceText{Text: out.String(), References: references}, nil
}

var labelEscaper = regexp.MustCompile(`[\\\]]`)

func escapeLabel(label string) string {
	return labelEscaper.ReplaceAllStringFunc(label, func(match string) string { return `\` + match })
}

var labelUnescaper = regexp.MustCompile(`\\(.)`)

func unescapeLabel(label string) string {
	return labelUnescaper.ReplaceAllString(label, "$1")
}

func invalidURI(uri string, cause error) error {
	encoded, _ := json.Marshal(uri)
	return NewSessionReferenceError("invalid session reference URI "+string(encoded), CodeInvalidReference, cause)
}
