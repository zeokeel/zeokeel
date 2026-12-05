// Port of DSH packages/credentials/credentials/src/types.ts.
//
// Client-safe type surface of the credential seam: the two key brands, the
// stored-record union, the reference view, and the seam's event names.

package credentials

// CredentialRef is a nominal reference to one credential: a POSIX-style
// environment-variable name. Construct with NewCredentialRef.
type CredentialRef string

// CredentialKey is the nominal address of one stored credential record:
// `<scope>/<id>`, where scope is the registered name of the owning plugin and
// id is that plugin's own addressing unit. Construct with NewCredentialKey or
// ParseCredentialKey.
type CredentialKey string

// Record kinds (CredentialRecord.Kind).
const (
	KindAPIKey = "api-key"
	KindGrant  = "grant"
)

// CredentialRecord is one durable credential record, tagged by Kind (DSH's
// `ApiKeyRecord | GrantRecord` union):
//
//   - "api-key": Key is the non-empty secret when the credential is a key at
//     all ("" = absent); Env holds provider environment values (nil = absent).
//   - "grant": Payload is the owner-defined JSON value, kept verbatim and never
//     interpreted by the seam. Use JSON-compatible Go values (nil, bool,
//     numbers, string, []any, map[string]any, or an *OrderedObject when the
//     key order on disk matters).
type CredentialRecord struct {
	Kind    string            `json:"kind" yaml:"kind"`
	Key     string            `json:"key,omitempty" yaml:"key,omitempty"`
	Env     map[string]string `json:"env,omitempty" yaml:"env,omitempty"`
	Payload any               `json:"payload,omitempty" yaml:"payload,omitempty"`
}

// OrderedObject is a JSON object whose field order is significant. Providers
// that render records (credentials-local) write its fields in this order —
// DSH writes object keys in insertion order, while a Go map has none.
type OrderedObject struct {
	Fields []OrderedField
}

// OrderedField is one field of an OrderedObject.
type OrderedField struct {
	Key   string
	Value any
}

// Get returns the value of the first field named key.
func (o *OrderedObject) Get(key string) (any, bool) {
	if o == nil {
		return nil, false
	}
	for _, field := range o.Fields {
		if field.Key == key {
			return field.Value, true
		}
	}
	return nil, false
}

// Map returns the fields as a map (later duplicates win).
func (o *OrderedObject) Map() map[string]any {
	out := map[string]any{}
	if o == nil {
		return out
	}
	for _, field := range o.Fields {
		out[field.Key] = field.Value
	}
	return out
}

// CredentialInfo holds configuration facts and an optional provider-masked
// preview for one reference. The full credential is never part of this view.
type CredentialInfo struct {
	// Configured reports whether resolving the reference would currently
	// return a value.
	Configured bool `json:"configured"`
	// Source is the layer currently supplying the value; empty while
	// unconfigured.
	Source string `json:"source,omitempty"`
	// Writable reports whether the active provider can write this reference.
	Writable bool `json:"writable"`
	// Masked is a provider-generated masked preview; never the full value.
	Masked string `json:"masked,omitempty"`
}

// Event names declared by the seam (DSH `declare module` Events).
const (
	// EventReferenceUpdated is emitted with the CredentialRef whose stored
	// value changed (`set`, `unset`, or an observed external edit).
	EventReferenceUpdated = "credentials/reference-updated"
	// EventRecordUpdated is emitted with the CredentialKey whose stored record
	// changed (`modifyRecord` that wrote, `deleteRecord` that removed, or an
	// observed external edit).
	EventRecordUpdated = "credentials/record-updated"
)
