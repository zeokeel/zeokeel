// Port of DSH
// packages/extensions/cordis-host-runner/src/inspect-providers.ts, as far as
// this build can answer it.
//
// DSH's runner constructs its inspect registry and then registers five
// first-party Host providers beside it: `Service` and `Event` (generated
// catalogs of the harness TS API), `Config` (live Loader Config projection),
// `Runtime` (running DSH version) and `Tool` (the tools one Agent can call).
// None of them is runner machinery, so D5 does not decide them:
//
//   - `Config`, `Runtime` and `Tool` are ported here; each reads a service
//     this build already has (`loader` with app-boot's Config projector,
//     `tools`, and the embedded DSH release identity).
//   - `Service` and `Event` serve `api-catalog.ts`, a 13k-line generated dump of
//     the *TypeScript* harness API taken from DSH's own sources. Its only
//     consumer is a model writing a dynamic Cordis Plugin, and its content
//     describes services this Go composition does not have, so serving it
//     unchanged would misdescribe the running Host (D5 and correctness).

package cordishostrunner

import (
	"encoding/json"
	"errors"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/frontend"
	"github.com/zeokeel/zeokeel/internal/buildinfo"
	"github.com/zeokeel/zeokeel/packages/core/scope"
	"github.com/zeokeel/zeokeel/packages/core/tools"
)

// emptyInput is DSH's `EMPTY_INPUT`: a closed object with no fields.
var emptyInput = json.RawMessage(`{"type":"object","properties":{},"additionalProperties":false}`)

// anyOutput is DSH's `ANY_OUTPUT`; provider data is unconstrained JSON.
var anyOutput = json.RawMessage(`{"description":"JSON data owned by this inspect provider."}`)

// runtimeOutput is DSH's `RUNTIME_OUTPUT`.
var runtimeOutput = json.RawMessage(`{"description":"Object whose version field is the exact running DSH version."}`)

// hostInspectProviders builds the first-party Host providers this build can
// answer (DSH `hostInspectProviders`).
func hostInspectProviders(ctx cordis.Context) []HostInspectProviderRegistration {
	return []HostInspectProviderRegistration{
		{
			Manifest: InspectProviderManifest{
				ID:          "Config",
				Description: "Progressive live plugin Config discovery: paged entry directory with schema status, then one entry's exact JSON Schema.",
				Methods: []InspectMethodManifest{{
					Name:         "listConfigs",
					Description:  "Progressive live plugin Config discovery: paged entry directory with schema status, then one entry's exact JSON Schema.",
					InputSchema:  configInput,
					OutputSchema: configOutput,
				}},
			},
			Query: func(method string, input json.RawMessage, _ HostInspectQueryContext) (any, error) {
				if method != "listConfigs" {
					return nil, unknownInspectMethod("Config", method)
				}
				return queryLiveConfig(ctx, input)
			},
		},
		{
			Manifest: InspectProviderManifest{
				ID:          "Runtime",
				Description: "Running DSH version, the version that plugin engines.dsh ranges and DSH peer dependencies are checked against.",
				Methods: []InspectMethodManifest{{
					Name:         "getVersion",
					Description:  "Running DSH version, the version that plugin engines.dsh ranges and DSH peer dependencies are checked against.",
					InputSchema:  emptyInput,
					OutputSchema: runtimeOutput,
				}},
			},
			Query: func(method string, _ json.RawMessage, _ HostInspectQueryContext) (any, error) {
				if method != "getVersion" {
					return nil, unknownInspectMethod("Runtime", method)
				}
				return runtimeVersion{Version: dshRuntimeVersion()}, nil
			},
		},
		{
			Manifest: InspectProviderManifest{
				ID:          "Tool",
				Description: "Tools the requesting Agent can call directly: under a native root, every tool it sees, including scoped and dynamic registrations; under a PTC root, only the program entry.",
				Methods: []InspectMethodManifest{{
					Name:         "listTools",
					Description:  "Return the schema of every Tool this Agent can call directly now.",
					InputSchema:  emptyInput,
					OutputSchema: anyOutput,
				}},
			},
			Query: func(method string, _ json.RawMessage, queryContext HostInspectQueryContext) (any, error) {
				if method != "listTools" {
					return nil, unknownInspectMethod("Tool", method)
				}
				service, ok := cordis.Get(ctx, tools.Key)
				if !ok || service == nil {
					return nil, errors.New("the Tools service is not running")
				}
				if queryContext.Agent == nil {
					return nil, errors.New("Tool inspection requires an Agent-backed session")
				}
				definitions, err := service.GetAll(scope.ScopeOf(queryContext.Agent.Ctx()))
				if err != nil {
					return nil, err
				}
				// Detached projection: parameters are lossless JSON Schema.
				listed := make([]toolInspectEntry, 0, len(definitions))
				for _, definition := range definitions {
					schema, err := tools.ProjectToolSchema(definition, true)
					if err != nil {
						return nil, err
					}
					listed = append(listed, toolInspectEntry{
						Name: schema.Name, Description: schema.Description,
						Parameters: schema.Parameters, DeferLoading: schema.DeferLoading,
					})
				}
				return toolInspectList{Tools: listed}, nil
			},
		},
	}
}

// runtimeVersion is the `Runtime.getVersion` answer.
type runtimeVersion struct {
	// Version is the exact running DSH version.
	Version string `json:"version"`
}

// toolInspectEntry is one projected tool declaration, in DSH's member order
// (`name`, `description`, `parameters`, then `deferLoading` when set).
type toolInspectEntry struct {
	Name         string          `json:"name"`
	Description  string          `json:"description"`
	Parameters   json.RawMessage `json:"parameters"`
	DeferLoading bool            `json:"deferLoading,omitempty"`
}

// toolInspectList is the `Tool.listTools` answer.
type toolInspectList struct {
	Tools []toolInspectEntry `json:"tools"`
}

// unknownInspectMethod is DSH's `unknown <provider> inspect method "<name>"`
// refusal.
func unknownInspectMethod(provider, method string) error {
	return NewInspectError(`unknown `+provider+` inspect method "`+method+`"`, InspectMethodNotFound, nil)
}

// dshRuntimeVersion is `getDshRuntimeVersion()`: the version of the DSH release
// this build embeds, read from the published frontend identity.
func dshRuntimeVersion() string {
	return buildinfo.FromFrontend(frontend.FS, buildinfo.FrontendDir).Version
}
