// Port of DSH packages/settings/settings/src/types.ts.
//
// Client-safe configuration form views and change notifications.

package settings

import "encoding/json"

// SettingsNamespace is the nominal id of one profile plugin entry.
type SettingsNamespace = string

// EventDocumentUpdated is `settings/document-updated`: one profile entry's
// form values, availability, or page policy changed. Args: (ns string,
// revision int).
const EventDocumentUpdated = "settings/document-updated"

// SettingsSecretView is one schema-declared secret slot inside a redacted
// namespace value.
type SettingsSecretView struct {
	// Path from the section root to the removed field.
	Path []string `json:"path"`
	// Set reports whether the slot currently holds a value.
	Set bool `json:"set"`
}

// SettingsNamespaceView is the wire view of one profile plugin entry, always
// read under redaction. Field order follows the DSH host's response.
type SettingsNamespaceView struct {
	NS           string               `json:"ns"`
	AutoGenerate bool                 `json:"autoGenerate"`
	Schema       json.RawMessage      `json:"schema"`
	Value        any                  `json:"value"`
	Base         any                  `json:"base,omitempty"`
	User         any                  `json:"user,omitempty"`
	Applies      string               `json:"applies"`
	Secrets      []SettingsSecretView `json:"secrets"`
	Revision     int                  `json:"revision"`
}

// SettingsPathOpView is one path-addressed edit carried by a remote settings
// write: Op is `set` (Value written at Path) or `unset`.
type SettingsPathOpView struct {
	Op    string   `json:"op"`
	Path  []string `json:"path"`
	Value any      `json:"value,omitempty"`
}

// SettingsDescribeValue is every profile plugin entry with the deployment
// facts a configuration page renders around them.
type SettingsDescribeValue struct {
	Writable    bool                    `json:"writable"`
	HasDocument bool                    `json:"hasDocument"`
	Namespaces  []SettingsNamespaceView `json:"namespaces"`
}

// ViewOf projects a descriptor read with RedactSecrets onto its wire view.
func ViewOf(descriptor SettingsDescriptor) SettingsNamespaceView {
	secrets := make([]SettingsSecretView, len(descriptor.Secrets))
	for i, secret := range descriptor.Secrets {
		secrets[i] = SettingsSecretView(secret)
	}
	return SettingsNamespaceView{
		NS: descriptor.NS, AutoGenerate: descriptor.AutoGenerate, Schema: descriptor.Schema,
		Value: descriptor.Value, Base: descriptor.Base, User: descriptor.User,
		Applies: descriptor.Applies, Secrets: secrets, Revision: descriptor.Revision,
	}
}
