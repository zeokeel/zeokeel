// Port of DSH packages/preset/agent-preset-registry/src/composition-inventory.ts:
// plugin inventory from declared configuration or an activated revision.

package agentpresetregistry

import (
	"encoding/json"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/third_party/loader"
)

// CompositionRowEnablement is the effective enablement of one composition
// row: a literal or evaluated boolean, or `'conditional'` when a `!!js`
// disabled expression could not be evaluated outside a mount. It marshals as
// `true`, `false` or `"conditional"`.
type CompositionRowEnablement int

// Enablement values.
const (
	RowDisabled CompositionRowEnablement = iota
	RowEnabled
	RowConditional
)

// MarshalJSON implements json.Marshaler.
func (e CompositionRowEnablement) MarshalJSON() ([]byte, error) {
	switch e {
	case RowEnabled:
		return []byte("true"), nil
	case RowConditional:
		return []byte(`"conditional"`), nil
	}
	return []byte("false"), nil
}

// UnmarshalJSON implements json.Unmarshaler.
func (e *CompositionRowEnablement) UnmarshalJSON(data []byte) error {
	var value any
	if err := json.Unmarshal(data, &value); err != nil {
		return err
	}
	switch value {
	case true:
		*e = RowEnabled
	case "conditional":
		*e = RowConditional
	default:
		*e = RowDisabled
	}
	return nil
}

// DisabledExpressionEvaluator evaluates one `!!js` disabled expression the
// way the Loader would at a mount decision. An error refuses the answer: the
// row is reported conditional rather than guessed.
type DisabledExpressionEvaluator func(expression string) (any, error)

// FiberState is a Cordis fiber state with DSH's numbering (`FiberState`:
// PENDING 0, LOADING 1, ACTIVE 2, FAILED 3, DISPOSED 4, UNLOADING 5).
type FiberState int

// DSH fiber states.
const (
	FiberPending FiberState = iota
	FiberLoading
	FiberActive
	FiberFailed
	FiberDisposed
	FiberUnloading
)

func fiberStateOf(state cordis.FiberState) FiberState {
	switch state {
	case cordis.Pending:
		return FiberPending
	case cordis.Loading:
		return FiberLoading
	case cordis.Active:
		return FiberActive
	case cordis.Failed:
		return FiberFailed
	case cordis.Unloading:
		return FiberUnloading
	}
	return FiberDisposed
}

// AgentPresetCompositionRow is one plugin row a preset composition names.
type AgentPresetCompositionRow struct {
	// EntryID is the entry id relative to the preset's Loader tree, or the
	// declared id before activation; nil when an unmounted row declares none.
	EntryID *string `json:"entryId"`
	// ModuleName is the module specifier the row names.
	ModuleName string `json:"moduleName"`
	// Enabled is the effective enablement, including disabled ancestor groups.
	Enabled CompositionRowEnablement `json:"enabled"`
	// Condition is the row's own `!!js` disabled expression, when it carries one.
	Condition *string `json:"condition,omitempty"`
	// FiberState is the root-fiber state, present only when read from a live mount.
	FiberState *FiberState `json:"fiberState,omitempty"`
}

// AgentPresetComposition is one preset's roster identity beside its
// composition rows.
type AgentPresetComposition struct {
	ID          string  `json:"id"`
	Name        *string `json:"name,omitempty"`
	Description *string `json:"description,omitempty"`
	// IsDefault is whether a session naming no preset composes this one.
	IsDefault bool `json:"isDefault"`
	// Broken is why this preset's rows cannot be read.
	Broken *string `json:"broken,omitempty"`
	// Rows are the composition rows in composition order; empty when broken
	// before any mount.
	Rows []AgentPresetCompositionRow `json:"rows"`
}

// CompositionModule is one active module of a retained revision, with the
// bases needed to resolve its package identity.
type CompositionModule struct {
	// ModuleName is the configured module specifier.
	ModuleName string `json:"moduleName"`
	// BaseURL is the declaring configuration's URL, when available.
	BaseURL *string `json:"baseUrl,omitempty"`
	// UseHostBase is whether bare specifiers use the application's module base.
	UseHostBase bool `json:"useHostBase"`
}

// AgentPresetInspection is the active module references and isolation
// diagnostics for one retained preset revision.
type AgentPresetInspection struct {
	// ID is the preset identity; different retained revisions can share it.
	ID string `json:"id"`
	// Modules are the active modules in Loader order.
	Modules []CompositionModule `json:"modules"`
	// LeakedServices are the services this revision published outside its
	// isolated realm.
	LeakedServices []string `json:"leakedServices"`
}

// ActiveCompositionModules reads active module references without exposing
// Loader entries, in Loader order.
func ActiveCompositionModules(tree *loader.EntryTree) []CompositionModule {
	modules := []CompositionModule{}
	for _, entry := range tree.Entries() {
		if entry.IsGroup() || entry.Disabled() || !entry.Active() {
			continue
		}
		owner := tree
		if parent := entry.Parent(); parent != nil {
			owner = parent.Tree
		}
		module := CompositionModule{ModuleName: entry.Name(), UseHostBase: owner == tree}
		if base := owner.BaseURL(); base != "" {
			module.BaseURL = &base
		}
		modules = append(modules, module)
	}
	return modules
}

// disabledState is one row's (or ancestor chain's) disabled decision.
type disabledState int

const (
	notDisabled disabledState = iota
	isDisabled
	disabledConditional
)

// disabledContribution is one `disabled` node's contribution to effective
// enablement: a `!!js` expression is asked of the evaluator (a refusal leaves
// the decision to a mount); anything else disables exactly when it is truthy.
func disabledContribution(value any, evaluate DisabledExpressionEvaluator) disabledState {
	if expr, ok := jsExprText(value); ok {
		result, err := evaluate(expr)
		if err != nil {
			// The evaluator refused (a malformed or context-dependent
			// expression); only a real mount decision can answer.
			return disabledConditional
		}
		if truthy(result) {
			return isDisabled
		}
		return notDisabled
	}
	if truthy(value) {
		return isDisabled
	}
	return notDisabled
}

// combineDisabled combines an ancestor group's disabled state with a row's
// own, the way the Loader walks owning groups: any literal true disables,
// otherwise any expression leaves the decision to a mount.
func combineDisabled(outer, own disabledState) disabledState {
	if outer == isDisabled || own == isDisabled {
		return isDisabled
	}
	if outer == disabledConditional || own == disabledConditional {
		return disabledConditional
	}
	return notDisabled
}

// flattenRows flattens one parsed row list into plugin rows. Group rows are
// structural (the Loader reports a group entry as always enabled and lets
// children inherit its `disabled`), so only their children are emitted.
func flattenRows(rows []any, outer disabledState, evaluate DisabledExpressionEvaluator, found *[]AgentPresetCompositionRow) {
	for _, value := range rows {
		row, _ := asRow(value)
		disabled := combineDisabled(outer, disabledContribution(row["disabled"], evaluate))
		if row["group"] == true {
			children, _ := asList(row["config"])
			flattenRows(children, disabled, evaluate, found)
			continue
		}
		out := AgentPresetCompositionRow{}
		if id, ok := row["id"].(string); ok && id != "" {
			out.EntryID = &id
		}
		out.ModuleName, _ = row["name"].(string)
		switch disabled {
		case isDisabled:
			out.Enabled = RowDisabled
		case disabledConditional:
			out.Enabled = RowConditional
		default:
			out.Enabled = RowEnabled
		}
		if expr, ok := jsExprText(row["disabled"]); ok {
			out.Condition = &expr
		}
		*found = append(*found, out)
	}
}

// DefinitionComposition flattens declared child plugins for diagnostics
// before a successful activation: the rows, or the configuration diagnostic
// (broken=true).
func DefinitionComposition(rows any, evaluate DisabledExpressionEvaluator) (found []AgentPresetCompositionRow, problem string, broken bool) {
	if problem, broken := EntryListProblem(rows); broken {
		return nil, problem, true
	}
	list, _ := asList(rows)
	found = []AgentPresetCompositionRow{}
	flattenRows(list, notDisabled, evaluate, &found)
	return found, "", false
}

// MountedCompositionRows lists the plugin rows of one live standing
// composition, in Loader-entry order, with the Loader's evaluated
// enablement and root-fiber states. prefix is the owner entry id plus `:`
// ("" for an ownerless tree).
func MountedCompositionRows(tree *loader.EntryTree) []AgentPresetCompositionRow {
	found := []AgentPresetCompositionRow{}
	prefix := ""
	if owner := tree.Owner(); owner != nil {
		prefix = owner.ID() + loader.Sep
	}
	for _, entry := range tree.Entries() {
		if entry.IsGroup() {
			continue
		}
		id := entry.ID()
		if len(id) >= len(prefix) {
			id = id[len(prefix):]
		}
		row := AgentPresetCompositionRow{EntryID: &id, ModuleName: entry.Name(), Enabled: RowEnabled}
		if entry.Disabled() {
			row.Enabled = RowDisabled
		}
		if expr, ok := jsExprText(entry.Options()["disabled"]); ok {
			row.Condition = &expr
		}
		if fiber := entry.Fiber(); fiber != nil {
			state := fiberStateOf(fiber.State())
			row.FiberState = &state
		}
		found = append(found, row)
	}
	return found
}

func jsExprText(value any) (string, bool) {
	switch x := value.(type) {
	case loader.JsExpr:
		return x.Expr, true
	case *loader.JsExpr:
		if x != nil {
			return x.Expr, true
		}
	case map[string]any:
		if expr, ok := x["__jsExpr"].(string); ok && len(x) == 1 {
			return expr, true
		}
	}
	return "", false
}

// truthy is JavaScript `Boolean(value)`.
func truthy(value any) bool {
	switch v := value.(type) {
	case nil:
		return false
	case bool:
		return v
	case string:
		return v != ""
	case float64:
		return v != 0 && v == v
	case int:
		return v != 0
	}
	return true
}
