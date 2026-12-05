// Port of DSH packages/typert/registry/src/types.ts.

package registry

import "github.com/zeokeel/zeokeel/packages/typert/protocol"

// Face is the independently compiled side that produced a contribution.
type Face = string

// Faces.
const (
	FaceHost   Face = "host"
	FaceClient Face = "client"
)

// DocTag is one structured JSDoc tag retained by generated metadata.
type DocTag struct {
	Name     string `json:"name"`
	Argument string `json:"argument,omitempty"`
	Comment  string `json:"comment,omitempty"`
	Text     string `json:"text"`
}

// Documentation is the source documentation retained on reflected elements.
type Documentation struct {
	Description string   `json:"description,omitempty"`
	Summary     string   `json:"summary,omitempty"`
	Tags        []DocTag `json:"tags"`
	JSDoc       string   `json:"jsDoc,omitempty"`
}

// MemberModel is one generated public member signature.
type MemberModel struct {
	// Kind is property, method, getter, setter, call, construct or index.
	Kind      string `json:"kind"`
	Name      string `json:"name"`
	Signature string `json:"signature"`
	Summary   string `json:"summary,omitempty"`
	JSDoc     string `json:"jsDoc,omitempty"`
}

// TypeModel is one named type declaration referenced by a reflected surface.
type TypeModel struct {
	Name        string `json:"name"`
	Declaration string `json:"declaration"`
}

// ServiceModel is the runtime reflection metadata of one Cordis service.
type ServiceModel struct {
	Documentation
	Key        string        `json:"key"`
	ExportName string        `json:"exportName"`
	Members    []MemberModel `json:"members"`
	Types      []TypeModel   `json:"types"`
}

// EventModel is the runtime reflection metadata of one Cordis event.
type EventModel struct {
	Documentation
	Name      string `json:"name"`
	Mode      string `json:"mode,omitempty"`
	Signature string `json:"signature"`
}

// ObjectModel is the reflection of one explicitly exported reference object.
type ObjectModel struct {
	Documentation
	Name       string        `json:"name"`
	ExportName string        `json:"exportName"`
	Members    []MemberModel `json:"members"`
	Types      []TypeModel   `json:"types"`
}

// PackageModel is the generated business reflection of one package face.
type PackageModel struct {
	Services []ServiceModel `json:"services"`
	Events   []EventModel   `json:"events"`
	Objects  []ObjectModel  `json:"objects"`
}

// SchemaFactory is one generated schema factory.
type SchemaFactory struct {
	Name string
	// Create materialises the schema on first use.
	Create func() protocol.Schema
}

// Contribution is one generated package contribution registered and
// withdrawn atomically.
type Contribution struct {
	Package string
	Face    Face
	Schemas []SchemaFactory
	Model   PackageModel
	// Invocations are the Host invocation definitions; empty when the
	// package exports no Remote methods.
	Invocations []*protocol.InvocationDescriptor
}

// SchemaRecord is a live schema plus its contribution identity.
type SchemaRecord struct {
	Name    string
	Schema  protocol.Schema
	Package string
	Face    Face
	Key     string
}

// PackageRecord is a live generated package model plus its identity.
type PackageRecord struct {
	Package string
	Face    Face
	Key     string
	Model   PackageModel
}

// Filter restricts schema and package enumeration; empty fields match all.
type Filter struct {
	Package string
	Face    Face
}

// SchemaFilter filters schema enumeration.
type SchemaFilter = Filter

// PackageFilter filters package-model enumeration.
type PackageFilter = Filter

// JSONSchemaProjector is implemented by schemas with a JSON Schema
// projection (DSH z.toJSONSchema).
type JSONSchemaProjector interface {
	JSONSchema() (map[string]any, error)
}
