// Port of DSH packages/core/system-prompt/src/index.ts.
//
// Registry for ordered system sections, dynamic context, tool schemas, and
// prompt variables.

package systemprompt

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"unicode/utf16"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/scope"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sp "github.com/zeokeel/zeokeel/packages/session/session-projection"
	"github.com/zeokeel/zeokeel/third_party/schemastery"

	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
)

// ServiceName is the Cordis service name (`ctx.systemPrompt`).
const ServiceName = "systemPrompt"

// Key is the `systemPrompt` service.
var Key = cordis.NewServiceKey[*SystemPrompt](ServiceName)

// Events (DSH `interface Events`).
const (
	// EventAssemble is the scope-filtered presentation waterfall over
	// assembled sections, contexts, and variables. Register with OnAssemble.
	EventAssemble = "system-prompt/assemble"
	// EventChange is emitted when any prompt provider changes (unfiltered).
	EventChange = "system-prompt/change"
)

// AssembleContext is the merge-extensible context for one prompt assembly.
type AssembleContext struct {
	// Session receives system updates; nil produces a registry-only presentation.
	Session *session.Session
	// Scope selects the providers and waterfall listeners that participate;
	// nil means only global providers and subject-less listeners.
	Scope scope.ScopeKey
	// Signal is the explicit control signal of the turn that requested this
	// assembly, when any (DSH `signal`). It controls only this request and must
	// not be retained to control later turns; nil outside a requesting turn.
	Signal context.Context
	// Extra carries plugin-defined assembly fields.
	Extra map[string]any
}

// TextProvider is a text evaluated with one assembly's context.
type TextProvider func(context *AssembleContext) string

// PromptSection is one contributed section of the system prompt.
type PromptSection struct {
	// Name is the logical source name; the nearest scope and latest
	// registration in that scope win.
	Name string
	// Order: sections are concatenated in ascending order; equal orders use
	// code-unit name order.
	Order int
	// Text is the static text (used when TextFunc is nil).
	Text string
	// TextFunc is evaluated with the assembly's context while effective.
	TextFunc TextProvider
	// Interpolate (nil = true) says whether to interpolate prompt variables.
	Interpolate *bool
	// Complete treats this contribution as the complete system prompt.
	Complete bool
	// Replacement is the optional notice before changed text.
	Replacement *string
	// Retirement is the literal notice sent when no visible registration remains.
	Retirement *string
}

func (s *PromptSection) text(context *AssembleContext) string {
	if s.TextFunc != nil {
		return s.TextFunc(context)
	}
	return s.Text
}

// sectionRegistration is a live registration shared with the Sessions that
// captured its definition.
type sectionRegistration struct {
	definition PromptSection
	retire     bool
	// disposedAt is -1 while live; otherwise the service-local disposal order.
	disposedAt int
}

// PromptContext is dynamic model context materialized as a durable
// user-role snapshot.
type PromptContext struct {
	// Name is unique — a duplicate registration fails.
	Name string
	// Order: contexts are joined in ascending order.
	Order    int
	Text     string
	TextFunc TextProvider
	// Interpolate (nil = true).
	Interpolate *bool
	// Required keeps this operational context when optional runtime context is disabled.
	Required bool
}

// AssembledSection is one section of an assembly with its text resolved.
type AssembledSection struct {
	Complete    bool
	Replacement *string
	Retire      bool
	Order       int
	Name        string
	Text        string
	Interpolate *bool
}

// AssembledContext is one resolved dynamic context contribution.
type AssembledContext struct {
	Name        string
	Text        string
	Interpolate *bool
}

// ToolProviderResult is the tool schemas visible in one assembly and their
// pre-restriction name set.
type ToolProviderResult struct {
	Schemas []llm.ToolSchema
	// KnownNames is the pre-restriction name universe (nil = Schemas' names).
	KnownNames []string
	// Err fails the assembly (DSH: the provider threw), e.g. the tools
	// service has no available root registry.
	Err error
}

// ToolProvider contributes tool schemas to one assembly.
type ToolProvider func(context *AssembleContext) ToolProviderResult

// VariableProvider is one prompt variable value; ok=false is `undefined`.
type VariableProvider func(context *AssembleContext) (value string, ok bool)

// PromptPresentation is the prompt text contributions that the assembly
// waterfall may transform. Variables maps a name to its value (nil =
// undefined); VariableNames keeps registration order for diagnostics.
type PromptPresentation struct {
	Sections      []AssembledSection
	Contexts      []AssembledContext
	Variables     map[string]*string
	VariableNames []string
}

// SystemUpdate is one `system/message` write admitting captured sections.
type SystemUpdate struct {
	Message llm.Message
	Intent  session.SurfaceIntent
}

// PromptAssembly is the completed model inputs: the presentation plus tool
// declarations in canonical order.
type PromptAssembly struct {
	PromptPresentation
	// SystemUpdates compares the captured sections with the Session's
	// committed state at the time of the call; append the returned writes in
	// order before each model attempt.
	SystemUpdates func(retry bool) ([]SystemUpdate, error)
	Tools         []llm.ToolSchema
}

var sectionOrders = map[string]int{
	"HARNESS_IDENTITY":            -1000,
	"DEPLOYMENT_PERSONA_PREFIX":   0,
	"PLAN_POLICY":                 500,
	"TEAM_POLICY":                 600,
	"PTC_ONLY":                    800,
	"FILE_REFERENCE":              900,
	"TOOL_BASH":                   1000,
	"TOOL_PWSH":                   1010,
	"TOOL_READ":                   1100,
	"TOOL_WRITE":                  1200,
	"TOOL_EDIT":                   1300,
	"TOOL_APPLY_PATCH":            1350,
	"TOOL_GLOB":                   1400,
	"TOOL_GREP":                   1500,
	"TOOL_JOBS":                   1600,
	"TOOL_PTY":                    1700,
	"TOOL_PTY_PANEL":              1710,
	"TOOL_WEB_SEARCH":             2000,
	"TOOL_WEB_FETCH":              2100,
	"TOOL_LSP":                    2200,
	"TOOL_SESSION_QUERY":          2300,
	"TOOL_GOAL":                   2400,
	"TOOL_SCHEDULE":               2500,
	"TOOL_WORKFLOW":               2600,
	"TOOL_RALPH":                  2700,
	"TOOL_SUBAGENT":               2800,
	"TOOL_REPORT":                 2900,
	"TOOL_COMPUTER_USE":           3000,
	"MCP_SERVERS":                 3100,
	"TOOLS_SDK":                   5000,
	"DELIVERABLE_FILE_REFERENCES": 9000,
	"STRUCTURED_OUTPUT":           9900,
	"HARNESS_SOURCE":              10000,
	"WEB_SURFACE":                 10100,
	"DEPLOYMENT_PERSONA_SUFFIX":   10200,
}

var contextOrders = map[string]int{
	"WORKING_DIRECTORY":   100,
	"SANDBOX_POLICY":      110,
	"APPROVAL_POLICY":     115,
	"SUBAGENT_DELEGATION": 120,
	"HARNESS_SOURCE":      200,
	"WEB_SURFACE":         210,
	"PLUGIN_CLIS":         220,
}

// PersonaPrefixSection is the persona prefix name for deployment defaults
// and ordinary scoped section overrides.
const PersonaPrefixSection = "deployment:persona-prefix"

// PersonaSuffixSection is the persona suffix name.
const PersonaSuffixSection = "deployment:persona-suffix"

// ToolOrderRest is the reserved Config.ToolOrder marker for unlisted tools.
const ToolOrderRest = "<unlisted-tools>"

// variableName: valid variable names.
var variableName = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

// groupAt: a complete `{{...}}` reference group at the scan position.
var groupAt = regexp.MustCompile(`^\{\{([^{}]*)\}\}`)

const variableNameSource = "/^[a-z][a-z0-9_]*$/"

func validateToolOrder(toolOrder []string) ([]string, error) {
	if toolOrder == nil {
		return nil, nil
	}
	seen := map[string]bool{}
	for _, name := range toolOrder {
		if seen[name] {
			return nil, fmt.Errorf("toolOrder lists %q more than once", name)
		}
		seen[name] = true
	}
	if !seen[ToolOrderRest] {
		return nil, fmt.Errorf("toolOrder must contain the %q rest entry (where unlisted tools are inserted)", ToolOrderRest)
	}
	return toolOrder, nil
}

func compareToolNames(a, b llm.ToolSchema) int { return strings.Compare(a.Name, b.Name) }

// orderTools applies the configured tool order, inserting unlisted tools
// lexicographically at ToolOrderRest.
func orderTools(tools []llm.ToolSchema, toolOrder []string, knownNames map[string]bool) ([]llm.ToolSchema, error) {
	for _, tool := range tools {
		if tool.Name == ToolOrderRest {
			return nil, fmt.Errorf("tool provider returned reserved tool name %q (reserved for toolOrder's rest entry)", ToolOrderRest)
		}
	}
	if toolOrder == nil {
		slices.SortStableFunc(tools, compareToolNames)
		return tools, nil
	}
	var unknown []string
	for _, name := range toolOrder {
		if name != ToolOrderRest && !knownNames[name] {
			unknown = append(unknown, fmt.Sprintf("%q", name))
		}
	}
	if len(unknown) > 0 {
		known := make([]string, 0, len(knownNames))
		for name := range knownNames {
			known = append(known, name)
		}
		sort.Strings(known)
		list := strings.Join(known, ", ")
		if list == "" {
			list = "(none)"
		}
		plural := ""
		if len(unknown) > 1 {
			plural = "s"
		}
		return nil, fmt.Errorf("toolOrder lists unregistered tool%s %s; known tools: %s", plural, strings.Join(unknown, ", "), list)
	}
	listed := map[string]bool{}
	for _, name := range toolOrder {
		listed[name] = true
	}
	var rest []llm.ToolSchema
	for _, tool := range tools {
		if !listed[tool.Name] {
			rest = append(rest, tool)
		}
	}
	slices.SortStableFunc(rest, compareToolNames)
	out := []llm.ToolSchema{}
	for _, name := range toolOrder {
		if name == ToolOrderRest {
			out = append(out, rest...)
			continue
		}
		for _, tool := range tools {
			if tool.Name == name {
				out = append(out, tool)
			}
		}
	}
	return out, nil
}

func compareSections(aOrder int, aName string, bOrder int, bName string) int {
	if aOrder != bOrder {
		if aOrder < bOrder {
			return -1
		}
		return 1
	}
	return strings.Compare(aName, bName)
}

// Config is the plugin config: the deployment-authored fragment of the
// system prompt.
type Config struct {
	IncludeHarnessIdentity bool     `json:"includeHarnessIdentity"`
	IncludeRuntimeContext  bool     `json:"includeRuntimeContext"`
	PersonaPrefix          string   `json:"personaPrefix"`
	PersonaSuffix          string   `json:"personaSuffix"`
	ToolOrder              []string `json:"toolOrder"`
}

// ConfigSchema is the DSH `SystemPrompt.Config` schema.
var ConfigSchema = schemastery.Object(
	schemastery.Field("includeHarnessIdentity", schemastery.Boolean().Default(true)),
	schemastery.Field("includeRuntimeContext", schemastery.Boolean().Default(true)),
	schemastery.Field("personaPrefix", schemastery.String().Default("")),
	schemastery.Field("personaSuffix", schemastery.String().Default("")),
	// Preserve omission because an explicit empty order lacks the rest marker.
	// DSH writes `.default(undefined)`: no `default` key on the wire, and an
	// omitted order stays absent instead of materializing as an empty list.
	schemastery.Field("toolOrder", schemastery.Array(schemastery.String()).DefaultUndefined()),
)

func isTrue(value *bool) bool { return value == nil || *value }

// RenderPrompt interpolates strict `{{variable}}` references, trims each
// section, drops empty text, and joins the rest with blank lines.
func RenderPrompt(assembly *PromptAssembly) (string, error) {
	var texts []string
	for i := range assembly.Sections {
		section := &assembly.Sections[i]
		if section.Retire {
			continue
		}
		text := section.Text
		if isTrue(section.Interpolate) {
			var err error
			if text, err = interpolate(section.Name, section.Text, &assembly.PromptPresentation, "section"); err != nil {
				return "", err
			}
		}
		if text = strings.TrimSpace(text); text != "" {
			texts = append(texts, text)
		}
	}
	return strings.Join(texts, "\n\n"), nil
}

// RenderContextSnapshot renders the complete dynamic context snapshot.
func RenderContextSnapshot(assembly *PromptAssembly) (string, error) {
	sections, err := RenderContextSections(assembly)
	if err != nil {
		return "", err
	}
	return JoinContextSections(sections), nil
}

// JoinContextSections is the model-facing snapshot text for an
// already-rendered section list.
func JoinContextSections(sections []llm.ContextSnapshotSection) string {
	texts := make([]string, len(sections))
	for i, section := range sections {
		texts[i] = section.Text
	}
	body := strings.Join(texts, "\n\n")
	if body == "" {
		return ""
	}
	return "Current runtime context. This snapshot supersedes earlier runtime-context snapshots.\n\n" + body
}

// RenderContextSections renders the snapshot as the named contributions it
// was assembled from.
func RenderContextSections(assembly *PromptAssembly) ([]llm.ContextSnapshotSection, error) {
	out := []llm.ContextSnapshotSection{}
	for _, entry := range assembly.Contexts {
		text := entry.Text
		if isTrue(entry.Interpolate) {
			var err error
			if text, err = interpolate(entry.Name, entry.Text, &assembly.PromptPresentation, "context"); err != nil {
				return nil, err
			}
		}
		if text != "" {
			out = append(out, llm.ContextSnapshotSection{Name: entry.Name, Text: text})
		}
	}
	return out, nil
}

func knownVariables(p *PromptPresentation) []string {
	known := []string{}
	seen := map[string]bool{}
	for _, name := range p.VariableNames {
		if _, ok := p.Variables[name]; ok && !seen[name] {
			known = append(known, name)
			seen[name] = true
		}
	}
	var extra []string
	for name := range p.Variables {
		if !seen[name] {
			extra = append(extra, name)
		}
	}
	sort.Strings(extra)
	return append(known, extra...)
}

// interpolate interpolates one section or context and attributes
// diagnostics to its owning input.
func interpolate(name, text string, p *PromptPresentation, kind string) (string, error) {
	var result strings.Builder
	last := 0
	for {
		rel := strings.Index(text[last:], "{{")
		if rel < 0 {
			break
		}
		open := last + rel
		group := groupAt.FindString(text[open:])
		if group == "" {
			// A later closing brace makes this malformed; otherwise it is literal prose.
			if strings.Contains(text[open+2:], "}}") {
				return "", fmt.Errorf("malformed prompt variable reference at \"%s…\" in %s %q (references are complete simple {{name}} groups)", sliceUnits(text[open:], 16), kind, name)
			}
			result.WriteString(text[last : open+2])
			last = open + 2
			continue
		}
		variable := group[2 : len(group)-2]
		if !variableName.MatchString(variable) {
			return "", fmt.Errorf("malformed prompt variable reference \"{{%s}}\" in %s %q (variable names match %s)", variable, kind, name, variableNameSource)
		}
		value, ok := p.Variables[variable]
		if !ok {
			known := knownVariables(p)
			list := "(none)"
			if len(known) > 0 {
				list = strings.Join(known, ", ")
			}
			return "", fmt.Errorf("unknown prompt variable \"{{%s}}\" in %s %q; registered variables: %s", variable, kind, name, list)
		}
		if value == nil {
			return "", fmt.Errorf("prompt variable \"{{%s}}\" has no value for this assembly (%s %q)", variable, kind, name)
		}
		result.WriteString(text[last:open])
		result.WriteString(*value)
		last = open + len(group)
	}
	result.WriteString(text[last:])
	return result.String(), nil
}

// sliceUnits is `text.slice(0, n)` over UTF-16 code units. Like DSH it may
// cut a surrogate pair; the lone high surrogate left at the end becomes
// U+FFFD, which is how Node encodes it on any UTF-8 boundary (stdout, files,
// IPC).
func sliceUnits(text string, n int) string {
	units := utf16.Encode([]rune(text))
	if len(units) <= n {
		return text
	}
	return string(utf16.Decode(units[:n]))
}

func resolveContext(entry *PromptContext, context *AssembleContext) AssembledContext {
	text := entry.Text
	if entry.TextFunc != nil {
		text = entry.TextFunc(context)
	}
	return AssembledContext{Name: entry.Name, Text: text, Interpolate: entry.Interpolate}
}

// promptLayer is all prompt registrations owned by one global or scoped layer.
type promptLayer struct {
	mu                        sync.Mutex
	sectionNames              []string
	sections                  map[string][]*sectionRegistration
	contexts                  *scope.NamedEntries[*PromptContext]
	runtimeContextSuppressors scope.AnonymousEntries[bool]
	toolProviders             scope.AnonymousEntries[ToolProvider]
	variables                 *scope.NamedEntries[VariableProvider]
}

func newPromptLayer(key scope.ScopeKey) (*promptLayer, error) {
	layer := &promptLayer{sections: map[string][]*sectionRegistration{}}
	layer.contexts = scope.NewNamedEntries[*PromptContext](func(name string) error {
		if key == nil {
			return fmt.Errorf("prompt context %q is already registered (for a per-agent override, register through that agent's `agent.ctx` instead)", name)
		}
		return fmt.Errorf("prompt context %q is already registered in this scope", name)
	})
	layer.variables = scope.NewNamedEntries[VariableProvider](func(name string) error {
		if key == nil {
			return fmt.Errorf("prompt variable %q is already registered (for a per-agent value, register through that agent's `agent.ctx` instead)", name)
		}
		return fmt.Errorf("prompt variable %q is already registered in this scope", name)
	})
	return layer, nil
}

// IsEmpty implements scope.ScopeLayer.
func (l *promptLayer) IsEmpty() bool {
	l.mu.Lock()
	empty := len(l.sections) == 0
	l.mu.Unlock()
	return empty && l.contexts.IsEmpty() && l.runtimeContextSuppressors.IsEmpty() &&
		l.toolProviders.IsEmpty() && l.variables.IsEmpty()
}

type layerSection struct {
	name          string
	registrations []*sectionRegistration
}

func (l *promptLayer) sectionEntries() []layerSection {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := make([]layerSection, 0, len(l.sectionNames))
	for _, name := range l.sectionNames {
		out = append(out, layerSection{name: name, registrations: slices.Clone(l.sections[name])})
	}
	return out
}

// SystemPrompt is the registry service for the prompt inputs assembled
// before each model step.
type SystemPrompt struct {
	ctx       cordis.Context
	layers    *scope.ScopedLayers[*promptLayer]
	toolOrder []string
	admission *sp.ProjectionHandle[*SectionAdmissions]

	mu              sync.Mutex
	retirementOrder int
	sessionSources  map[*session.Session]map[string][]*sectionRegistration
	sessionOrder    map[*session.Session][]string
}

// NewSystemPrompt creates the service on ctx: it registers the configured
// harness identity and persona sections, the runtime-context suppressor,
// and the `systemSections` admission projection (DSH constructor +
// `Service.init`).
func NewSystemPrompt(ctx cordis.Context, config Config) (*SystemPrompt, error) {
	toolOrder, err := validateToolOrder(config.ToolOrder)
	if err != nil {
		return nil, err
	}
	p := &SystemPrompt{
		ctx:            ctx,
		toolOrder:      toolOrder,
		sessionSources: map[*session.Session]map[string][]*sectionRegistration{},
		sessionOrder:   map[*session.Session][]string{},
	}
	p.layers, err = scope.NewScopedLayers(newPromptLayer, func() error {
		ctx.Emit(EventChange)
		return nil
	})
	if err != nil {
		return nil, err
	}
	// Keep harness-owned openers independent of the selected loop plugin.
	if config.IncludeHarnessIdentity {
		if _, err := p.Section(ctx, PromptSection{
			Name: "harness:identity", Order: p.GetSectionOrder("HARNESS_IDENTITY"),
			Text: "You are an AI agent powered by DeepSeek Harness.",
		}); err != nil {
			return nil, err
		}
	}
	if _, err := p.Section(ctx, PromptSection{Name: PersonaPrefixSection, Order: p.GetSectionOrder("DEPLOYMENT_PERSONA_PREFIX"), Text: config.PersonaPrefix}); err != nil {
		return nil, err
	}
	if _, err := p.Section(ctx, PromptSection{Name: PersonaSuffixSection, Order: p.GetSectionOrder("DEPLOYMENT_PERSONA_SUFFIX"), Text: config.PersonaSuffix}); err != nil {
		return nil, err
	}
	if !config.IncludeRuntimeContext {
		if _, err := p.SuppressRuntimeContext(ctx); err != nil {
			return nil, err
		}
	}
	p.admission, err = sp.Register(ctx, SectionAdmissionsDefinition)
	if err != nil {
		return nil, err
	}
	if _, err := session.OnDisposed(ctx, func(s *session.Session) {
		p.mu.Lock()
		delete(p.sessionSources, s)
		delete(p.sessionOrder, s)
		p.mu.Unlock()
	}); err != nil {
		return nil, err
	}
	return p, nil
}

// Plugin mounts SystemPrompt as `systemPrompt` (inject sessionProjections).
type Plugin struct{}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return ServiceName }

// Inject implements the DSH `static inject`.
func (*Plugin) Inject() []string { return []string{sp.ServiceName} }

// ConfigSchema implements cordis.PluginConfigSchema.
func (*Plugin) ConfigSchema() cordis.ConfigSchema { return ConfigSchema }

// Activate implements cordis.Plugin.
func (*Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	config := Config{IncludeHarnessIdentity: true, IncludeRuntimeContext: true}
	if value != nil {
		if err := schemastery.Decode(value, &config); err != nil {
			return err
		}
		// `.default(undefined)`: an omitted order stays omitted (Schemastery
		// fills arrays with []).
		if raw, ok := sf.Members(value); !ok || raw["toolOrder"] == nil {
			config.ToolOrder = nil
		}
	}
	service, err := NewSystemPrompt(ctx, config)
	if err != nil {
		return err
	}
	_, err = ctx.Provide(Key, service)
	return err
}

// Section registers a section on owner's fiber; the nearest scope wins,
// then the latest registration within that scope. Disposal reveals the next
// live definition. Retirement is admitted only after no registration
// remains in the visible scope chain.
func (p *SystemPrompt) Section(owner cordis.Context, section PromptSection) (*cordis.Disposer, error) {
	if section.Retirement != nil && strings.TrimSpace(*section.Retirement) == "" {
		return nil, fmt.Errorf("retirement for prompt section %q requires nonempty literal text", section.Name)
	}
	registration := &sectionRegistration{definition: section, disposedAt: -1}
	return p.layers.Effect(owner, func(layer *promptLayer) (func(), error) {
		layer.mu.Lock()
		if _, ok := layer.sections[section.Name]; !ok {
			layer.sectionNames = append(layer.sectionNames, section.Name)
		}
		layer.sections[section.Name] = append(layer.sections[section.Name], registration)
		layer.mu.Unlock()
		return func() {
			p.mu.Lock()
			registration.disposedAt = p.retirementOrder
			p.retirementOrder++
			p.mu.Unlock()
			layer.mu.Lock()
			defer layer.mu.Unlock()
			registrations := slices.DeleteFunc(slices.Clone(layer.sections[section.Name]), func(r *sectionRegistration) bool { return r == registration })
			if len(registrations) == 0 {
				delete(layer.sections, section.Name)
				layer.sectionNames = slices.DeleteFunc(layer.sectionNames, func(n string) bool { return n == section.Name })
			} else {
				layer.sections[section.Name] = registrations
			}
		}, nil
	}, scope.EffectOptions{Label: "systemPrompt.section()"})
}

// GetSectionOrder resolves the centrally owned placement of a repository
// prompt section (panics on an unknown name, a DSH compile-time error).
func (p *SystemPrompt) GetSectionOrder(name string) int {
	order, ok := sectionOrders[name]
	if !ok {
		panic(fmt.Sprintf("systemPrompt: unknown section order %q", name))
	}
	return order
}

// GetContextOrder resolves the centrally owned placement of a repository
// runtime context.
func (p *SystemPrompt) GetContextOrder(name string) int {
	order, ok := contextOrders[name]
	if !ok {
		panic(fmt.Sprintf("systemPrompt: unknown context order %q", name))
	}
	return order
}

// Context registers ordered dynamic context in owner's scope. Scoped entries
// shadow global entries with the same name.
func (p *SystemPrompt) Context(owner cordis.Context, entry PromptContext) (*cordis.Disposer, error) {
	return p.layers.Effect(owner, func(layer *promptLayer) (func(), error) {
		return layer.contexts.Insert(entry.Name, &entry)
	}, scope.EffectOptions{Label: "systemPrompt.context()"})
}

// SuppressRuntimeContext suppresses optional dynamic runtime-context
// contributions in owner's scope.
func (p *SystemPrompt) SuppressRuntimeContext(owner cordis.Context) (*cordis.Disposer, error) {
	return p.layers.Effect(owner, func(layer *promptLayer) (func(), error) {
		return layer.runtimeContextSuppressors.Append(true), nil
	}, scope.EffectOptions{Label: "systemPrompt.suppressRuntimeContext()"})
}

// Tools registers a tool-schema provider in owner's scope.
func (p *SystemPrompt) Tools(owner cordis.Context, provider ToolProvider) (*cordis.Disposer, error) {
	return p.layers.Effect(owner, func(layer *promptLayer) (func(), error) {
		return layer.toolProviders.Append(provider), nil
	}, scope.EffectOptions{Label: "systemPrompt.tools()"})
}

// Variable registers a prompt variable in owner's scope. Scoped values
// shadow globals; invalid or duplicate names fail.
func (p *SystemPrompt) Variable(owner cordis.Context, name string, provider VariableProvider) (*cordis.Disposer, error) {
	if !variableName.MatchString(name) {
		return nil, fmt.Errorf("invalid prompt variable name %q (must match %s)", name, variableNameSource)
	}
	return p.layers.Effect(owner, func(layer *promptLayer) (func(), error) {
		return layer.variables.Insert(name, provider)
	}, scope.EffectOptions{Label: "systemPrompt.variable()"})
}

func (p *SystemPrompt) visibleLayers(key scope.ScopeKey) []*promptLayer {
	return append([]*promptLayer{p.layers.Global}, p.layers.ChainLayers(key)...)
}

func (p *SystemPrompt) runtimeContextSuppressed(key scope.ScopeKey) bool {
	for _, layer := range p.visibleLayers(key) {
		if !layer.runtimeContextSuppressors.IsEmpty() {
			return true
		}
	}
	return false
}

// RefreshContext refreshes accepted registered runtime facts for request
// admission. Contexts added only by the assembly waterfall retain their
// accepted values; current suppression removes optional contexts, and
// missing required registrations are restored in registry order.
func (p *SystemPrompt) RefreshContext(assembly *PromptAssembly, context *AssembleContext) *PromptAssembly {
	if context == nil {
		context = &AssembleContext{}
	}
	providers := scope.Merge(p.layers, context.Scope, func(layer *promptLayer) *scope.NamedEntries[*PromptContext] { return layer.contexts })
	suppressed := p.runtimeContextSuppressed(context.Scope)
	var requiredNames []string
	required := map[string]bool{}
	for _, name := range providers.Names {
		if providers.Values[name].Required {
			requiredNames = append(requiredNames, name)
			required[name] = true
		}
	}
	contexts := []AssembledContext{}
	for _, accepted := range assembly.Contexts {
		provider, ok := providers.Values[accepted.Name]
		delete(required, accepted.Name)
		if suppressed && (!ok || !provider.Required) {
			continue
		}
		if !ok {
			contexts = append(contexts, accepted)
		} else {
			contexts = append(contexts, resolveContext(provider, context))
		}
	}
	for _, name := range requiredNames {
		if !required[name] {
			continue
		}
		provider := providers.Values[name]
		index := slices.IndexFunc(contexts, func(entry AssembledContext) bool {
			next, ok := providers.Values[entry.Name]
			return ok && next.Order > provider.Order
		})
		if index < 0 {
			index = len(contexts)
		}
		contexts = slices.Insert(contexts, index, resolveContext(provider, context))
	}
	out := *assembly
	out.Contexts = contexts
	return &out
}

// assembleResult carries one waterfall value through the kernel.
type assembleResult struct {
	presentation *PromptPresentation
	err          error
}

// AssembleListener is one `system-prompt/assemble` waterfall middleware.
type AssembleListener func(c context.Context, assembly *PromptPresentation, actx *AssembleContext, next func() (*PromptPresentation, error)) (*PromptPresentation, error)

// OnAssemble registers a scope-filtered `system-prompt/assemble` waterfall
// listener on ctx: scoped listeners receive only that scope's assemblies.
func OnAssemble(ctx cordis.Context, listener AssembleListener) (*cordis.Disposer, error) {
	return OnAssembleWithOptions(ctx, cordis.EventOptions{}, listener)
}

// OnAssembleWithOptions is OnAssemble with Cordis listener options
// (`{ prepend: true }` places the listener before existing ones).
func OnAssembleWithOptions(ctx cordis.Context, options cordis.EventOptions, listener AssembleListener) (*cordis.Disposer, error) {
	return ctx.OnWaterfallAsyncWithOptions(EventAssemble, options, func(c context.Context, args []cordis.Value, next *cordis.AsyncWaterfallNext) cordis.Value {
		if len(args) < 3 {
			return next.Next()
		}
		if carrier, ok := args[0].(*scope.Scoped); ok && carrier != nil && !carrier.Filter(ctx) {
			return next.Next()
		}
		assembly, _ := args[1].(*PromptPresentation)
		actx, _ := args[2].(*AssembleContext)
		presentation, err := listener(c, assembly, actx, func() (*PromptPresentation, error) {
			result, _ := next.Next().(assembleResult)
			return result.presentation, result.err
		})
		return assembleResult{presentation: presentation, err: err}
	})
}

// Assemble assembles global and scoped providers, detaches tool parameters,
// applies canonical ordering, then runs the presentation waterfall. An
// effective complete section is restored afterwards as the sole prompt
// section; tool declarations stay provider-owned. c is the explicit control
// signal of this assembly.
func (p *SystemPrompt) Assemble(c context.Context, actx *AssembleContext) (*PromptAssembly, error) {
	if actx == nil {
		actx = &AssembleContext{}
	}
	if c == nil {
		c = context.Background()
	}
	key := actx.Scope
	s := actx.Session

	// Committed names and provider values are captured before the waterfall can yield.
	var committed *SectionAdmissions
	if s != nil {
		committed = p.admission.StateOf(s)
	}
	visibleLayers := p.visibleLayers(key)

	p.mu.Lock()
	var retained map[string][]*sectionRegistration
	var retainedOrder []string
	if s != nil {
		retained = p.sessionSources[s]
		retainedOrder = p.sessionOrder[s]
	}
	if retained == nil {
		retained = map[string][]*sectionRegistration{}
	}

	// Outer scopes are visited first; later registrations replace the effective definition.
	type effective struct {
		section PromptSection
		retire  bool
	}
	var sectionNames []string
	sectionByName := map[string]effective{}
	setSection := func(name string, value effective) {
		if _, ok := sectionByName[name]; !ok {
			sectionNames = append(sectionNames, name)
		}
		sectionByName[name] = value
	}
	var visibleNames []string
	visible := map[string][]*sectionRegistration{}
	for _, layer := range visibleLayers {
		for _, entry := range layer.sectionEntries() {
			if _, ok := visible[entry.name]; !ok {
				visibleNames = append(visibleNames, entry.name)
			}
			visible[entry.name] = append(slices.Clone(visible[entry.name]), entry.registrations...)
			for _, registration := range entry.registrations {
				setSection(entry.name, effective{section: registration.definition})
			}
		}
	}
	for _, name := range visibleNames {
		if _, ok := retained[name]; !ok {
			retainedOrder = append(retainedOrder, name)
		}
		retained[name] = visible[name]
	}

	admitted := map[string]bool{}
	if committed != nil {
		for _, section := range committed.Sections {
			admitted[section.Name] = true
		}
	}
	for _, name := range slices.Clone(retainedOrder) {
		var retired *PromptSection
		lastDisposal := -1
		for _, registration := range retained[name] {
			if registration.disposedAt < 0 {
				// Any live owner keeps the logical source active.
				retired = nil
				break
			}
			if registration.disposedAt > lastDisposal {
				definition := registration.definition
				retired = &definition
				lastDisposal = registration.disposedAt
			}
		}
		if retired == nil {
			continue
		}
		if !admitted[name] {
			delete(retained, name)
			retainedOrder = slices.DeleteFunc(retainedOrder, func(n string) bool { return n == name })
			continue
		}
		notice := fmt.Sprintf("The earlier instructions from %s no longer apply.", name)
		if retired.Retirement != nil {
			notice = *retired.Retirement
		}
		literal := false
		setSection(name, effective{section: PromptSection{Name: name, Order: retired.Order, Text: notice, Interpolate: &literal}, retire: true})
	}
	if s != nil {
		p.sessionSources[s] = retained
		p.sessionOrder[s] = retainedOrder
	}
	p.mu.Unlock()

	runtimeContextSuppressed := false
	for _, layer := range visibleLayers {
		if !layer.runtimeContextSuppressors.IsEmpty() {
			runtimeContextSuppressed = true
		}
	}
	variables := map[string]*string{}
	var variableNames []string
	for _, layer := range visibleLayers {
		for name, provider := range layer.variables.Entries() {
			if _, ok := variables[name]; !ok {
				variableNames = append(variableNames, name)
			}
			if value, ok := provider(actx); ok {
				variables[name] = &value
			} else {
				variables[name] = nil
			}
		}
	}
	contextByName := scope.Merge(p.layers, key, func(layer *promptLayer) *scope.NamedEntries[*PromptContext] { return layer.contexts })

	// Keep all declared names for order validation, including tools restricted from this step.
	var collected []llm.ToolSchema
	knownNames := map[string]bool{}
	for _, layer := range visibleLayers {
		for provider := range layer.toolProviders.Values() {
			result := provider(actx)
			if result.Err != nil {
				return nil, result.Err
			}
			names := result.KnownNames
			for _, schema := range result.Schemas {
				collected = append(collected, llm.ToolSchema{
					Name: schema.Name, Description: schema.Description,
					Parameters: slices.Clone(schema.Parameters), DeferLoading: schema.DeferLoading,
				})
				if result.KnownNames == nil {
					names = append(names, schema.Name)
				}
			}
			for _, name := range names {
				knownNames[name] = true
			}
		}
	}

	definitions := make([]effective, 0, len(sectionNames))
	for _, name := range sectionNames {
		definitions = append(definitions, sectionByName[name])
	}
	slices.SortStableFunc(definitions, func(a, b effective) int {
		return compareSections(a.section.Order, a.section.Name, b.section.Order, b.section.Name)
	})
	var completeNames []string
	for _, definition := range definitions {
		if definition.section.Complete {
			completeNames = append(completeNames, fmt.Sprintf("%q", definition.section.Name))
		}
	}
	if len(completeNames) > 1 {
		return nil, fmt.Errorf("multiple complete prompt sections are active: %s", strings.Join(completeNames, ", "))
	}
	sections := []AssembledSection{}
	var completeSection *AssembledSection
	for _, definition := range definitions {
		section := definition.section
		assembled := AssembledSection{
			Name: section.Name, Order: section.Order, Text: section.text(actx),
			Interpolate: section.Interpolate, Replacement: section.Replacement,
			Retire: definition.retire, Complete: section.Complete,
		}
		if section.Complete {
			copied := assembled
			completeSection = &copied
		}
		sections = append(sections, assembled)
	}
	tools, err := orderTools(collected, p.toolOrder, knownNames)
	if err != nil {
		return nil, err
	}
	var contextEntries []*PromptContext
	for _, name := range contextByName.Names {
		entry := contextByName.Values[name]
		if !runtimeContextSuppressed || entry.Required {
			contextEntries = append(contextEntries, entry)
		}
	}
	slices.SortStableFunc(contextEntries, func(a, b *PromptContext) int { return a.Order - b.Order })
	contexts := []AssembledContext{}
	for _, entry := range contextEntries {
		contexts = append(contexts, resolveContext(entry, actx))
	}
	assembly := &PromptPresentation{Sections: sections, Contexts: contexts, Variables: variables, VariableNames: variableNames}
	raw := p.ctx.WaterfallAsync(c, EventAssemble, []cordis.Value{scope.ScopeTarget(p, key), assembly, actx},
		func(context.Context, []cordis.Value) cordis.Value { return assembleResult{presentation: assembly} })
	result, _ := raw.(assembleResult)
	if result.err != nil {
		return nil, result.err
	}
	transformed := result.presentation
	if transformed == nil {
		return nil, errors.New("system-prompt/assemble listener returned no presentation")
	}

	presentation := *transformed
	presentation.Sections = slices.Clone(transformed.Sections)
	slices.SortStableFunc(presentation.Sections, func(a, b AssembledSection) int {
		return compareSections(a.Order, a.Name, b.Order, b.Name)
	})
	if completeSection != nil {
		// A registered complete prompt cannot be altered or supplemented by middleware.
		presentation.Sections = []AssembledSection{*completeSection}
	}
	if runtimeContextSuppressed {
		requiredNames := map[string]bool{}
		for _, name := range contextByName.Names {
			if contextByName.Values[name].Required {
				requiredNames[name] = true
			}
		}
		filtered := []AssembledContext{}
		for _, entry := range transformed.Contexts {
			if requiredNames[entry.Name] {
				filtered = append(filtered, entry)
			}
		}
		presentation.Contexts = filtered
	}

	if s == nil {
		return &PromptAssembly{PromptPresentation: presentation, Tools: tools, SystemUpdates: func(bool) ([]SystemUpdate, error) { return []SystemUpdate{}, nil }}, nil
	}
	rendered := make([]RenderedSection, 0, len(presentation.Sections))
	for _, section := range presentation.Sections {
		text := section.Text
		if isTrue(section.Interpolate) {
			if text, err = interpolate(section.Name, section.Text, &presentation, "section"); err != nil {
				return nil, err
			}
		}
		if section.Retire {
			rendered = append(rendered, RenderedSection{Kind: "retired", Name: section.Name, Order: section.Order, Notice: strings.TrimSpace(text), Complete: section.Complete})
			continue
		}
		var replacement *string
		if section.Replacement != nil {
			trimmed := strings.TrimSpace(*section.Replacement)
			replacement = &trimmed
		}
		rendered = append(rendered, RenderedSection{
			Kind: "active", Name: section.Name, Order: section.Order, Text: strings.TrimSpace(text),
			Replacement: replacement, Complete: section.Complete,
		})
	}
	if err := AssertDistinctSections(rendered); err != nil {
		return nil, err
	}
	return &PromptAssembly{PromptPresentation: presentation, Tools: tools, SystemUpdates: func(retry bool) ([]SystemUpdate, error) {
		return p.systemUpdates(s, rendered, retry), nil
	}}, nil
}

// systemUpdates are the writes that bring a Session's committed sections to
// one assembly's captured sections.
func (p *SystemPrompt) systemUpdates(s *session.Session, sections []RenderedSection, retry bool) []SystemUpdate {
	state := p.admission.StateOf(s)
	// System changes that another writer logs between attempts wait for the next assembly.
	if retry && !state.NeedsRebuild {
		return []SystemUpdate{}
	}
	admission := AssembleSystemAdmission(state, sections)
	surface := s.Surface()
	if admission.Kind == "append" {
		// The first commitment reserves a system head even without instructions.
		messages := admission.Messages
		if len(messages) == 0 && len(surface.Nodes()) == 0 {
			messages = []llm.Message{parts().message(false, false)}
		}
		updates := make([]SystemUpdate, len(messages))
		for i, message := range messages {
			updates[i] = SystemUpdate{Message: message, Intent: session.SurfaceIntent{SurfaceOp: session.AppendOp}}
		}
		return updates
	}

	systemNodes := surface.SystemNodes()
	updates := []SystemUpdate{}
	if len(systemNodes) > 1 {
		for _, node := range systemNodes[1:] {
			if node.IsEmpty {
				continue
			}
			updates = append(updates, SystemUpdate{
				Message: parts().message(false, false),
				Intent:  session.SurfaceIntent{SurfaceOp: session.ReplaceOp(node.Seq, node.Seq), SourceEventSeqs: []session.SessionSeq{node.Seq}},
			})
		}
	}
	// A head reset completes recovery; write it last so interrupted cleanup stays pending.
	if len(systemNodes) == 0 {
		updates = append(updates, SystemUpdate{Message: admission.Message, Intent: session.SurfaceIntent{SurfaceOp: session.AppendOp}})
	} else {
		head := systemNodes[0]
		updates = append(updates, SystemUpdate{
			Message: admission.Message,
			Intent:  session.SurfaceIntent{SurfaceOp: session.ReplaceOp(head.Seq, head.Seq), SourceEventSeqs: []session.SessionSeq{head.Seq}},
		})
	}
	return updates
}
