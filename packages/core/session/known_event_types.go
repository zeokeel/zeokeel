// Port of DSH packages/core/session/src/known-event-types.ts (generated in
// DSH by scripts/gen-persistence-catalog.ts; kept in sync here by
// known_event_types_test.go against the v4 persistence schema).

package session

// KnownSessionEventTypes is every SessionEventMap member declared in DSH — the
// event vocabulary this build understands. The persistence read path refuses
// to interpret a log containing a type outside this set unless the event
// carries the envelope's `ignorable` marker. Treat it as read-only.
var KnownSessionEventTypes = map[string]bool{
	"action-cards/decision":                  true,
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
	"developer/message":                      true,
	"feedback/message-delete":                true,
	"feedback/message-put":                   true,
	"feedback/record":                        true,
	"goal/change":                            true,
	"hook/invoked":                           true,
	"hook/result":                            true,
	"image/offload":                          true,
	"job/registered":                         true,
	"job/settled":                            true,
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
	"team/mode":                              true,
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
	"working-directory/change":               true,
	"workspace-root/change":                  true,
	"workspace/changes":                      true,
}

// MessageProjectionEventTypes are the event types whose model-visible effects
// require an explicit pure interpreter (SessionMessageProjection).
var MessageProjectionEventTypes = map[string]bool{
	"image/offload": true,
}
