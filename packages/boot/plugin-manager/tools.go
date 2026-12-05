// Port of DSH packages/boot/plugin-manager/src/tools.ts: the model-facing
// `plugin_manager` tool. It uses the same service as the Web controls, so the
// model and a person see one profile with one set of rules.

package pluginmanager

import (
	"encoding/json"
	"fmt"
	"math"

	cordis "github.com/zeokeel/zeokeel-kernel"

	appboot "github.com/zeokeel/zeokeel/packages/boot/app-boot"
	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/interaction/user-approval"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	"github.com/zeokeel/zeokeel/packages/sandbox/sandbox"
	sandboxpolicy "github.com/zeokeel/zeokeel/packages/sandbox/sandbox-policy"
)

// ToolsPackageName is the Loader row of the model-facing tool
// (`@deepseek-ai/dsh-plugin-manager/tools`).
const ToolsPackageName = "@deepseek-ai/dsh-plugin-manager/tools"

// ToolName is the model-facing tool name.
const ToolName = "plugin_manager"

// ToolsPlugin mounts the model-facing management tool.
type ToolsPlugin struct{}

// Name implements cordis.Plugin.
func (*ToolsPlugin) Name() string { return "plugin-manager-tools" }

// Inject is DSH `export const inject = ['tools', 'pluginManager',
// 'sandboxPolicy']`.
func (*ToolsPlugin) Inject() []string {
	return []string{tools.ServiceName, ServiceName, sandboxpolicy.ServiceName}
}

// Activate implements cordis.Plugin.
func (*ToolsPlugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	registry, ok := cordis.Get(ctx, tools.Key)
	if !ok || registry == nil {
		return fmt.Errorf("plugin-manager tools: the tools service is unavailable")
	}
	manager, ok := cordis.Get(ctx, Key)
	if !ok || manager == nil {
		return fmt.Errorf("plugin-manager tools: the pluginManager service is unavailable")
	}
	policy, ok := cordis.Get(ctx, sandboxpolicy.Key)
	if !ok || policy == nil {
		return fmt.Errorf("plugin-manager tools: the sandboxPolicy service is unavailable")
	}
	definition, err := definePluginManagerTool(ctx, manager, policy)
	if err != nil {
		return err
	}
	_, err = registry.Register(ctx, definition)
	return err
}

// pluginManagerToolArgs are the tool's arguments.
type pluginManagerToolArgs struct {
	Action         string   `json:"action"`
	Target         *string  `json:"target"`
	Enabled        *bool    `json:"enabled"`
	RuntimeVersion *string  `json:"runtimeVersion"`
	AcceptRisk     *bool    `json:"acceptRisk"`
	ApprovedBuilds []string `json:"approvedBuilds"`
	Registry       *string  `json:"registry"`
	Offset         *float64 `json:"offset"`
	Limit          *float64 `json:"limit"`
}

// toolChangeResult is DSH `ChangeResult & { nextStep?: string }`.
type toolChangeResult struct {
	ChangeResult
	NextStep string `json:"nextStep,omitempty"`
}

// errorSteps is what the model does next for each refusal the manager reports.
var errorSteps = map[string]string{
	CodeManagementRequired: "This entry belongs to plugin management itself and cannot be changed.",
	CodeUnaddressable:      "This entry has no unique profile patch target; tell the user to edit the profile patch file directly.",
	CodeUnknownPlugin:      "Call list_plugins and retry with an exact entryId.",
	CodeInvalidSpec:        "Retry with an npm package name, a git URL, a tarball URL, or an absolute local directory.",
	CodeAlreadyInstalled:   "The package is already installed. To reload its files after an in-place change, call set_plugin with enabled true on its entry from list_plugins; to install another version, call remove_bundle first, then install_bundle again.",
	CodeAmbiguousInstall:   "The dependency change named no single package; call list_bundles to see what was installed.",
	CodeNotBundle:          "The package declares no dsh.bundle and cannot be managed as a plugin; install a DSH plugin bundle instead.",
	CodeNotRemovable:       "Call list_bundles; only bundles marked removable can be removed.",
	CodeStopProfile:        "This profile runs without HMR; tell the user to stop DSH and run `dsh plugin --profile <profile> remove <bundle>`.",
	CodeBundleInUse:        "Call list_plugins, disable the entries from other layers that still use this bundle, then retry.",
	CodeStaleApproval:      "Call install_bundle again without approvedBuilds to read the current pendingBuilds.",
	CodeIncompatible: "Install a version compatible with the running DSH. A version exemption needs the user's " +
		"explicit acceptance of crash and data-loss risk.",
	CodeUnsupportedPlatform: "This bundle cannot run on the current Host platform; ask the user to use a supported Host.",
	CodeUnexpectedPackage:   "The source installed another package or version than requested and was rolled back; report this to the user.",
	CodeOperationError:      "Report the diagnostic to the user; retry only after its cause is addressed.",
}

// restartSteps is why a change waits for a restart, as the model tells the
// user. Only `no-hmr` is reachable in this build; the other reasons stay
// declared because they are DSH's vocabulary.
var restartSteps = map[string]string{
	"no-hmr":            "this profile applies changes only at startup",
	"package-moved":     "an installed package now resolves to another directory, or the change replaces a package the DSH installation provides; remove a package before installing it from another location",
	"host-module":       "the change reaches modules DSH itself loaded",
	"unmanaged-plugin":  "the change reaches a plugin running outside the plugin list",
	"module-comparison": "DSH could not compare loaded plugins with their files",
}

// withNextStep is DSH `withNextStep`: the manager's result plus the next step
// its outcome calls for.
func withNextStep(result ChangeResult) toolChangeResult {
	out := toolChangeResult{ChangeResult: result}
	switch result.Application {
	case ApplicationApplied:
		return out
	case ApplicationCancelled:
		out.NextStep = "The installation was cancelled and its files restored; nothing changed."
	case ApplicationOverridden:
		out.NextStep = "Saved, but a higher-priority layer such as the agent preset overrides it; tell the user it is not in effect."
	case ApplicationRestartRequired:
		reason := ""
		if text, ok := restartSteps[result.RestartReason]; ok {
			reason = ": " + text
		}
		out.NextStep = "Tell the user to restart DSH to apply this change" + reason + "."
	case ApplicationFailed:
		code := CodeOperationError
		if result.Error != nil && result.Error.Code != "" {
			code = result.Error.Code
		}
		out.NextStep = errorSteps[code]
	}
	return out
}

// definePluginManagerTool builds the tool definition.
func definePluginManagerTool(
	ctx cordis.Context, manager *PluginManager, policy *sandboxpolicy.SandboxPolicyService,
) (*tools.ToolDefinition, error) {
	return tools.DefineTool(tools.DefineToolOptions[pluginManagerToolArgs, string]{
		Name:        ToolName,
		Description: pluginManagerToolDescription,
		Parameters: tools.ParameterSchemaSpec{
			tools.Prop("action", tools.ValueSchemaSpec{
				Type: "string", Required: true,
				Enum:        []any{"list_plugins", "list_bundles", "set_plugin", "set_bundle", "install_bundle", "remove_bundle", "list_version_exemptions", "set_version_exemption"},
				Description: "Management operation.",
			}),
			tools.Prop("target", tools.ValueSchemaSpec{Type: "string",
				Description: "Plugin entry id, bundle package name, or installation spec, according to action. For an Official catalog entry, pass list_bundles installTarget.spec to install_bundle."}),
			tools.Prop("enabled", tools.ValueSchemaSpec{Type: "boolean",
				Description: "Required for set operations; defaults to true for installation. For set_version_exemption, true grants and false revokes."}),
			tools.Prop("runtimeVersion", tools.ValueSchemaSpec{Type: "string",
				Description: "For set_version_exemption: exact DSH version from list_version_exemptions. Target must be the manifest package-name@version, not an alias or version range."}),
			tools.Prop("acceptRisk", tools.ValueSchemaSpec{Type: "boolean",
				Description: "For granting an exemption: true only after warning the user about possible crashes and data loss and receiving explicit permission for this exact plugin/runtime pair. General installation permission is not enough."}),
			tools.Prop("approvedBuilds", tools.ValueSchemaSpec{Type: "array", Items: &tools.ValueSchemaSpec{Type: "string"},
				Description: "For install_bundle: pass names from pendingBuilds only after the user explicitly approves running their install scripts in the conversation. This grants persistent permission for this profile."}),
			tools.Prop("registry", tools.ValueSchemaSpec{Type: "string",
				Description: "For install_bundle: the npm registry URL asked first, when the user names one; otherwise the configured registry is asked, and its configured fallbacks while a registry is unreachable."}),
			tools.Prop("offset", tools.ValueSchemaSpec{Type: "number",
				Description: "Zero-based list offset; defaults to 0."}),
			tools.Prop("limit", tools.ValueSchemaSpec{Type: "number",
				Description: "List page size, from 1 to 100; defaults to 25."}),
		},
		Output: tools.DefineToolOutput[pluginManagerToolArgs, string]{
			Schema: tools.ValueSchemaSpec{Type: "string"},
			Render: func(_ pluginManagerToolArgs, value string) []llm.ContentBlock {
				return []llm.ContentBlock{llm.TextBlock(value)}
			},
		},
		Execute: func(args pluginManagerToolArgs, exec *tools.ToolExecution) (string, error) {
			request := sandboxpolicy.SandboxPolicyRequest{}
			if exec.Agent != nil {
				request.Session = exec.Agent.Session()
			}
			standing, err := policy.Resolve(request)
			if err != nil {
				return "", err
			}
			encodedArgs, err := json.Marshal(args)
			if err != nil {
				return "", err
			}
			if err := approvePluginManagement(ctx, string(encodedArgs), exec, standing); err != nil {
				return "", err
			}
			if err := abortedSignal(exec.Signal); err != nil {
				return "", err
			}
			return runPluginManagerAction(ctx, manager, args)
		},
	})
}

// pluginManagerToolDescription is DSH's tool description.
const pluginManagerToolDescription = "List plugins or bundles in the current profile, enable or disable them, install a bundle, or remove an installed bundle. Every action requires danger-full-access permission or approval for this call. Approval does not change the session permission mode. Changes affect every session in this profile. List first to obtain exact identifiers. Package installation can execute allowed build scripts. The application field of a change result is authoritative: applied means the change is in effect and needs no restart; any other value carries nextStep, which says what to do or tell the user. Unmet DSH version requirements (engines.dsh, else DSH peer dependencies) block installation and activation. Version exemptions risk crashes and data loss: warn the user and obtain explicit permission for the exact plugin and runtime versions before granting one."

// approvePluginManagement asks for danger-full-access before anything runs
// (DSH `approveEscalation` with the operation's justification).
func approvePluginManagement(
	ctx cordis.Context, encodedArgs string, exec *tools.ToolExecution, standing sandbox.SandboxExecutionPolicy,
) error {
	approval := sandbox.EscalationApproval{CallID: string(exec.CallID), ToolName: ToolName, Signal: exec.Signal}
	if service, ok := cordis.Get(ctx, userapproval.Key); ok && service != nil {
		approval.Approver = pluginApprovalAdapter{service}
	}
	if exec.Agent != nil {
		approval.Agent = exec.Agent
	}
	_, err := sandbox.ApproveEscalation(sandbox.EscalationRequest{
		RequestedMode: string(sandbox.ModeDangerFullAccess),
		Justification: "plugin_manager " + encodedArgs +
			". Profile changes persist across sessions; installed Host code runs outside the workspace sandbox.",
		EffectiveMode: standing.Mode, Subject: "plugin management operation",
	}, approval)
	return err
}

// pluginApprovalAdapter routes the escalation ask through `ctx.approval`.
type pluginApprovalAdapter struct{ service *userapproval.ApprovalService }

// Request implements sandbox.EscalationApprover.
func (a pluginApprovalAdapter) Request(req sandbox.EscalationRequestArgs) (sandbox.EscalationOutcome, error) {
	subject, _ := req.Agent.(agent.Agent)
	reason := req.Reason
	outcome, err := a.service.Request(userapproval.ApprovalRequest{
		Agent: subject, ToolName: req.ToolName, CallID: llm.ToolCallID(req.CallID),
		Reason: &reason, DisplayReason: req.DisplayReason, Signal: req.Signal,
	})
	return string(outcome), err
}

// runPluginManagerAction dispatches one validated action.
func runPluginManagerAction(ctx cordis.Context, manager *PluginManager, args pluginManagerToolArgs) (string, error) {
	switch args.Action {
	case "list_version_exemptions":
		exemptions, err := manager.ListVersionExemptions()
		if err != nil {
			return "", err
		}
		return encodeJSON(versionExemptionsOutput{
			RuntimeVersion: appboot.DshRuntimeVersion,
			Exemptions:     exemptions.Exemptions,
			Warnings:       exemptions.Warnings,
		})
	case "set_version_exemption":
		if args.Target == nil || args.RuntimeVersion == nil || args.Enabled == nil {
			return "", tools.NewToolArgsError([]string{
				"target package-name@version, runtimeVersion, and enabled are required"})
		}
		acceptRisk := args.AcceptRisk != nil && *args.AcceptRisk
		result, err := manager.SetVersionExemption(*args.Target, *args.RuntimeVersion, *args.Enabled, acceptRisk)
		if err != nil {
			return "", err
		}
		return encodeJSON(withNextStep(result))
	case "list_plugins":
		offset, limit, err := listWindow(args)
		if err != nil {
			return "", err
		}
		rows, err := manager.ListPlugins()
		if err != nil {
			return "", err
		}
		window := pageOf(rows, offset, limit)
		entries := make([]toolPluginRow, 0, len(window))
		for _, row := range window {
			entries = append(entries, toolPluginRow{
				EntryID: row.EntryID, ModuleName: row.ModuleName, Enabled: row.Enabled,
				FiberPhase: row.FiberPhase, Diagnostic: row.Diagnostic,
				PatchID: row.PatchID, ReadOnlyReason: row.ReadOnlyReason,
			})
		}
		return encodeJSON(pagedOutput[toolPluginRow]{Entries: entries, Total: len(rows),
			NextOffset: nextOffset(offset, len(entries), len(rows))})
	case "list_bundles":
		offset, limit, err := listWindow(args)
		if err != nil {
			return "", err
		}
		rows, err := manager.ListBundles()
		if err != nil {
			return "", err
		}
		window := pageOf(rows, offset, limit)
		entries := make([]toolBundleRow, 0, len(window))
		for _, row := range window {
			bundle := toolBundleRow{
				Name: row.Name, Official: row.Official, Availability: row.Availability,
				InstallTarget: row.InstallTarget, Version: row.Version, Meta: row.Meta,
				Description: row.Description, Enabled: row.Enabled, Installed: row.Installed,
				Source: row.Source, Optional: row.Optional, Removable: row.Removable,
				ReadOnlyReason: row.ReadOnlyReason, Error: row.Error, Overrides: row.Overrides,
			}
			for _, declared := range row.Rows {
				bundle.Rows = append(bundle.Rows, toolBundleRowInfo{
					RowID: declared.RowID, ModuleName: declared.ModuleName, EntryID: declared.EntryID,
				})
			}
			// GUI listing and update eligibility do not change the tool's
			// management operations.
			entries = append(entries, bundle)
		}
		return encodeJSON(pagedOutput[toolBundleRow]{Entries: entries, Total: len(rows),
			NextOffset: nextOffset(offset, len(entries), len(rows))})
	case "set_plugin":
		if args.Target == nil || args.Enabled == nil {
			return "", tools.NewToolArgsError([]string{"target and enabled are required"})
		}
		result, err := manager.SetPluginEnabled(*args.Target, *args.Enabled)
		if err != nil {
			return "", err
		}
		return encodeJSON(withNextStep(result))
	case "set_bundle":
		if args.Target == nil || args.Enabled == nil {
			return "", tools.NewToolArgsError([]string{"target and enabled are required"})
		}
		result, err := manager.SetBundleEnabled(*args.Target, *args.Enabled)
		if err != nil {
			return "", err
		}
		return encodeJSON(withNextStep(result))
	case "install_bundle":
		if args.Target == nil {
			return "", tools.NewToolArgsError([]string{"target package spec is required"})
		}
		options := &InstallBundleOptions{Enabled: args.Enabled, ApprovedBuilds: args.ApprovedBuilds,
			Registry: args.Registry}
		result, err := manager.InstallBundle(*args.Target, options)
		if err != nil {
			return "", err
		}
		return encodeJSON(withNextStep(result))
	case "remove_bundle":
		if args.Target == nil {
			return "", tools.NewToolArgsError([]string{"target bundle name is required"})
		}
		result, err := manager.RemoveBundle(*args.Target)
		if err != nil {
			return "", err
		}
		return encodeJSON(withNextStep(result))
	}
	return "", tools.NewToolArgsError([]string{"action must be one of the declared operations"})
}

// versionExemptionsOutput is the `list_version_exemptions` result.
type versionExemptionsOutput struct {
	RuntimeVersion string              `json:"runtimeVersion"`
	Exemptions     map[string][]string `json:"exemptions"`
	Warnings       []string            `json:"warnings"`
}

// toolPluginRow is one `list_plugins` entry without the GUI-only `meta`.
type toolPluginRow struct {
	EntryID        PluginEntryID   `json:"entryId"`
	ModuleName     string          `json:"moduleName"`
	Enabled        bool            `json:"enabled"`
	FiberPhase     *string         `json:"fiberPhase"`
	Diagnostic     string          `json:"diagnostic,omitempty"`
	PatchID        *string         `json:"patchId,omitempty"`
	ReadOnlyReason *ReadOnlyReason `json:"readOnlyReason,omitempty"`
}

// toolBundleRowInfo is one declared bundle row without `meta`.
type toolBundleRowInfo struct {
	RowID      string  `json:"rowId"`
	ModuleName string  `json:"moduleName"`
	EntryID    *string `json:"entryId,omitempty"`
}

// toolBundleRow is one `list_bundles` entry without `update` and
// `listedByDefault` (the tool's operations do not read them) and with the
// declared rows stripped of `meta`.
type toolBundleRow struct {
	Name           string              `json:"name"`
	Official       bool                `json:"official"`
	Availability   string              `json:"availability"`
	InstallTarget  *InstallTarget      `json:"installTarget,omitempty"`
	Version        string              `json:"version,omitempty"`
	Meta           *Meta               `json:"meta,omitempty"`
	Description    string              `json:"description,omitempty"`
	Enabled        bool                `json:"enabled"`
	Installed      bool                `json:"installed"`
	Source         string              `json:"source,omitempty"`
	Optional       bool                `json:"optional"`
	Removable      bool                `json:"removable"`
	ReadOnlyReason *ReadOnlyReason     `json:"readOnlyReason,omitempty"`
	Error          *ManagementError    `json:"error,omitempty"`
	Rows           []toolBundleRowInfo `json:"rows"`
	Overrides      []string            `json:"overrides"`
}

// pagedOutput is the bounded listing answer.
type pagedOutput[T any] struct {
	Entries    []T  `json:"entries"`
	Total      int  `json:"total"`
	NextOffset *int `json:"nextOffset"`
}

// listWindow validates the offset and limit DSH takes.
func listWindow(args pluginManagerToolArgs) (int, int, error) {
	offset, limit := 0, 25
	if args.Offset != nil {
		value := *args.Offset
		if math.IsNaN(value) || math.IsInf(value, 0) || value != math.Trunc(value) || value < 0 {
			return 0, 0, tools.NewToolArgsError([]string{"offset must be a non-negative integer and limit must be an integer from 1 to 100"})
		}
		offset = int(value)
	}
	if args.Limit != nil {
		value := *args.Limit
		if math.IsNaN(value) || math.IsInf(value, 0) || value != math.Trunc(value) || value < 1 || value > 100 {
			return 0, 0, tools.NewToolArgsError([]string{"offset must be a non-negative integer and limit must be an integer from 1 to 100"})
		}
		limit = int(value)
	}
	return offset, limit, nil
}

// pageOf slices one page.
func pageOf[T any](rows []T, offset, limit int) []T {
	if offset >= len(rows) {
		return nil
	}
	end := offset + limit
	if end > len(rows) {
		end = len(rows)
	}
	return rows[offset:end]
}

// nextOffset is the offset of the following page, or nil at the end.
func nextOffset(offset, taken, total int) *int {
	next := offset + taken
	if next >= total {
		return nil
	}
	return &next
}

// encodeJSON renders one tool result.
func encodeJSON(value any) (string, error) {
	encoded, err := json.Marshal(value)
	if err != nil {
		return "", err
	}
	return string(encoded), nil
}

// abortedSignal reports the caller's cancellation.
func abortedSignal(signal interface{ Err() error }) error {
	if signal == nil {
		return nil
	}
	return signal.Err()
}
