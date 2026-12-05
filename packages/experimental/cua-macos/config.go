// Port of DSH packages/experimental/cua-macos/src/config.ts and the Config of
// src/index.ts: shared CUA fields, the macOS activity window, permission poll
// interval, and source-build signing.

package cuamacos

import (
	"encoding/json"
	"fmt"

	"github.com/zeokeel/zeokeel/packages/experimental/cua"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

const maxTimer = float64(1<<31 - 1)

// SourceSigning is DSH `'ad-hoc' | { identity, keychain }`.
type SourceSigning struct {
	AdHoc    bool
	Identity string
	Keychain string
}

// MarshalJSON writes `"ad-hoc"` or `{identity, keychain}`.
func (s SourceSigning) MarshalJSON() ([]byte, error) {
	if s.AdHoc {
		return []byte(`"ad-hoc"`), nil
	}
	return json.Marshal(struct {
		Identity string `json:"identity"`
		Keychain string `json:"keychain"`
	}{s.Identity, s.Keychain})
}

// UnmarshalJSON reads `"ad-hoc"` or `{identity, keychain}`.
func (s *SourceSigning) UnmarshalJSON(raw []byte) error {
	var text string
	if err := json.Unmarshal(raw, &text); err == nil {
		if text != "ad-hoc" {
			return fmt.Errorf("invalid sourceSigning %q", text)
		}
		*s = SourceSigning{AdHoc: true}
		return nil
	}
	var object struct {
		Identity string `json:"identity"`
		Keychain string `json:"keychain"`
	}
	if err := json.Unmarshal(raw, &object); err != nil {
		return err
	}
	*s = SourceSigning{Identity: object.Identity, Keychain: object.Keychain}
	return nil
}

// Config extends the shared CUA configuration with macOS preparation settings.
type Config struct {
	cua.CuaConfig
	// RecentActivityWindowMs is the activity lookback; "off" disables tracking
	// and notices for this connection.
	RecentActivityWindowMs any `json:"recentActivityWindowMs"`
	// PermissionPollIntervalMs is the native guide's permission/position poll.
	PermissionPollIntervalMs float64 `json:"permissionPollIntervalMs"`
	// SourceSigning selects the signature of a source-checkout build.
	SourceSigning SourceSigning `json:"sourceSigning"`
}

// ActivityEnabled reports whether recent-activity tracking is on.
func (c Config) ActivityEnabled() bool {
	if text, ok := c.RecentActivityWindowMs.(string); ok && text == "off" {
		return false
	}
	return true
}

// ActivityWindowMs is the configured lookback in milliseconds (0 when off).
func (c Config) ActivityWindowMs() float64 {
	switch value := c.RecentActivityWindowMs.(type) {
	case float64:
		return value
	case int:
		return float64(value)
	}
	return 0
}

// overrideField replaces one shared CUA field with a further-constrained copy.
func overrideField(key string, apply func(*schemastery.Schema) *schemastery.Schema) schemastery.Prop {
	for _, field := range cua.CuaConfigFields() {
		if field.Key == key {
			return schemastery.Field(key, apply(field.Schema))
		}
	}
	panic("cua-macos: unknown shared field " + key)
}

// ConfigSchema is DSH's macOS `Config`.
var ConfigSchema = cua.CuaConfigObject(
	schemastery.Field("recentActivityWindowMs", schemastery.Union(
		schemastery.Const("off"),
		schemastery.Number().Step(1).Min(1).Max(maxTimer),
	).Default(float64(60000))),
	overrideField("maxElements", func(schema *schemastery.Schema) *schemastery.Schema {
		return schema.Max(AxTraversalMaxElements).Default(float64(5000))
	}),
	overrideField("maxDepth", func(schema *schemastery.Schema) *schemastery.Schema {
		return schema.Max(AxTraversalMaxDepth).Default(float64(50))
	}),
	schemastery.Field("permissionPollIntervalMs", schemastery.Number().Step(1).Min(100).Max(maxTimer).Default(float64(1000))),
	schemastery.Field("sourceSigning", schemastery.Union(
		schemastery.Const("ad-hoc"),
		schemastery.Object(
			schemastery.Field("identity", schemastery.String().Pattern(`^[^-\s]`).Required()),
			schemastery.Field("keychain", schemastery.String().Pattern(`^/.+`).Required()),
		),
	).Default("ad-hoc")),
)

// AxTraversalMaxElements and AxTraversalMaxDepth are the helper's traversal
// budgets (src/ax-limits.ts).
const (
	AxTraversalMaxElements = 100000
	AxTraversalMaxDepth    = 512
)

// ParseConfig validates a raw provider configuration.
func ParseConfig(value any) (Config, error) {
	if value == nil {
		value = map[string]any{}
	}
	return schemastery.Parse[Config](ConfigSchema, value)
}
