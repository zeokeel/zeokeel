// Port of DSH packages/session/session-format-v3-to-v4/src/extension-identities.ts.
//
// Fixed V3 event vocabulary and namespaced historical opaque events.

package sessionformatv3tov4

import sf "github.com/zeokeel/zeokeel/packages/session/session-format"

// ReleasedV3EventTypes (`RELEASED_V3_EVENT_TYPES`) lists the first-party event
// names understood by the released V3 reader, independent of the installed
// writer. This historical list must not inherit additions or removals from the
// current Session event list.
var ReleasedV3EventTypes = map[string]bool{
	"agent-preset/selected":                  true,
	"agent/inbox/spliced":                    true,
	"approval/asked":                         true,
	"approval/decided":                       true,
	"approval/policy":                        true,
	"assistant/attempt":                      true,
	"assistant/message":                      true,
	"command/done":                           true,
	"command/run":                            true,
	"compaction/end":                         true,
	"compaction/prune":                       true,
	"compaction/start":                       true,
	"compaction/summary":                     true,
	"deliverables/presented":                 true,
	"feedback/message-delete":                true,
	"feedback/message-put":                   true,
	"feedback/record":                        true,
	"goal/change":                            true,
	"hook/invoked":                           true,
	"hook/result":                            true,
	"image/offload":                          true,
	"llm/retry":                              true,
	"llm/retry-started":                      true,
	"model/selection":                        true,
	"permission/preset":                      true,
	"plan/mode":                              true,
	"request/context":                        true,
	"request/header":                         true,
	"sandbox/mode":                           true,
	"schedule/change":                        true,
	"session-log-deepseek/delivery-accepted": true,
	"session/end-seed":                       true,
	"session/title":                          true,
	"session/title-llm-request":              true,
	"step/end":                               true,
	"step/start":                             true,
	"subagent/catalog":                       true,
	"subagent/descriptor":                    true,
	"subagent/model-selection-policy":        true,
	"system/message":                         true,
	"team/member":                            true,
	"team/message/delivered":                 true,
	"team/message/queued":                    true,
	"team/task":                              true,
	"todo/write":                             true,
	"tool-workflow/agent-end":                true,
	"tool-workflow/agent-start":              true,
	"tool-workflow/run-end":                  true,
	"tool-workflow/run-start":                true,
	"tool/call":                              true,
	"tool/ptc-dispatch":                      true,
	"tool/ptc-dispatch-start":                true,
	"tool/result":                            true,
	"turn/end":                               true,
	"turn/start":                             true,
	"user/message":                           true,
	"web/deepseek-search-llm-request":        true,
	"workspace/changes":                      true,
}

// NamespaceV3OpaqueEvent keeps unknown ignorable events opaque after header
// promotion: it returns the same event or an ignorable namespaced event
// retaining its payload and coordinates.
func NamespaceV3OpaqueEvent(event sf.Event) sf.Event {
	if event.At("ignorable") == true && !ReleasedV3EventTypes[sf.EventType(event)] {
		return event.With("type", "plugin:"+jsString(event.At("type")), "ignorable", true)
	}
	return event
}
