// Port of DSH packages/skill/tool-skill/src/index.ts: the durable session
// skill catalog, user-explicit `/name` invocation injection, and the
// model-facing `skill` loader tool.

package toolskill

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"unicode/utf16"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/eemeliyaml"
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/scope"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	workingdirectory "github.com/zeokeel/zeokeel/packages/session/working-directory"
	"github.com/zeokeel/zeokeel/packages/skill/skill"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// Name is the Cordis plugin name (DSH `name`).
const Name = "tool-skill"

// Inject is DSH `inject`.
var Inject = []string{coreagent.ServiceName, tools.ServiceName, skill.ServiceName, workingdirectory.ServiceName}

// DefaultCatalogDescriptionMaxLength is DSH DEFAULT_CATALOG_DESCRIPTION_MAX_LENGTH.
const DefaultCatalogDescriptionMaxLength = 500

// SourceKindSkillCatalog is the `skill-catalog` message source kind.
const SourceKindSkillCatalog = "skill-catalog"

// SkillCatalogEntry is one published catalog entry.
type SkillCatalogEntry struct {
	Name        string `json:"name"`
	Description string `json:"description"`
}

// SkillCatalogSource is the durable provider and item record for one
// published session skill catalog (DSH MessageSourceMap 'skill-catalog'),
// encoded in DSH's literal field order.
type SkillCatalogSource struct {
	// Kind is always "skill-catalog".
	Kind string `json:"kind"`
	// Form is always "catalog".
	Form string `json:"form"`
	// Update marks a replacement catalog rather than this session's first publication.
	Update bool `json:"update,omitempty"`
	// Entries are exactly the entries this message published, in catalog order.
	Entries []SkillCatalogEntry `json:"entries"`
	// Incomplete: some discovery failed; absence means complete.
	Incomplete bool `json:"incomplete,omitempty"`
}

// Config is the model-facing skill catalog configuration.
type Config struct {
	// CatalogDescriptionMaxLength is the maximum normalized description
	// length rendered in the session catalog; minimum 3.
	CatalogDescriptionMaxLength *float64 `json:"catalogDescriptionMaxLength"`
	// ExcludedSkills are exact skill names omitted from this tool's catalog,
	// named loads and user invocations.
	ExcludedSkills []string `json:"excludedSkills"`
}

// ConfigSchema is DSH `Config`.
var ConfigSchema = schemastery.Object(
	schemastery.Field("catalogDescriptionMaxLength", schemastery.Number().Default(float64(DefaultCatalogDescriptionMaxLength))),
	schemastery.Field("excludedSkills", schemastery.Array(schemastery.String()).Default([]any{})),
)

// Plugin registers the `skill` tool and its pre-step listeners.
type Plugin struct{}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return Name }

// Inject implements cordis.Plugin.
func (*Plugin) Inject() []string { return Inject }

// ConfigSchema implements cordis.PluginConfigSchema.
func (*Plugin) ConfigSchema() cordis.ConfigSchema { return ConfigSchema }

// Activate implements cordis.Plugin (DSH `apply`).
func (*Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	var config Config
	if value != nil {
		if err := schemastery.Decode(value, &config); err != nil {
			return err
		}
	}
	return Apply(ctx, config)
}

// skillValue is the canonical `skill` tool output.
type skillValue struct {
	Name         string                   `json:"name"`
	Provider     string                   `json:"provider"`
	ResourceBase *skill.SkillResourceBase `json:"resourceBase,omitempty"`
	Content      string                   `json:"content"`
}

type skillArgs struct {
	Name string `json:"name"`
}

func strictObject(props ...tools.ParameterProperty) tools.ValueSchemaSpec {
	return tools.ValueSchemaSpec{Type: "object", AdditionalProperties: tools.Bool(false), Properties: props}
}

func requiredString(name string) tools.ParameterProperty {
	return tools.Prop(name, tools.ValueSchemaSpec{Type: "string", Required: true})
}

func requiredConst(name, value string) tools.ParameterProperty {
	return tools.Prop(name, tools.ValueSchemaSpec{Type: "string", Required: true, Const: value})
}

// Apply registers the model-facing skill loader and its durable session
// catalog (DSH `apply`). The catalog listener shares the tool's registration
// scope: every Agent under it receives the catalog, including one whose
// scope restricts or shadows the tool.
func Apply(ctx cordis.Context, config Config) error {
	catalogDescriptionMaxLength := float64(DefaultCatalogDescriptionMaxLength)
	if config.CatalogDescriptionMaxLength != nil {
		catalogDescriptionMaxLength = *config.CatalogDescriptionMaxLength
	}
	if err := assertPositiveInteger("catalogDescriptionMaxLength", catalogDescriptionMaxLength, 3); err != nil {
		return err
	}
	maxLength := int(catalogDescriptionMaxLength)

	excludedSkills := map[string]bool{}
	for _, name := range config.ExcludedSkills {
		excludedSkills[name] = true
	}
	for _, name := range config.ExcludedSkills {
		if !skill.IsSkillName(name) {
			return fmt.Errorf("invalid excluded skill name %q", name)
		}
	}

	toolsService, ok := cordis.Get(ctx, tools.Key)
	if !ok {
		return fmt.Errorf("tool-skill: tools service is unavailable")
	}
	skills, ok := cordis.Get(ctx, skill.Key)
	if !ok {
		return fmt.Errorf("tool-skill: skills service is unavailable")
	}
	directories, ok := cordis.Get(ctx, workingdirectory.Key)
	if !ok {
		return fmt.Errorf("tool-skill: workingDirectory service is unavailable")
	}

	skillTool, err := tools.DefineTool(tools.DefineToolOptions[skillArgs, skillValue]{
		Name:        "skill",
		Description: "Load the full instructions for a skill. Call it before acting on a task that names or clearly matches a skill in the session skill catalog.",
		Parameters: tools.ParameterSchemaSpec{
			tools.Prop("name", tools.ValueSchemaSpec{Type: "string", Required: true, Description: "The exact skill name from the available skills list."}),
		},
		Output: tools.DefineToolOutput[skillArgs, skillValue]{
			Schema: strictObject(
				requiredString("name"),
				requiredString("provider"),
				tools.Prop("resourceBase", tools.ValueSchemaSpec{OneOf: []tools.ValueSchemaSpec{
					strictObject(requiredConst("kind", "directory"), requiredString("path")),
					strictObject(requiredConst("kind", "url"), requiredString("url")),
					strictObject(requiredConst("kind", "opaque"), requiredString("description")),
				}}),
				requiredString("content"),
			),
			Render: func(_ skillArgs, value skillValue) []llm.ContentBlock {
				return []llm.ContentBlock{llm.TextBlock(skill.RenderSkillContent(value.Name, value.Provider, value.ResourceBase, value.Content))}
			},
		},
		Execute: func(args skillArgs, exec *tools.ToolExecution) (skillValue, error) {
			if !skill.IsSkillName(args.Name) {
				return skillValue{}, tools.NewToolArgsError([]string{fmt.Sprintf("invalid skill name %q", args.Name)})
			}
			// The agent is its own scope key, so the lookup resolves the
			// layered registry exactly as this agent's composition sees it.
			lookup := skill.SkillViewOptions{SkillLookupOptions: skill.SkillLookupOptions{Signal: exec.Signal}}
			if exec.Agent != nil {
				cwd, err := directories.Ensure(exec.Signal, exec.Agent)
				if err != nil {
					return skillValue{}, err
				}
				lookup.Cwd = cwd
				lookup.Scope = scope.ScopeKey(exec.Agent)
			}
			summaries, err := skills.List(lookup)
			if err != nil {
				return skillValue{}, err
			}
			var summary *skill.SkillSummary
			for index := range summaries {
				if summaries[index].Name == args.Name {
					summary = &summaries[index]
					break
				}
			}
			if summary == nil || excludedSkills[args.Name] {
				return skillValue{}, notFound(args.Name)
			}
			if !skill.IsModelInvocable(summary.Invocation) {
				return skillValue{}, notModelInvocable(args.Name)
			}
			loaded, err := skills.Get(args.Name, lookup)
			if err != nil {
				return skillValue{}, err
			}
			if loaded == nil {
				return skillValue{}, notFound(args.Name)
			}
			if !skill.IsModelInvocable(loaded.Invocation) {
				return skillValue{}, notModelInvocable(args.Name)
			}
			value := skillValue{Name: loaded.Name, Provider: loaded.Provider, Content: loaded.Content}
			if loaded.ResourceBase != nil {
				resourceBase := *loaded.ResourceBase
				value.ResourceBase = &resourceBase
			}
			return value, nil
		},
		PresentCall: func(args skillArgs) tools.ToolCallView {
			return tools.GenericCallView{Title: "Load skill " + args.Name, Kind: tools.KindRead, RawInput: args.Name}
		},
	})
	if err != nil {
		return err
	}
	if _, err := toolsService.Register(ctx, skillTool); err != nil {
		return err
	}

	// User-explicit skill invocation: a claimed user message naming a
	// user-invocable skill by a `/<name>` token injects its rendered body
	// after every other injection. This listener registers before the
	// catalog listener, so the waterfall hands it the catalog-bearing list to
	// extend. Only `source.kind === 'user'` messages are scanned.
	if _, err := coreagent.OnPreStep(ctx, func(c context.Context, payload coreagent.PreStepPayload, next func() (coreagent.PreStepDecision, error)) (coreagent.PreStepDecision, error) {
		decision, err := next()
		if err != nil || decision.Kind == coreagent.DecisionReject {
			return decision, err
		}
		var names []string
		for _, name := range invokedSkillNames(payload.Messages) {
			if !excludedSkills[name] {
				names = append(names, name)
			}
		}
		if len(names) == 0 {
			return decision, nil
		}
		if err := throwIfAborted(c); err != nil {
			return decision, err
		}
		cwd, err := directories.Ensure(c, payload.Agent)
		if err != nil {
			return decision, err
		}
		lookup := skill.SkillViewOptions{SkillLookupOptions: skill.SkillLookupOptions{Cwd: cwd, Signal: c}, Scope: scope.ScopeKey(payload.Agent)}
		var injections []llm.Message
		for _, name := range names {
			loaded, err := skills.Get(name, lookup)
			if err != nil {
				return decision, err
			}
			if err := throwIfAborted(c); err != nil {
				return decision, err
			}
			// Unknown names and user-disabled skills stay plain prose.
			if loaded == nil || !skill.IsUserInvocable(loaded.Invocation) {
				continue
			}
			source := marshalJS(skill.SkillInvocationSource{Kind: "skill-invocation", Name: name, Form: llm.ContextFormInstructions})
			injections = append(injections, llm.CreateUserMessage(
				[]llm.ContentBlock{llm.TextBlock(skill.RenderSkillContent(loaded.Name, loaded.Provider, loaded.ResourceBase, loaded.Content))},
				llm.MessageSource{Kind: "skill-invocation", Raw: source},
			))
		}
		if len(injections) == 0 {
			return decision, nil
		}
		decision.Messages = append(append([]llm.Message{}, decision.Messages...), injections...)
		return decision, nil
	}); err != nil {
		return err
	}

	// Register after the tool so reverse teardown removes guidance first.
	_, err = coreagent.OnPreStep(ctx, func(c context.Context, payload coreagent.PreStepPayload, next func() (coreagent.PreStepDecision, error)) (coreagent.PreStepDecision, error) {
		decision, err := next()
		if err != nil || decision.Kind == coreagent.DecisionReject {
			return decision, err
		}
		if err := throwIfAborted(c); err != nil {
			return decision, err
		}
		agent := payload.Agent
		cwd, err := directories.Ensure(c, agent)
		if err != nil {
			return decision, err
		}
		snapshot, err := skills.Snapshot(skill.SkillViewOptions{SkillLookupOptions: skill.SkillLookupOptions{Cwd: cwd, Signal: c}, Scope: scope.ScopeKey(agent)})
		if err != nil {
			return decision, err
		}
		if err := throwIfAborted(c); err != nil {
			return decision, err
		}
		var visible []skill.SkillSummary
		for _, summary := range snapshot.Skills {
			if skill.IsModelInvocable(summary.Invocation) && !excludedSkills[summary.Name] {
				visible = append(visible, summary)
			}
		}
		entries := catalogSourceEntries(visible, maxLength)
		incomplete := !snapshot.Complete
		digest := digestCatalogEntries(entries, incomplete)
		history, err := catalogHistory(agent)
		if err != nil {
			return decision, err
		}
		existing := catalogMessage(decision.Messages)
		withoutExisting := func() coreagent.PreStepDecision {
			if existing == nil {
				return decision
			}
			filtered := make([]llm.Message, 0, len(decision.Messages))
			for _, message := range decision.Messages {
				if message.ID != existing.message.ID {
					filtered = append(filtered, message)
				}
			}
			decision.Messages = filtered
			return decision
		}
		if history.visibleDigest != nil && *history.visibleDigest == digest {
			return withoutExisting(), nil
		}
		if existing != nil && digestCatalogEntries(existing.entries, existing.incomplete) == digest {
			return decision, nil
		}
		if !history.published && len(visible) == 0 && !incomplete {
			return withoutExisting(), nil
		}
		var catalog llm.Message
		if history.published {
			catalog = renderCatalogUpdate(entries, incomplete)
		} else {
			catalog = renderCatalogMessage(entries, incomplete)
		}
		if existing == nil {
			decision.Messages = append(append([]llm.Message{}, decision.Messages...), catalog)
		} else {
			replaced := make([]llm.Message, len(decision.Messages))
			for index, message := range decision.Messages {
				if message.ID == existing.message.ID {
					replaced[index] = catalog
				} else {
					replaced[index] = message
				}
			}
			decision.Messages = replaced
		}
		return decision, nil
	})
	return err
}

func notFound(name string) error {
	return skill.NewSkillError(fmt.Sprintf("skill %q is unknown or no longer available", name), skill.SKILL_NOT_FOUND, nil)
}

func notModelInvocable(name string) error {
	return skill.NewSkillError(fmt.Sprintf("skill %q is not available for model invocation", name), skill.SKILL_NOT_MODEL_INVOCABLE, nil)
}

// marshalJS encodes value like JSON.stringify (no HTML escaping).
func marshalJS(value any) json.RawMessage {
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	_ = encoder.Encode(value)
	return json.RawMessage(bytes.TrimSuffix(buffer.Bytes(), []byte("\n")))
}

// throwIfAborted is DSH `signal.throwIfAborted()`.
func throwIfAborted(c context.Context) error {
	if c != nil && c.Err() != nil {
		return context.Cause(c)
	}
	return nil
}

// catalogSourceEntries is the durable entry list mirroring the rendered
// catalog lines, for non-model consumers.
func catalogSourceEntries(skills []skill.SkillSummary, descriptionMaxLength int) []SkillCatalogEntry {
	entries := make([]SkillCatalogEntry, 0, len(skills))
	for _, summary := range skills {
		entries = append(entries, SkillCatalogEntry{Name: summary.Name, Description: catalogDescription(summary.Description, descriptionMaxLength)})
	}
	return entries
}

func catalogSourceMessage(text string, source SkillCatalogSource) llm.Message {
	if source.Entries == nil {
		source.Entries = []SkillCatalogEntry{}
	}
	return llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock(text)}, llm.MessageSource{Kind: SourceKindSkillCatalog, Raw: marshalJS(source)})
}

func renderCatalogMessage(entries []SkillCatalogEntry, incomplete bool) llm.Message {
	lines := []string{"<system-reminder>"}
	if len(entries) == 0 {
		lines = append(lines, "No skills could be confirmed in this discovery attempt.")
	} else {
		lines = append(lines, "A skill is a reusable set of task-specific instructions. The following skills are available in this session:")
	}
	lines = append(lines, "", "<available_skills>")
	lines = append(lines, renderCatalogEntries(entries)...)
	lines = append(lines, "</available_skills>", "")
	if incomplete {
		lines = append(lines, incompleteCatalogNotice(), "")
	}
	if len(entries) == 0 {
		lines = append(lines, "Wait for an updated catalog before calling the `skill` tool. Do not infer skill instructions from an empty catalog.")
	} else {
		lines = append(lines, "If the user names a skill, or the task clearly matches a skill's description, call the `skill` tool with the exact skill name before taking task actions. Load all applicable skills, then follow their full instructions. This catalog contains summaries only; do not infer or follow a skill's instructions until it has been loaded.")
	}
	lines = append(lines,
		"A user may also invoke a skill directly; its <skill_content> block then appears in this conversation. Follow it, and do not call the `skill` tool again for that skill.",
		"</system-reminder>",
	)
	return catalogSourceMessage(strings.Join(lines, "\n"), SkillCatalogSource{Kind: SourceKindSkillCatalog, Form: llm.ContextFormCatalog, Entries: entries, Incomplete: incomplete})
}

func renderCatalogUpdate(entries []SkillCatalogEntry, incomplete bool) llm.Message {
	var availability []string
	if len(entries) == 0 {
		first := "No skills are currently available through the `skill` tool. Do not use names from earlier skill catalogs."
		if incomplete {
			first = "No skills could be confirmed in this discovery attempt. Do not use names from earlier skill catalogs."
		}
		availability = []string{
			first,
			"A user may still invoke a skill directly; its <skill_content> block then appears in this conversation. Follow it, and do not call the `skill` tool for it.",
		}
	} else {
		availability = []string{
			"Use only names in this replacement catalog. If the user names a listed skill, or the task clearly matches its description, call the `skill` tool with the exact name before acting.",
			"A user may also invoke a skill directly; its <skill_content> block then appears in this conversation. Follow it, and do not call the `skill` tool again for that skill.",
		}
	}
	lines := []string{"<system-reminder>"}
	if incomplete {
		lines = append(lines, "Skill discovery is incomplete. This catalog of currently available skills replaces every earlier available-skills list in this session:")
	} else {
		lines = append(lines, "The available skill catalog changed. This complete catalog replaces every earlier available-skills list in this session:")
	}
	lines = append(lines, "", "<available_skills>")
	lines = append(lines, renderCatalogEntries(entries)...)
	lines = append(lines, "</available_skills>", "")
	if incomplete {
		lines = append(lines, incompleteCatalogNotice(), "")
	}
	lines = append(lines, availability...)
	lines = append(lines, "</system-reminder>")
	return catalogSourceMessage(strings.Join(lines, "\n"), SkillCatalogSource{Kind: SourceKindSkillCatalog, Form: llm.ContextFormCatalog, Update: true, Entries: entries, Incomplete: incomplete})
}

func incompleteCatalogNotice() string {
	return "Some skills could not be checked. Only confirmed skills are listed; a lower-priority definition of the same name may be selected when a preferred source is unavailable. Discovery will be retried on the next request."
}

// renderCatalogEntries are the model-facing catalog lines, projected from the
// same entries the source records; the pseudo-XML escaping belongs to this
// frame and is never stored.
func renderCatalogEntries(entries []SkillCatalogEntry) []string {
	lines := make([]string, 0, len(entries))
	for _, entry := range entries {
		lines = append(lines, fmt.Sprintf("- `%s`: %s", entry.Name, skill.EscapeText(entry.Description)))
	}
	return lines
}

// digestCatalogEntries is the catalog identity: durable entries plus
// completeness, so recovery clears a discovery warning even when the entries
// are unchanged. Each entry is quoted as JSON so the boundary is exact.
func digestCatalogEntries(entries []SkillCatalogEntry, incomplete bool) string {
	parts := make([]string, 0, len(entries))
	for _, entry := range entries {
		parts = append(parts, "["+eemeliyaml.JSONStringify(entry.Name)+","+eemeliyaml.JSONStringify(entry.Description)+"]")
	}
	hash := sha256.New()
	if incomplete {
		hash.Write([]byte("incomplete\n"))
	}
	hash.Write([]byte(strings.Join(parts, "\n")))
	return hex.EncodeToString(hash.Sum(nil))
}

// readCatalogEntries returns the entries of one durable catalog source, or
// ok=false when the record is not a usable catalog (a malformed seed is
// treated as foreign rather than failing the step).
func readCatalogEntries(raw json.RawMessage) (entries []SkillCatalogEntry, incomplete bool, ok bool) {
	var source map[string]json.RawMessage
	if json.Unmarshal(raw, &source) != nil {
		return nil, false, false
	}
	var list []json.RawMessage
	if field, present := source["entries"]; !present || json.Unmarshal(field, &list) != nil || list == nil {
		return nil, false, false
	}
	readable := []SkillCatalogEntry{}
	for _, item := range list {
		var entry map[string]json.RawMessage
		if json.Unmarshal(item, &entry) != nil || entry == nil {
			return nil, false, false
		}
		var name, description string
		if !jsonString(entry["name"], &name) || name == "" || !jsonString(entry["description"], &description) {
			return nil, false, false
		}
		readable = append(readable, SkillCatalogEntry{Name: name, Description: description})
	}
	var flag bool
	if field, present := source["incomplete"]; present && json.Unmarshal(field, &flag) == nil {
		incomplete = flag
	}
	return readable, incomplete, true
}

func jsonString(raw json.RawMessage, out *string) bool {
	if len(raw) == 0 || raw[0] != '"' {
		return false
	}
	return json.Unmarshal(raw, out) == nil
}

type catalogHistoryResult struct {
	visibleDigest *string
	published     bool
}

func catalogHistory(agent coreagent.Agent) (catalogHistoryResult, error) {
	s := agent.Session()
	visible := map[session.SessionSeq]bool{}
	for _, seq := range s.Surface().Nodes() {
		visible[seq] = true
	}
	result := catalogHistoryResult{}
	for index := int(s.Seq()) - 1; index >= 0; index-- {
		//nolint:staticcheck // Existing Session history read; migration deferred (DSH).
		event, ok := s.EventAt(session.SessionSeq(index))
		if !ok {
			return result, fmt.Errorf("skill catalog cannot read seq %d below the current Session length", index)
		}
		if event.Type != session.EventUserMessage {
			continue
		}
		message, err := session.DecodeData[llm.Message](event)
		if err != nil || message.Source.Kind != SourceKindSkillCatalog {
			continue
		}
		entries, incomplete, ok := readCatalogEntries(message.Source.Raw)
		if !ok {
			continue
		}
		digest := digestCatalogEntries(entries, incomplete)
		result.published = true
		if visible[event.Seq] {
			result.visibleDigest = &digest
			return result, nil
		}
	}
	return result, nil
}

type proposedCatalog struct {
	message    llm.Message
	entries    []SkillCatalogEntry
	incomplete bool
}

func catalogMessage(messages []llm.Message) *proposedCatalog {
	for _, message := range messages {
		if message.Source.Kind != SourceKindSkillCatalog {
			continue
		}
		if entries, incomplete, ok := readCatalogEntries(message.Source.Raw); ok {
			return &proposedCatalog{message: message, entries: entries, incomplete: incomplete}
		}
	}
	return nil
}

// isJSWhitespace is the JS `\s` class (also what String.prototype.trim removes).
func isJSWhitespace(r rune) bool {
	switch r {
	case '\t', '\n', '\v', '\f', '\r', ' ', 0xA0, 0x1680, 0x2028, 0x2029, 0x202F, 0x205F, 0x3000, 0xFEFF:
		return true
	}
	return r >= 0x2000 && r <= 0x200A
}

// catalogDescription collapses whitespace runs and truncates to maxLength
// UTF-16 code units with a `...` suffix.
func catalogDescription(value string, maxLength int) string {
	var b strings.Builder
	inSpace := false
	for _, r := range value {
		if isJSWhitespace(r) {
			if !inSpace {
				b.WriteByte(' ')
			}
			inSpace = true
			continue
		}
		inSpace = false
		b.WriteRune(r)
	}
	normalized := strings.TrimFunc(b.String(), isJSWhitespace)
	units := utf16.Encode([]rune(normalized))
	if len(units) <= maxLength {
		return normalized
	}
	cut := maxLength - 3
	// Go strings cannot hold a lone surrogate; keep a split pair whole-free.
	if cut > 0 && utf16.IsSurrogate(rune(units[cut-1])) && units[cut-1] < 0xDC00 {
		cut--
	}
	return string(utf16.Decode(units[:cut])) + "..."
}

func assertPositiveInteger(name string, value float64, minimum float64) error {
	if math.IsNaN(value) || math.IsInf(value, 0) || value != math.Trunc(value) || value < minimum {
		return fmt.Errorf("tool-skill: %s must be an integer greater than or equal to %v", name, minimum)
	}
	return nil
}

// gestureNames returns the whitespace-bounded `/name` tokens (the public
// skill-name grammar) of text in order: DSH SKILL_GESTURE
// `/(^|\s)\/([a-z0-9]+(?:-[a-z0-9]+)*)(?=\s|$)/g` under matchAll. A second
// `/` or any non-boundary character breaks the match, which keeps file paths
// (`/usr/bin`) and fractions (`5/8`) out. Go RE2 has no lookahead, so the
// scan is explicit; backtracking the name group never helps because a
// shorter name always ends before `[a-z0-9-]`, never whitespace.
func gestureNames(text string) []string {
	var names []string
	previous := rune(-1)
	for index, r := range text {
		before := previous
		previous = r
		if r != '/' || (index > 0 && !isJSWhitespace(before)) {
			continue
		}
		start := index + 1
		end := scanSkillName(text, start)
		if end == start {
			continue
		}
		if end == len(text) || startsWithJSWhitespace(text[end:]) {
			names = append(names, text[start:end])
		}
	}
	return names
}

func isNameChar(c byte) bool { return c >= 'a' && c <= 'z' || c >= '0' && c <= '9' }

// scanSkillName greedily matches `[a-z0-9]+(?:-[a-z0-9]+)*` at start and
// returns its end (start when nothing matches).
func scanSkillName(text string, start int) int {
	end := start
	for end < len(text) && isNameChar(text[end]) {
		end++
	}
	if end == start {
		return start
	}
	for end+1 < len(text) && text[end] == '-' && isNameChar(text[end+1]) {
		end += 2
		for end < len(text) && isNameChar(text[end]) {
			end++
		}
	}
	return end
}

func startsWithJSWhitespace(s string) bool {
	for _, r := range s {
		return isJSWhitespace(r)
	}
	return false
}

// invokedSkillNames are `/name` gesture tokens from the claimed user
// messages, deduplicated in first-seen order. Only text blocks of direct user
// input are scanned.
func invokedSkillNames(messages []llm.Message) []string {
	var names []string
	seen := map[string]bool{}
	for _, message := range messages {
		if message.Source.Kind != llm.SourceUser {
			continue
		}
		for _, block := range message.Content {
			if block.Type != llm.BlockText {
				continue
			}
			for _, name := range gestureNames(block.Text) {
				if !seen[name] {
					seen[name] = true
					names = append(names, name)
				}
			}
		}
	}
	return names
}
