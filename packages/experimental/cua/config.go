// Port of DSH packages/experimental/cua/src/config.ts and the CuaConfig
// declaration of index.ts.
//
// Schemastery fields for platform-specific native CUA configuration.

package cua

import (
	"encoding/json"
	"fmt"

	toolregistryptc "github.com/zeokeel/zeokeel/packages/core/tool-registry-ptc"
	ptcruntimenode "github.com/zeokeel/zeokeel/packages/ptc-runtime/ptc-runtime-node"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// CuaStandaloneRunCodeConfig is the resource bounds for the dedicated CUA
// program runtime and its nested tool calls.
type CuaStandaloneRunCodeConfig struct {
	// Runtime is the Node limits and launch settings; setting executionMode
	// or scriptPersistence is rejected. Kept as the validated raw object so
	// it is forwarded to the Node runtime plugin unchanged.
	Runtime map[string]any `json:"runtime"`
	// Executor is the timeout-scaled tool-call allowance and maximum
	// concurrent subcalls.
	Executor toolregistryptc.Config `json:"executor"`
}

func runtimeFields() []schemastery.Prop {
	node := ptcruntimenode.NodeConfig
	props := make([]schemastery.Prop, 0, len(node.DictKeys)+2)
	for _, key := range node.DictKeys {
		switch key {
		case "executionMode", "scriptPersistence":
			props = append(props, schemastery.Field(key, schemastery.Never().Hidden()))
		default:
			props = append(props, schemastery.Field(key, node.Dict[key]))
		}
	}
	return props
}

// CuaStandaloneRunCodeConfigSchema validates CUA program limits with the
// shared Node runtime and PTC registry defaults (DSH
// `CuaStandaloneRunCodeConfig`).
var CuaStandaloneRunCodeConfigSchema = schemastery.Object(
	schemastery.Field("runtime", schemastery.Object(runtimeFields()...).Default(map[string]any{})),
	schemastery.Field("executor", toolregistryptc.ConfigSchema.Clone().Default(map[string]any{})),
)

// CuaScreenshotTargetConfig is the fixed request-image target for
// screenshots when no model route selects one.
type CuaScreenshotTargetConfig struct {
	// LongEdge is the maximum long edge in pixels; byte-limit enforcement
	// may reduce it further.
	LongEdge float64 `json:"longEdge"`
	// MaxBytes is the hard encoded-byte limit before Base64 expansion;
	// oversized screenshots are reduced further.
	MaxBytes float64 `json:"maxBytes"`
}

// CuaScreenshotTargetConfigSchema validates an explicit screenshot target;
// omission resolves the target from the Agent's model route.
var CuaScreenshotTargetConfigSchema = schemastery.Object(
	schemastery.Field("longEdge", schemastery.Number().Step(1).Min(1).Max(16_384).Required()),
	schemastery.Field("maxBytes", schemastery.Number().Step(1).Min(1024).Required()),
)

const maxTimer = float64(1<<31 - 1)

// CuaConfigFields are the shared configuration fields extended by native
// platform providers, in DSH declaration order.
func CuaConfigFields() []schemastery.Prop {
	number := func() *schemastery.Schema { return schemastery.Number().Step(1) }
	return []schemastery.Prop{
		schemastery.Field("requireSystemInputApproval", schemastery.Boolean().Default(true)),
		schemastery.Field("agentPreset", schemastery.Union(schemastery.String().Min(1), schemastery.Const(false)).Default("ptc")),
		schemastery.Field("standaloneRunCode", CuaStandaloneRunCodeConfigSchema.Clone().Default(map[string]any{})),
		// DSH `Schema.const(undefined)`: the Go Schemastery port spells the
		// absent alternative as Const(nil) (see PARITY.md).
		schemastery.Field("screenshotTarget", schemastery.Union(CuaScreenshotTargetConfigSchema, schemastery.Const(nil))),
		schemastery.Field("allowedApps", schemastery.Array(schemastery.Object(
			schemastery.Field("id", schemastery.String().Pattern("^[a-f0-9]{64}$").Required()),
			schemastery.Field("name", schemastery.String().Required()),
			schemastery.Field("executablePath", schemastery.String().Min(1)),
			schemastery.Field("iconPath", schemastery.String().Min(1)),
		)).Default([]any{})),
		schemastery.Field("helperPath", schemastery.String()),
		schemastery.Field("buildTimeoutMs", number().Min(1).Max(maxTimer).Default(300_000)),
		schemastery.Field("timeoutMs", number().Min(1).Max(maxTimer).Default(30_000)),
		schemastery.Field("connectTimeoutMs", number().Min(1).Max(maxTimer).Default(5000)),
		schemastery.Field("screenshotTimeoutMs", number().Min(1).Max(maxTimer).Default(5000)),
		schemastery.Field("axTimeoutMs", number().Min(1).Max(maxTimer).Default(3000)),
		schemastery.Field("maxAppMatches", number().Min(1).Max(1000).Default(20)),
		schemastery.Field("maxClipboardBytes", number().Min(1024).Default(32*1024*1024)),
		schemastery.Field("pasteReadTimeoutMs", number().Min(1).Max(maxTimer).Default(1000)),
		schemastery.Field("maxRequestBytes", number().Min(1024).Default(1024*1024)),
		schemastery.Field("dragDurationMs", number().Min(1).Max(5000).Default(400)),
		schemastery.Field("maxClickHoldMs", number().Min(0).Max(maxTimer).Default(5000)),
		schemastery.Field("dragSteps", number().Min(1).Max(240).Default(20)),
		schemastery.Field("maxResponseBytes", number().Min(1024).Default(32*1024*1024)),
		schemastery.Field("textEventIntervalMs", schemastery.Number().Min(0).Max(1000).Default(0.25)),
		schemastery.Field("graceMs", number().Min(1).Max(maxTimer).Default(3000)),
		schemastery.Field("maxElements", number().Min(1).Max(10000).Default(2000)),
		schemastery.Field("maxDepth", number().Min(1).Max(100).Default(25)),
	}
}

// CuaConfigSchema validates shared configuration for native providers (DSH
// `CuaConfig = Schema.object(CuaConfigFields)`).
var CuaConfigSchema = schemastery.Object(CuaConfigFields()...)

// CuaConfigObject builds a provider configuration object: CuaConfigFields
// with each override replacing the shared field in place and extra fields
// appended (DSH `Schema.object({ ...CuaConfigFields, ...extensions })`).
func CuaConfigObject(extensions ...schemastery.Prop) *schemastery.Schema {
	props := CuaConfigFields()
	for _, extension := range extensions {
		replaced := false
		for i := range props {
			if props[i].Key == extension.Key {
				props[i] = extension
				replaced = true
			}
		}
		if !replaced {
			props = append(props, extension)
		}
	}
	return schemastery.Object(props...)
}

// CuaAgentPreset is DSH `agentPreset: string | false`.
type CuaAgentPreset struct {
	// Name is the preset receiving raw cua (when Global is false).
	Name string
	// Global is DSH `false`: raw cua is registered globally.
	Global bool
}

// MarshalJSON writes the preset name or false.
func (p CuaAgentPreset) MarshalJSON() ([]byte, error) {
	if p.Global {
		return []byte("false"), nil
	}
	return json.Marshal(p.Name)
}

// UnmarshalJSON reads a preset name or false.
func (p *CuaAgentPreset) UnmarshalJSON(raw []byte) error {
	var flag bool
	if err := json.Unmarshal(raw, &flag); err == nil {
		if flag {
			return fmt.Errorf("agentPreset must be a preset name or false")
		}
		*p = CuaAgentPreset{Global: true}
		return nil
	}
	var name string
	if err := json.Unmarshal(raw, &name); err != nil {
		return err
	}
	*p = CuaAgentPreset{Name: name}
	return nil
}

// CuaAllowedApp is one legacy grant at the profile configuration boundary
// (an unbranded id admitted by the Config schema).
type CuaAllowedApp struct {
	ID             string `json:"id"`
	Name           string `json:"name"`
	ExecutablePath string `json:"executablePath,omitempty"`
	IconPath       string `json:"iconPath,omitempty"`
}

// CuaConfig is the native executable and per-operation resource bounds.
// Providers embed it in their own configuration struct.
type CuaConfig struct {
	// RequireSystemInputApproval asks once per live Session before
	// explicitly requested system keyboard or mouse input.
	RequireSystemInputApproval bool `json:"requireSystemInputApproval"`
	// AgentPreset is the preset receiving raw cua; every other Agent, with
	// or without a preset, receives cua_run_code while its program services
	// are available. False registers raw cua globally.
	AgentPreset CuaAgentPreset `json:"agentPreset"`
	// StandaloneRunCode is the dedicated persistent program limits,
	// independent of the profile's PTC runtime.
	StandaloneRunCode CuaStandaloneRunCodeConfig `json:"standaloneRunCode"`
	// ScreenshotTarget is the fixed request-image target for screenshots.
	// Omission resolves the target from the Agent's model route and refuses
	// capture when that route declares no image input.
	ScreenshotTarget *CuaScreenshotTargetConfig `json:"screenshotTarget,omitempty"`
	// AllowedApps are legacy grants imported once into profile-scoped
	// storage; later edits are ignored.
	AllowedApps []CuaAllowedApp `json:"allowedApps"`
	// HelperPath is the provider's native executable; omission prepares the
	// package-owned application.
	HelperPath string `json:"helperPath,omitempty"`
	// BuildTimeoutMs is the maximum time for native component preparation.
	BuildTimeoutMs float64 `json:"buildTimeoutMs"`
	// TimeoutMs is the deadline for one native operation, including capture
	// and AX traversal.
	TimeoutMs float64 `json:"timeoutMs"`
	// ConnectTimeoutMs is the maximum time to connect to or start the
	// shared native helper.
	ConnectTimeoutMs float64 `json:"connectTimeoutMs"`
	// ScreenshotTimeoutMs is the screenshot deadline including time queued
	// behind other native operations.
	ScreenshotTimeoutMs float64 `json:"screenshotTimeoutMs"`
	// AxTimeoutMs is the deadline for each individual Accessibility system call.
	AxTimeoutMs float64 `json:"axTimeoutMs"`
	// MaxResponseBytes is the maximum bytes retained for one helper response frame.
	MaxResponseBytes float64 `json:"maxResponseBytes"`
	// MaxAppMatches is the maximum matches when a search query is provided.
	MaxAppMatches float64 `json:"maxAppMatches"`
	// MaxClipboardBytes is the provider-specific clipboard byte limit for paste.
	MaxClipboardBytes float64 `json:"maxClipboardBytes"`
	// PasteReadTimeoutMs is the provider-specific paste wait budget.
	PasteReadTimeoutMs float64 `json:"pasteReadTimeoutMs"`
	// MaxRequestBytes is the maximum UTF-8 bytes admitted for one helper request frame.
	MaxRequestBytes float64 `json:"maxRequestBytes"`
	// DragDurationMs is the duration of one same-window drag.
	DragDurationMs float64 `json:"dragDurationMs"`
	// MaxClickHoldMs is the maximum explicitly requested mouse-button hold;
	// zero allows immediate release only.
	MaxClickHoldMs float64 `json:"maxClickHoldMs"`
	// DragSteps is the number of movement segments dispatched during a drag.
	DragSteps float64 `json:"dragSteps"`
	// TextEventIntervalMs is the delay after each Unicode key-down or key-up event.
	TextEventIntervalMs float64 `json:"textEventIntervalMs"`
	// GraceMs is the native connection cleanup, socket-write and launcher
	// termination budget.
	GraceMs float64 `json:"graceMs"`
	// MaxElements is the default node limit when an accessibility read omits maxElements.
	MaxElements float64 `json:"maxElements"`
	// MaxDepth is the default depth limit when an accessibility read omits maxDepth.
	MaxDepth float64 `json:"maxDepth"`
}

// ParseCuaConfig validates a partial configuration with CuaConfigSchema and
// fills defaults; nil is `{}`.
func ParseCuaConfig(value any) (CuaConfig, error) {
	if value == nil {
		value = map[string]any{}
	}
	return schemastery.Parse[CuaConfig](CuaConfigSchema, value)
}
