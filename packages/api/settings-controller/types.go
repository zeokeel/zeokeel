// Port of DSH packages/api/settings-controller/src/types.ts (and the
// request-validation vocabulary the owner layers onto the generated codecs).
//
// Browser-safe failure vocabulary of the configuration surfaces this package
// serves. The redacted views themselves live with their seam in
// packages/settings/settings/types.go.

package settingscontroller

import (
	"strconv"

	"github.com/zeokeel/zeokeel/packages/api/gateway"
)

// Remote failure codes this package declares (DSH RemoteErrorDetailsMap).
const (
	// codeBadRequest is the universal owner-side validation refusal code
	// (`gateway/bad-request`, protocol.CodeBadRequest).
	codeBadRequest = "gateway/bad-request"
	// CodeSettingsRejected is every seam refusal that is not a stale write: an
	// unregistered or malformed namespace, a read-only provider, schema
	// validation, storage. Details: `{ns}`.
	CodeSettingsRejected = "settings/rejected"
	// CodeSettingsConflict is a stale write: the stored revision moved after
	// the caller read it. Details: `{ns, expected, actual}`.
	CodeSettingsConflict = "settings/conflict"
	// CodeCredentialRejected is a valid credential write the provider refused,
	// for example because the stored document no longer parses. Details name
	// only the reference, never the value: `{ref}`.
	CodeCredentialRejected = "credential/rejected"
)

// SettingsDocumentOpenValue is the confirmation that the settings document was
// handed to the native editor.
type SettingsDocumentOpenValue struct {
	Opened bool `json:"opened"`
}

// invalidPayload is DSH's `gateway/bad-request` owner refusal: the method
// name plus the validation issues.
func invalidPayload(method string, issues ...map[string]any) error {
	return gateway.NewRemoteError(codeBadRequest, "invalid payload for "+method, map[string]any{
		"issues": issues,
	})
}

// tooSmallIssue is the zod `too_small` issue for one field.
//
// DSH ships zod's own issue objects verbatim; these builders carry the same
// members (and the same wording) so the `issues` detail of a
// `gateway/bad-request` is zod's, not a subset of it.
func tooSmallIssue(field, origin string) map[string]any {
	message := "Too small: expected string to have >=1 characters"
	switch origin {
	case "array":
		message = "Too small: expected array to have >=1 items"
	}
	return map[string]any{
		"origin": origin, "code": "too_small", "minimum": 1, "inclusive": true,
		"path": []any{field}, "message": message,
	}
}

// tooBigIssue is the zod `too_big` issue for one array bound. `index` >= 0
// addresses one element; a negative index addresses the array itself.
//
// zod applies an array's own bounds before the element schema, so an oversized
// batch reports this issue alone.
func tooBigIssue(field string, index int, maximum int) map[string]any {
	path := []any{field}
	if index >= 0 {
		path = append(path, index)
	}
	return map[string]any{
		"origin": "array", "code": "too_big", "maximum": maximum, "inclusive": true,
		"path":    path,
		"message": "Too big: expected array to have <=" + strconv.Itoa(maximum) + " items",
	}
}

// invalidFormatIssue is the zod string-format issue for one field.
func invalidFormatIssue(field string, index int, message string) map[string]any {
	path := []any{field}
	if index >= 0 {
		path = append(path, index)
	}
	return map[string]any{
		"origin": "string", "code": "invalid_format", "format": "regex",
		"pattern": "/" + credentialRefPatternSource + "/",
		"path":    path, "message": message,
	}
}
