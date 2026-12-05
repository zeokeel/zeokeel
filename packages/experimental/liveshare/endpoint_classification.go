// Port of DSH packages/experimental/liveshare/src/endpoint-classification.ts.
//
// Why each Remote endpoint may be called on a share viewer's behalf. LiveShare
// refuses by default: the `share-viewer` policy binds only the actions its roles
// list. This table states, for every endpoint a Client build can name, which
// access condition puts that endpoint on the list, so adding an endpoint cannot
// silently extend the reader's reach.
//
// Classes: `reader-*` entries are decided by the share-viewer policy and can
// never be exposed through a plugin declaration; `always-allowed` bypasses every
// policy; `plugin-offered` is reachable only through a plugin's live declaration
// and the owner's selection; `owner-only` is never exposed.

package liveshare

import "sort"

// The endpoint classes.
const (
	endpointReaderGlobalRead    = "reader-global-read"
	endpointReaderSessionRead   = "reader-session-read"
	endpointReaderWorkspaceRead = "reader-workspace-read"
	endpointReaderSessionInput  = "reader-session-input"
	endpointReaderFork          = "reader-fork"
	endpointReaderChildRename   = "reader-child-rename"
	endpointAlwaysAllowed       = "always-allowed"
	endpointPluginOffered       = "plugin-offered"
	endpointOwnerOnly           = "owner-only"
)

// viewerEndpointClasses lists every Remote endpoint this Client build can
// name, with the access condition that reaches it (DSH VIEWER_ENDPOINT_CLASSES).
var viewerEndpointClasses = map[string]string{
	// ── reader-global-read ──
	"llm/listConfigurableProviders": endpointReaderGlobalRead,
	"llm/listProviders":             endpointReaderGlobalRead,
	"session/canOpenWorkspacePath":  endpointReaderGlobalRead,
	"session/modelCatalog":          endpointReaderGlobalRead,
	"pluginEvents/follow":           endpointReaderGlobalRead,
	"productAnalytics/enabled":      endpointReaderGlobalRead,
	"productAnalytics/report":       endpointReaderGlobalRead,
	"productAnalytics/watchPolicy":  endpointReaderGlobalRead,
	"speech/cancelPreparation":      endpointReaderGlobalRead,
	"speech/catalog":                endpointReaderGlobalRead,
	"speech/follow":                 endpointReaderGlobalRead,
	"speech/prepare":                endpointReaderGlobalRead,
	"speech/transcribe":             endpointReaderGlobalRead,
	// ── reader-session-read ──
	"commands/list":                       endpointReaderSessionRead,
	"fileReferences/list":                 endpointReaderSessionRead,
	"fileUploads/upload":                  endpointReaderSessionRead,
	"session/control":                     endpointReaderSessionRead,
	"session/list":                        endpointReaderSessionRead,
	"goals/get":                           endpointReaderSessionRead,
	"goals/edit":                          endpointReaderSessionRead,
	"goals/clear":                         endpointReaderSessionRead,
	"goals/complete":                      endpointReaderSessionRead,
	"goals/create":                        endpointReaderSessionRead,
	"goals/pause":                         endpointReaderSessionRead,
	"goals/resume":                        endpointReaderSessionRead,
	"job/list":                            endpointReaderSessionRead,
	"job/follow":                          endpointReaderSessionRead,
	"sessionReferenceResolver/candidates": endpointReaderSessionRead,
	"userQuestions/answer":                endpointReaderSessionRead,
	"userQuestions/attachWait":            endpointReaderSessionRead,
	"session/attachment":                  endpointReaderSessionRead,
	"session/follow":                      endpointReaderSessionRead,
	"session/page":                        endpointReaderSessionRead,
	"session/projections":                 endpointReaderSessionRead,
	"skills/list":                         endpointReaderSessionRead,
	"session/events":                      endpointReaderSessionRead,
	"session/observeEvent":                endpointReaderSessionRead,
	"session/observeProjections":          endpointReaderSessionRead,
	"session/observeState":                endpointReaderSessionRead,
	"session/state":                       endpointReaderSessionRead,
	"session/wait":                        endpointReaderSessionRead,
	"toolResults/watch":                   endpointReaderSessionRead,
	// ── reader-workspace-read ──
	"workspace/follow": endpointReaderWorkspaceRead,
	// ── reader-session-input ──
	"session/prompt": endpointReaderSessionInput,
	"session/cancel": endpointReaderSessionInput,
	// ── reader-fork ──
	"session/fork": endpointReaderFork,
	// ── reader-child-rename ──
	"session/rename": endpointReaderChildRename,
	// ── always-allowed ──
	"remoteAccess/follow": endpointAlwaysAllowed,
	// ── owner-only ──
	"account/cancelSignIn":                         endpointOwnerOnly,
	"account/getBalance":                           endpointOwnerOnly,
	"account/getProfile":                           endpointOwnerOnly,
	"account/getState":                             endpointOwnerOnly,
	"account/getNotificationContent":               endpointOwnerOnly,
	"account/getNotifications":                     endpointOwnerOnly,
	"account/reportNotificationEvent":              endpointOwnerOnly,
	"account/hasRunningAccountTasks":               endpointOwnerOnly,
	"account/signOut":                              endpointOwnerOnly,
	"account/startSignIn":                          endpointOwnerOnly,
	"account/watch":                                endpointOwnerOnly,
	"account/watchExpiry":                          endpointOwnerOnly,
	"commands/execute":                             endpointOwnerOnly,
	"job/kill":                                     endpointOwnerOnly,
	"session/create":                               endpointOwnerOnly,
	"session/initializeDefaultModel":               endpointOwnerOnly,
	"session/openWorkspacePath":                    endpointOwnerOnly,
	"session/search":                               endpointOwnerOnly,
	"session/selectModel":                          endpointOwnerOnly,
	"session/updateQueue":                          endpointOwnerOnly,
	"session/workspacePathApplications":            endpointOwnerOnly,
	"sessionStatus/follow":                         endpointOwnerOnly,
	"sessionStatus/mark":                           endpointOwnerOnly,
	"credentials/describe":                         endpointOwnerOnly,
	"credentials/set":                              endpointOwnerOnly,
	"credentials/unset":                            endpointOwnerOnly,
	"settings/describe":                            endpointOwnerOnly,
	"settings/mutate":                              endpointOwnerOnly,
	"settings/openSettingsDocument":                endpointOwnerOnly,
	"settings/replace":                             endpointOwnerOnly,
	"settings/update":                              endpointOwnerOnly,
	"terminal/attach":                              endpointOwnerOnly,
	"terminal/close":                               endpointOwnerOnly,
	"terminal/create":                              endpointOwnerOnly,
	"terminal/environment":                         endpointOwnerOnly,
	"terminal/list":                                endpointOwnerOnly,
	"terminal/rename":                              endpointOwnerOnly,
	"terminal/retain":                              endpointOwnerOnly,
	"terminal/shells":                              endpointOwnerOnly,
	"terminal/watch":                               endpointOwnerOnly,
	"directoryPicker/createDirectory":              endpointOwnerOnly,
	"directoryPicker/list":                         endpointOwnerOnly,
	"directoryPicker/pick":                         endpointOwnerOnly,
	"workspace/archiveSession":                     endpointOwnerOnly,
	"workspace/create":                             endpointOwnerOnly,
	"workspace/delete":                             endpointOwnerOnly,
	"workspace/initializeDefault":                  endpointOwnerOnly,
	"workspace/insertBefore":                       endpointOwnerOnly,
	"workspace/insertSessionBefore":                endpointOwnerOnly,
	"workspace/pinSession":                         endpointOwnerOnly,
	"workspace/rename":                             endpointOwnerOnly,
	"workspace/unarchiveSession":                   endpointOwnerOnly,
	"workspace/unpinSession":                       endpointOwnerOnly,
	"workspaceFiles/changes":                       endpointOwnerOnly,
	"workspaceFiles/list":                          endpointOwnerOnly,
	"workspaceFiles/read":                          endpointOwnerOnly,
	"workspaceFiles/readBytes":                     endpointOwnerOnly,
	"workspaceFiles/search":                        endpointOwnerOnly,
	"workspaceFiles/stat":                          endpointOwnerOnly,
	"pluginManager/cancelInstall":                  endpointOwnerOnly,
	"pluginManager/inspect":                        endpointOwnerOnly,
	"pluginManager/installBundle":                  endpointOwnerOnly,
	"pluginManager/listBundles":                    endpointOwnerOnly,
	"pluginManager/listPlugins":                    endpointOwnerOnly,
	"pluginManager/listVersionExemptions":          endpointOwnerOnly,
	"pluginManager/listVersions":                   endpointOwnerOnly,
	"pluginManager/readBundleDetail":               endpointOwnerOnly,
	"pluginManager/registries":                     endpointOwnerOnly,
	"pluginManager/removeBundle":                   endpointOwnerOnly,
	"pluginManager/setBundleEnabled":               endpointOwnerOnly,
	"pluginManager/setPluginEnabled":               endpointOwnerOnly,
	"pluginManager/setVersionExemption":            endpointOwnerOnly,
	"pluginManager/updateBundle":                   endpointOwnerOnly,
	"pluginManager/waitForInstall":                 endpointOwnerOnly,
	"pluginMarket/listIndexes":                     endpointOwnerOnly,
	"pluginMarket/readEntryDetail":                 endpointOwnerOnly,
	"pluginMarket/search":                          endpointOwnerOnly,
	"pluginMarket/setIndexes":                      endpointOwnerOnly,
	"pluginRegistryProbe/fastest":                  endpointOwnerOnly,
	"actionCards/act":                              endpointOwnerOnly,
	"pluginRecommendations/describe":               endpointOwnerOnly,
	"connectorAccounts/cancel":                     endpointOwnerOnly,
	"connectorAccounts/start":                      endpointOwnerOnly,
	"connectorAccounts/watch":                      endpointOwnerOnly,
	"connectors/removeServer":                      endpointOwnerOnly,
	"connectors/saveServer":                        endpointOwnerOnly,
	"connectors/setServerEnabled":                  endpointOwnerOnly,
	"connectors/watchServers":                      endpointOwnerOnly,
	"officeKit/generation":                         endpointOwnerOnly,
	"officeKit/render":                             endpointOwnerOnly,
	"speech/configure":                             endpointOwnerOnly,
	"readAloud/configure":                          endpointOwnerOnly,
	"readAloud/follow":                             endpointOwnerOnly,
	"readAloud/plan":                               endpointOwnerOnly,
	"readAloud/sample":                             endpointOwnerOnly,
	"readAloud/synthesize":                         endpointOwnerOnly,
	"claudeCodeMods/pressBand":                     endpointOwnerOnly,
	"claudeCodeMods/watchBand":                     endpointOwnerOnly,
	"cotTranslation/limits":                        endpointOwnerOnly,
	"cotTranslation/translate":                     endpointOwnerOnly,
	"cuaAccess/applicationIcons":                   endpointOwnerOnly,
	"cuaAccess/applications":                       endpointOwnerOnly,
	"cuaAccess/enablePersistentPtc":                endpointOwnerOnly,
	"cuaAccess/openSettings":                       endpointOwnerOnly,
	"cuaAccess/ptcConfiguration":                   endpointOwnerOnly,
	"cuaAccess/requestPermission":                  endpointOwnerOnly,
	"cuaAccess/retryApproval":                      endpointOwnerOnly,
	"cuaAccess/revoke":                             endpointOwnerOnly,
	"cuaAccess/systemStatus":                       endpointOwnerOnly,
	"dynamicCordisRunner/getClientCode":            endpointOwnerOnly,
	"dynamicCordisRunner/inventory":                endpointOwnerOnly,
	"dynamicCordisRunner/invoke":                   endpointOwnerOnly,
	"dynamicCordisRunner/reportClientGuardFailure": endpointOwnerOnly,
	"dynamicCordisRunner/reportRenderFailure":      endpointOwnerOnly,
	"dynamicCordisRunner/resolveInspectQuery":      endpointOwnerOnly,
	"dynamicCordisRunner/resolveRequestRun":        endpointOwnerOnly,
	"dynamicCordisRunner/runHostHalf":              endpointOwnerOnly,
	"dynamicCordisRunner/settleUserRun":            endpointOwnerOnly,
	"dynamicCordisRunner/stopFromPanel":            endpointOwnerOnly,
	"dynamicCordisRunner/syncInspectManifest":      endpointOwnerOnly,
	"dynamicCordisRunner/undefineFromPanel":        endpointOwnerOnly,
	"sessionFeedback/record":                       endpointOwnerOnly,
	"messageFeedback/delete":                       endpointOwnerOnly,
	"messageFeedback/list":                         endpointOwnerOnly,
	"messageFeedback/put":                          endpointOwnerOnly,
	"pluginInventory/list":                         endpointOwnerOnly,
	"mcpManager/probe":                             endpointOwnerOnly,
	"mcpManager/restart":                           endpointOwnerOnly,
	"mcpManager/watch":                             endpointOwnerOnly,
	"permissionPresets/catalog":                    endpointOwnerOnly,
	"permissionPresets/set":                        endpointOwnerOnly,
	"llm/discoverModels":                           endpointOwnerOnly,
	"web/listProviders":                            endpointOwnerOnly,
	"agentPresets/list":                            endpointOwnerOnly,
	"agentPresets/read":                            endpointOwnerOnly,
	"agentPresets/select":                          endpointOwnerOnly,
	"agentTeams/setEnabled":                        endpointOwnerOnly,
	"schedule/catalog":                             endpointOwnerOnly,
	"schedule/create":                              endpointOwnerOnly,
	"schedule/deliveryLimits":                      endpointOwnerOnly,
	"schedule/deleteInactive":                      endpointOwnerOnly,
	"schedule/edit":                                endpointOwnerOnly,
	"schedule/history":                             endpointOwnerOnly,
	"schedule/list":                                endpointOwnerOnly,
	"schedule/run":                                 endpointOwnerOnly,
	"schedule/view":                                endpointOwnerOnly,
	"subagents/interruptByUser":                    endpointOwnerOnly,
	"subagents/prompt":                             endpointOwnerOnly,
	"subagents/selectModelByUser":                  endpointOwnerOnly,
	"liveshareShares/audit":                        endpointOwnerOnly,
	"liveshareShares/capabilities":                 endpointOwnerOnly,
	"liveshareShares/create":                       endpointOwnerOnly,
	"liveshareShares/addSessions":                  endpointOwnerOnly,
	"liveshareShares/identity":                     endpointOwnerOnly,
	"liveshareShares/list":                         endpointOwnerOnly,
	"liveshareShares/reconnect":                    endpointOwnerOnly,
	"liveshareShares/relay":                        endpointOwnerOnly,
	"liveshareShares/setCapabilities":              endpointOwnerOnly,
	"liveshareShares/setRelay":                     endpointOwnerOnly,
	"liveshareShares/stop":                         endpointOwnerOnly,
	"liveshareShares/testPublish":                  endpointOwnerOnly,
	"liveshareShares/testRelay":                    endpointOwnerOnly,
	"liveshareShares/updatePermissions":            endpointOwnerOnly,
}

// viewerForwardedEvents are the Session notifications the share policy
// forwards to a served reader.
var viewerForwardedEvents = []string{
	"event:api-session/activity",
	"event:api-session/added",
	"event:api-session/error",
	"event:api-session/removed",
	"event:api-session/status",
}

// ReaderPolicyEndpoints lists the endpoints the share-viewer policy decides, in
// sorted order (the callers compare sets, not order).
func ReaderPolicyEndpoints(classes map[string]string) []string {
	keys := make([]string, 0, len(classes))
	for key := range classes {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	out := []string{}
	for _, key := range keys {
		if len(classes[key]) >= len("reader-") && classes[key][:len("reader-")] == "reader-" {
			out = append(out, key)
		}
	}
	return out
}

// AssertSameViewerActions asserts two action sets name exactly the same keys,
// reporting both directions.
func AssertSameViewerActions(actual, expected []string, label string) error {
	actualSet := map[string]bool{}
	for _, action := range actual {
		actualSet[action] = true
	}
	expectedSet := map[string]bool{}
	for _, action := range expected {
		expectedSet[action] = true
	}
	missing := []string{}
	unexpected := []string{}
	for _, action := range expected {
		if !actualSet[action] {
			missing = append(missing, action)
		}
	}
	for _, action := range actual {
		if !expectedSet[action] {
			unexpected = append(unexpected, action)
		}
	}
	sort.Strings(missing)
	sort.Strings(unexpected)
	if len(missing) == 0 && len(unexpected) == 0 {
		return nil
	}
	return &viewerActionSetError{Label: label, Missing: missing, Unexpected: unexpected}
}

// viewerActionSetError is the load-time assertion failure.
type viewerActionSetError struct {
	Label      string
	Missing    []string
	Unexpected []string
}

func (e *viewerActionSetError) Error() string {
	return "liveshare: " + e.Label + " must name exactly the same actions; missing " +
		jsonArray(e.Missing) + "; unexpected " + jsonArray(e.Unexpected)
}

// jsonArray renders one string slice the way JSON.stringify does.
func jsonArray(values []string) string {
	out := "["
	for index, value := range values {
		if index > 0 {
			out += ","
		}
		out += "\"" + value + "\""
	}
	return out + "]"
}
