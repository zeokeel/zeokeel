// Port of DSH packages/core/agent-default-model/src/index.ts.
//
// Default model selection for an Agent without a session-specific selection.

package agentdefaultmodel

import (
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"

	configeditor "github.com/zeokeel/zeokeel/packages/boot/config-editor"
	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	dshsettings "github.com/zeokeel/zeokeel/packages/settings/settings"
	"github.com/zeokeel/zeokeel/third_party/cosmokit"
	"github.com/zeokeel/zeokeel/third_party/loader"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// ServiceName is the Cordis service name (`ctx.agentDefaultModel`).
const ServiceName = "agentDefaultModel"

// Key resolves `ctx.agentDefaultModel`: the default model selection for
// Agents created without an explicit model.
var Key = cordis.NewServiceKey[*AgentDefaultModelConfig](ServiceName)

// Config is DSH's AgentDefaultModelConfig.Config schema.
var Config = schemastery.Object(
	schemastery.Field("provider", schemastery.String().Required().Volatile()),
	schemastery.Field("model", schemastery.String().Required().Volatile()),
	schemastery.Field("reasoningEffort", schemastery.String().Volatile()),
)

// PluginConfig is the decoded Config: live references to the default
// model selection supplied by plugin configuration.
type PluginConfig struct {
	// Provider is the registered provider route.
	Provider *cosmokit.Volatile `json:"provider"`
	// Model is the provider-owned model id.
	Model *cosmokit.Volatile `json:"model"`
	// ReasoningEffort is the adapter-owned reasoning effort; absent follows
	// the provider default.
	ReasoningEffort *cosmokit.Volatile `json:"reasoningEffort"`
}

func volatileString(v *cosmokit.Volatile) (string, bool) {
	if v == nil {
		return "", false
	}
	text, ok := v.Get().(string)
	return text, ok
}

// selection projects stored settings onto the Agent-facing selection type.
func selection(provider, model string, reasoningEffort *string) agent.ModelSelection {
	out := agent.ModelSelection{Provider: provider, Model: model}
	if reasoningEffort != nil {
		out.ReasoningEffort = llm.ReasoningEffortID(*reasoningEffort)
	}
	return out
}

// AgentDefaultModelConfig owns the default model selection independently of
// any Host or transport. Each operation reads the owning Config references.
type AgentDefaultModelConfig struct {
	ctx    cordis.Context
	config PluginConfig
	entry  *loader.Entry

	// saves chains saves in submission order: each save waits for the
	// previous one's completion channel.
	mu    sync.Mutex
	saves chan struct{}
}

// CurrentSelection reads the current default model selection (detached).
func (c *AgentDefaultModelConfig) CurrentSelection() agent.ModelSelection {
	provider, _ := volatileString(c.config.Provider)
	model, _ := volatileString(c.config.Model)
	var effort *string
	if value, ok := volatileString(c.config.ReasoningEffort); ok {
		effort = &value
	}
	return selection(provider, model, effort)
}

// SaveSelection saves the complete default model selection. A deployment
// without a configuration editor (or without a Loader entry) keeps its
// composition entry. Saves commit in submission order; a failed save fails
// its caller without blocking later saves.
func (c *AgentDefaultModelConfig) SaveSelection(next agent.ModelSelection) error {
	if c.entry == nil {
		return nil
	}
	editor, ok := c.ctx.Get(configeditor.Key)
	if !ok || editor == nil {
		return nil
	}
	config := map[string]any{"provider": next.Provider, "model": next.Model}
	if next.ReasoningEffort != "" {
		config["reasoningEffort"] = string(next.ReasoningEffort)
	}
	done := make(chan struct{})
	c.mu.Lock()
	previous := c.saves
	c.saves = done
	c.mu.Unlock()
	defer close(done)
	if previous != nil {
		<-previous
	}
	return editConfig(editor, c.entry, func(map[string]any, map[string]any) map[string]any { return config })
}

// editConfig is the profile write (a test seam for DSH's spy on
// configEditor.edit).
var editConfig = func(editor *configeditor.ConfigEditor, entry *loader.Entry, change configeditor.Change) error {
	return editor.Edit(entry, change)
}

// Plugin mounts AgentDefaultModelConfig.
type Plugin struct {
	entry *loader.Entry
}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return PackageName }

// ConfigSchema implements cordis.PluginConfigSchema.
func (*Plugin) ConfigSchema() cordis.ConfigSchema { return Config }

// BindEntry implements loader.EntryAware (DSH `ctx.fiber.entry`).
func (p *Plugin) BindEntry(entry *loader.Entry) { p.entry = entry }

// Activate implements cordis.Plugin.
func (p *Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	var config PluginConfig
	if err := schemastery.Decode(value, &config); err != nil {
		return err
	}
	service := &AgentDefaultModelConfig{ctx: ctx, config: config, entry: p.entry}
	if err := dshsettings.ConfigurePresentation(ctx, dshsettings.Presentation{Auto: dshsettings.Bool(false)}); err != nil {
		return err
	}
	_, err := ctx.Provide(Key, service)
	return err
}
