// Port of DSH packages/lsp/lsp/src/types.ts.
//
// LSP seam vocabulary: the normalized request, provider, and result
// contracts. Positions and ranges are zero-based UTF-16, matching the
// protocol.

package lsp

import (
	"context"
	"encoding/json"
)

// LspOperation is one of the four semantic queries the seam and model expose.
type LspOperation string

// The closed operation union.
const (
	GoToDefinition     LspOperation = "goToDefinition"
	FindReferences     LspOperation = "findReferences"
	GoToImplementation LspOperation = "goToImplementation"
	Hover              LspOperation = "hover"
)

// LspPosition is a zero-based UTF-16 cursor coordinate.
type LspPosition struct {
	// Line is the zero-based line.
	Line int `json:"line"`
	// Character is the zero-based UTF-16 code-unit offset within the line.
	Character int `json:"character"`
}

// LspRange is a zero-based UTF-16 half-open range `[start, end)`.
type LspRange struct {
	Start LspPosition `json:"start"`
	End   LspPosition `json:"end"`
}

// LspQueryRequest is a caller's normalized query; every field is required.
type LspQueryRequest struct {
	// Operation is which semantic query to run.
	Operation LspOperation `json:"operation"`
	// FilePath is the source file to query (relative to WorkspaceRoot or absolute).
	FilePath string `json:"filePath"`
	// Position is the zero-based UTF-16 cursor position to query at.
	Position LspPosition `json:"position"`
	// WorkspaceRoot is the workspace root the provider resolves against.
	WorkspaceRoot string `json:"workspaceRoot"`
}

// LspProviderQuery is a request as a provider receives it: the caller's
// request plus the languageId derived from the provider's extension mapping.
type LspProviderQuery struct {
	LspQueryRequest
	// LanguageId is the LSP language id for FilePath.
	LanguageId string `json:"languageId"`
}

// LspLocation is one resolved location.
type LspLocation struct {
	// URI is the target document URI, verbatim from the server.
	URI string `json:"uri"`
	// Range is the range within the target document.
	Range LspRange `json:"range"`
}

// LspHover is normalized hover content.
type LspHover struct {
	// Contents is the normalized hover text.
	Contents string `json:"contents"`
	// Range is the range the hover applies to, when the server supplied one.
	Range *LspRange `json:"range,omitempty"`
}

// LspQueryResult is the closed result union: Kind "locations" carries
// Locations and ResolvedWorkspaceUri; Kind "hover" carries Hover (nil for no
// hover at the position).
type LspQueryResult struct {
	Kind                 string
	Locations            []LspLocation
	ResolvedWorkspaceUri string
	Hover                *LspHover
}

// LocationsResult builds the `locations` arm.
func LocationsResult(locations []LspLocation, resolvedWorkspaceUri string) LspQueryResult {
	if locations == nil {
		locations = []LspLocation{}
	}
	return LspQueryResult{Kind: "locations", Locations: locations, ResolvedWorkspaceUri: resolvedWorkspaceUri}
}

// HoverResult builds the `hover` arm.
func HoverResult(hover *LspHover) LspQueryResult {
	return LspQueryResult{Kind: "hover", Hover: hover}
}

// MarshalJSON writes the DSH union shape.
func (r LspQueryResult) MarshalJSON() ([]byte, error) {
	if r.Kind == "hover" {
		return json.Marshal(struct {
			Kind  string    `json:"kind"`
			Hover *LspHover `json:"hover"`
		}{r.Kind, r.Hover})
	}
	locations := r.Locations
	if locations == nil {
		locations = []LspLocation{}
	}
	return json.Marshal(struct {
		Kind                 string        `json:"kind"`
		Locations            []LspLocation `json:"locations"`
		ResolvedWorkspaceUri string        `json:"resolvedWorkspaceUri"`
	}{r.Kind, locations, r.ResolvedWorkspaceUri})
}

// UnmarshalJSON reads the DSH union shape.
func (r *LspQueryResult) UnmarshalJSON(data []byte) error {
	var raw struct {
		Kind                 string        `json:"kind"`
		Locations            []LspLocation `json:"locations"`
		ResolvedWorkspaceUri string        `json:"resolvedWorkspaceUri"`
		Hover                *LspHover     `json:"hover"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	*r = LspQueryResult{Kind: raw.Kind, Locations: raw.Locations, ResolvedWorkspaceUri: raw.ResolvedWorkspaceUri, Hover: raw.Hover}
	return nil
}

// LspProvider is a language-server backend registered on `ctx.lsp`.
type LspProvider interface {
	// ID is the stable provider identity.
	ID() LspProviderId
	// ExtensionToLanguage maps lowercase leading-dot extensions to LSP language ids.
	ExtensionToLanguage() map[string]string
	// Query runs one query; the seam has already selected this provider and
	// derived LanguageId. signal is the cancellation (may be nil).
	Query(signal context.Context, request LspProviderQuery) (LspQueryResult, error)
}
