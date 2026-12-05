// Port of DSH packages/boot/plugin-manager/tests/tools.spec.ts (selected
// cases): the model-facing result shapes — bounded listings without GUI-only
// fields, the change result with its next step, and the argument refusals.

package pluginmanager

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/system-prompt"
	toolregistrynative "github.com/zeokeel/zeokeel/packages/core/tool-registry-native"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	sandboxpolicy "github.com/zeokeel/zeokeel/packages/sandbox/sandbox-policy"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
)

// action runs one tool action against the fixture manager.
func action(t *testing.T, f *managerFixture, args pluginManagerToolArgs) (string, error) {
	t.Helper()
	return runPluginManagerAction(f.root, f.manager, args)
}

// decodeToolResult decodes one tool result.
func decodeToolResult[T any](t *testing.T, text string) T {
	t.Helper()
	var out T
	if err := json.Unmarshal([]byte(text), &out); err != nil {
		t.Fatalf("decode %s: %v", text, err)
	}
	return out
}

func TestPluginManagerToolListsPluginsWithoutDisplayMetadata(t *testing.T) {
	f := newManagerFixture(t, fixtureOptions{})
	offset, limit := 0.0, 25.0
	text, err := action(t, f, pluginManagerToolArgs{Action: "list_plugins", Offset: &offset, Limit: &limit})
	if err != nil {
		t.Fatalf("list_plugins: %v", err)
	}
	if strings.Contains(text, `"meta"`) {
		t.Fatalf("the tool listing must not carry display metadata: %s", text)
	}
	var page struct {
		Entries []struct {
			EntryID string `json:"entryId"`
			Enabled bool   `json:"enabled"`
		} `json:"entries"`
		Total      int  `json:"total"`
		NextOffset *int `json:"nextOffset"`
	}
	decoded := decodeToolResult[struct {
		Entries []struct {
			EntryID string `json:"entryId"`
			Enabled bool   `json:"enabled"`
		} `json:"entries"`
		Total      int  `json:"total"`
		NextOffset *int `json:"nextOffset"`
	}](t, text)
	_ = page
	if decoded.Total < 2 || decoded.NextOffset != nil {
		t.Fatalf("page = %+v", decoded)
	}
	found := false
	for _, entry := range decoded.Entries {
		if entry.EntryID == "include:managed" && entry.Enabled {
			found = true
		}
	}
	if !found {
		t.Fatalf("entries = %+v", decoded.Entries)
	}
}

func TestPluginManagerToolPagesAListing(t *testing.T) {
	f := newManagerFixture(t, fixtureOptions{})
	offset, limit := 0.0, 1.0
	text, err := action(t, f, pluginManagerToolArgs{Action: "list_plugins", Offset: &offset, Limit: &limit})
	if err != nil {
		t.Fatalf("list_plugins: %v", err)
	}
	decoded := decodeToolResult[struct {
		Entries    []map[string]any `json:"entries"`
		Total      int              `json:"total"`
		NextOffset *int             `json:"nextOffset"`
	}](t, text)
	if len(decoded.Entries) != 1 || decoded.NextOffset == nil || *decoded.NextOffset != 1 ||
		decoded.Total < 2 {
		t.Fatalf("page = %+v", decoded)
	}
}

func TestPluginManagerToolListsBundlesWithoutGUIFields(t *testing.T) {
	f := newManagerFixture(t, fixtureOptions{})
	text, err := action(t, f, pluginManagerToolArgs{Action: "list_bundles"})
	if err != nil {
		t.Fatalf("list_bundles: %v", err)
	}
	if strings.Contains(text, `"listedByDefault"`) || strings.Contains(text, `"update"`) {
		t.Fatalf("the tool listing must not carry GUI-only fields: %s", text)
	}
	decoded := decodeToolResult[struct {
		Entries []struct {
			Name string `json:"name"`
			Rows []struct {
				RowID      string `json:"rowId"`
				ModuleName string `json:"moduleName"`
			} `json:"rows"`
		} `json:"entries"`
		Total int `json:"total"`
	}](t, text)
	var extra bool
	for _, entry := range decoded.Entries {
		if entry.Name != "extra" {
			continue
		}
		extra = true
		if len(entry.Rows) != 1 || entry.Rows[0].RowID != "managed" {
			t.Fatalf("extra rows = %+v", entry.Rows)
		}
	}
	if !extra || decoded.Total < 2 {
		t.Fatalf("bundles = %+v", decoded)
	}
}

func TestPluginManagerToolReportsTheNextStepForAChange(t *testing.T) {
	f := newManagerFixture(t, fixtureOptions{})
	target, disabled := "include:managed", false
	text, err := action(t, f, pluginManagerToolArgs{Action: "set_plugin", Target: &target, Enabled: &disabled})
	if err != nil {
		t.Fatalf("set_plugin: %v", err)
	}
	result := decodeToolResult[toolChangeResult](t, text)
	if result.Application != ApplicationRestartRequired {
		t.Fatalf("application = %q", result.Application)
	}
	if result.NextStep != "Tell the user to restart DSH to apply this change: this profile applies changes only at startup." {
		t.Fatalf("nextStep = %q", result.NextStep)
	}
	// DSH's applied outcome carries no next step.
	if got := withNextStep(ChangeResult{Application: ApplicationApplied}); got.NextStep != "" {
		t.Fatalf("applied nextStep = %q", got.NextStep)
	}
	// A refusal names the refusal code's step.
	refused := withNextStep(ChangeResult{Application: ApplicationFailed,
		Error: &ManagementError{Code: CodeNotRemovable}})
	if refused.NextStep != errorSteps[CodeNotRemovable] {
		t.Fatalf("refusal nextStep = %q", refused.NextStep)
	}
	// An operation error without a specific step points at the diagnostic.
	generic := withNextStep(ChangeResult{Application: ApplicationFailed,
		Error: &ManagementError{Code: CodeOperationError}})
	if generic.NextStep != errorSteps[CodeOperationError] {
		t.Fatalf("generic nextStep = %q", generic.NextStep)
	}
}

func TestPluginManagerToolRefusesMalformedArguments(t *testing.T) {
	f := newManagerFixture(t, fixtureOptions{})
	negative, over := -1.0, 101.0
	for label, args := range map[string]pluginManagerToolArgs{
		"negative offset": {Action: "list_plugins", Offset: &negative},
		"oversized limit": {Action: "list_bundles", Limit: &over},
		"missing target":  {Action: "set_plugin", Enabled: ptr(true)},
		"missing enabled": {Action: "set_bundle"},
		"missing spec":    {Action: "install_bundle"},
		"missing bundle":  {Action: "remove_bundle"},
		"unknown action":  {Action: "delete_everything"},
	} {
		if _, err := action(t, f, args); err == nil {
			t.Fatalf("%s: action accepted", label)
		}
	}
}

func TestPluginManagerToolReportsVersionExemptions(t *testing.T) {
	f := newManagerFixture(t, fixtureOptions{})
	text, err := action(t, f, pluginManagerToolArgs{Action: "list_version_exemptions"})
	if err != nil {
		t.Fatalf("list_version_exemptions: %v", err)
	}
	decoded := decodeToolResult[struct {
		RuntimeVersion string              `json:"runtimeVersion"`
		Exemptions     map[string][]string `json:"exemptions"`
		Warnings       []string            `json:"warnings"`
	}](t, text)
	if decoded.RuntimeVersion == "" || len(decoded.Exemptions) != 0 || len(decoded.Warnings) != 0 {
		t.Fatalf("exemptions = %+v", decoded)
	}
	if !strings.HasPrefix(text, `{"runtimeVersion":`) {
		t.Fatalf("runtimeVersion must come first: %s", text)
	}
	// A grant saves the exact exemption; a startup-only profile asks for a
	// restart, exactly as DSH's change result does.
	target, runtimeVersion, enabled, acceptRisk := "extra@1.0.0", decoded.RuntimeVersion, true, true
	granted, err := action(t, f, pluginManagerToolArgs{
		Action: "set_version_exemption", Target: &target, RuntimeVersion: &runtimeVersion,
		Enabled: &enabled, AcceptRisk: &acceptRisk,
	})
	if err != nil {
		t.Fatalf("set_version_exemption: %v", err)
	}
	result := decodeToolResult[toolChangeResult](t, granted)
	if result.Application != ApplicationRestartRequired || result.Error != nil || !result.Changed {
		t.Fatalf("grant = %+v", result)
	}
	if result.NextStep != "Tell the user to restart DSH to apply this change: this profile applies changes only at startup." {
		t.Fatalf("nextStep = %q", result.NextStep)
	}
	listing, err := action(t, f, pluginManagerToolArgs{Action: "list_version_exemptions"})
	if err != nil {
		t.Fatalf("list_version_exemptions after grant: %v", err)
	}
	after := decodeToolResult[struct {
		RuntimeVersion string              `json:"runtimeVersion"`
		Exemptions     map[string][]string `json:"exemptions"`
		Warnings       []string            `json:"warnings"`
	}](t, listing)
	if len(after.Exemptions["extra@1.0.0"]) != 1 || after.Exemptions["extra@1.0.0"][0] != decoded.RuntimeVersion {
		t.Fatalf("exemptions after grant = %+v", after)
	}
	// A grant without the risk acknowledgement is refused with the
	// operation-error record.
	refused, err := action(t, f, pluginManagerToolArgs{
		Action: "set_version_exemption", Target: &target, RuntimeVersion: &runtimeVersion,
		Enabled: &enabled,
	})
	if err != nil {
		t.Fatalf("set_version_exemption without acceptRisk: %v", err)
	}
	refusal := decodeToolResult[toolChangeResult](t, refused)
	if refusal.Application != ApplicationFailed || refusal.Error == nil || refusal.Error.Code != CodeOperationError {
		t.Fatalf("grant without acceptRisk = %+v", refusal)
	}
	if refusal.NextStep != errorSteps[CodeOperationError] {
		t.Fatalf("nextStep = %q", refusal.NextStep)
	}
}

func TestPluginManagerToolsRowResolves(t *testing.T) {
	if registered := ToolsPackageName; registered != "@deepseek-ai/dsh-plugin-manager/tools" {
		t.Fatalf("row name = %q", registered)
	}
	// The subpath entry has its own plugin identity and DSH's inject list.
	plugin := &ToolsPlugin{}
	if plugin.Name() != "plugin-manager-tools" {
		t.Fatalf("plugin name = %q", plugin.Name())
	}
	want := []string{"tools", "pluginManager", "sandboxPolicy"}
	got := plugin.Inject()
	if len(got) != len(want) {
		t.Fatalf("inject = %v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("inject = %v, want %v", got, want)
		}
	}
	if ToolName != "plugin_manager" {
		t.Fatalf("tool name = %q", ToolName)
	}
}

// TestPluginManagerToolRegistersWithTheToolsService mounts the real
// `tools`/`sandboxPolicy` services and asserts the row registers DSH's tool.
func TestPluginManagerToolRegistersWithTheToolsService(t *testing.T) {
	f := newManagerFixture(t, fixtureOptions{})
	mountPlugin(t, f.root, sessionprojection.Plugin{}, nil)
	mountPlugin(t, f.root, &systemprompt.Plugin{}, map[string]any{"personaPrefix": ""})
	mountPlugin(t, f.root, &tools.Plugin{}, nil)
	mountPlugin(t, f.root, toolregistrynative.Plugin{}, nil)
	mountPlugin(t, f.root, &sandboxpolicy.Plugin{}, nil)
	mountPlugin(t, f.root, &ToolsPlugin{}, nil)

	registry, ok := cordis.Get(f.root, tools.Key)
	if !ok || registry == nil {
		t.Fatal("tools service is not mounted")
	}
	definitions, err := registry.GetAll(nil)
	if err != nil {
		t.Fatal(err)
	}
	var definition *tools.ToolDefinition
	for _, candidate := range definitions {
		if candidate.Name == ToolName {
			definition = candidate
		}
	}
	if definition == nil {
		t.Fatalf("the plugin_manager tool is not registered: %d definitions", len(definitions))
	}
	if definition.Description != pluginManagerToolDescription {
		t.Fatal("description differs from DSH's")
	}
	var parameters struct {
		Properties map[string]map[string]any `json:"properties"`
		Required   []string                  `json:"required"`
	}
	if err := json.Unmarshal(definition.Parameters, &parameters); err != nil {
		t.Fatal(err)
	}
	action := parameters.Properties["action"]
	if action == nil || action["type"] != "string" {
		t.Fatalf("action parameter = %+v", action)
	}
	if len(parameters.Required) != 1 || parameters.Required[0] != "action" {
		t.Fatalf("required = %v", parameters.Required)
	}
}

// mountPlugin activates one plugin on the fixture root.
func mountPlugin(t *testing.T, ctx cordis.Context, plugin cordis.Plugin, config cordis.Value) {
	t.Helper()
	fiber, err := ctx.Plugin(plugin, config)
	if err == nil && fiber.State() != cordis.Active {
		err = fiber.Error()
		if err == nil {
			err = errors.New("fiber is not active")
		}
	}
	if err != nil {
		t.Fatalf("%s: %v", plugin.Name(), err)
	}
}
