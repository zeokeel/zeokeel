// Port of DSH packages/mcp/mcp-client/src/templates.ts: `${credential:REF}`
// syntax and substitution for MCP transport strings. Managers validate syntax
// at configuration writes; the client resolves values at runtime without
// changing the stored configuration.

package mcpclient

import (
	"fmt"
	"regexp"
	"strings"

	harnesserror "github.com/zeokeel/zeokeel/packages/util/error"
)

// NewMissingTemplateValue builds the missing-credential failure
// (MCP_CREDENTIAL_NOT_FOUND).
func NewMissingTemplateValue(message string) *McpLocalError {
	return NewMcpLocalError(message, CodeCredentialNotFound, nil)
}

// IsMissingTemplateValue reports whether err is a missing-credential failure
// (DSH `error instanceof MissingTemplateValue`).
func IsMissingTemplateValue(err error) bool {
	code, ok := harnesserror.CodeOf(err)
	return ok && code == CodeCredentialNotFound
}

var (
	credentialToken      = regexp.MustCompile(`\$\{credential:([A-Za-z_][A-Za-z0-9_]*)\}`)
	credentialTokenExact = regexp.MustCompile(`^\$\{credential:[A-Za-z_][A-Za-z0-9_]*\}$`)
	credentialSuspect    = regexp.MustCompile(`\$\{[^}]*\}`)
)

// CredentialRefsIn returns the credential references one configured string
// names, read statically, in template order.
func CredentialRefsIn(value string) []string {
	matches := credentialToken.FindAllStringSubmatch(value, -1)
	out := make([]string, 0, len(matches))
	for _, match := range matches {
		out = append(out, match[1])
	}
	return out
}

// AssertTemplateSyntax rejects a string whose `${…}` occurrences are not all
// well-formed template tokens, naming the offending occurrence and where it
// sits.
func AssertTemplateSyntax(value, where string) error {
	for _, occurrence := range credentialSuspect.FindAllString(value, -1) {
		if !credentialTokenExact.MatchString(occurrence) {
			return fmt.Errorf("%s: %q is not a template token — use ${credential:REF}", where, occurrence)
		}
	}
	return nil
}

// ResolveTemplateString resolves every template token in one string;
// credential returns the value and whether the reference is configured.
func ResolveTemplateString(value, where string, credential func(ref string) (string, bool)) (string, error) {
	var out strings.Builder
	cursor := 0
	for _, location := range credentialToken.FindAllStringSubmatchIndex(value, -1) {
		name := value[location[2]:location[3]]
		resolved, ok := credential(name)
		if !ok {
			return "", NewMissingTemplateValue(where + `: credential "` + name + `" is not configured — store it through the credential seam or remove the ${credential:` + name + `} template`)
		}
		out.WriteString(value[cursor:location[0]])
		out.WriteString(resolved)
		cursor = location[1]
	}
	out.WriteString(value[cursor:])
	return out.String(), nil
}
