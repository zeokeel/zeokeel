// Port of DSH packages/client/ui-conversation/src/submission-settings.ts.
//
// Busy-Enter preference stored in the Host user-settings document.

package uiconversation

import "github.com/zeokeel/zeokeel/third_party/schemastery"

// ConversationSettingsNamespace is the settings namespace owned by the conversation plugin.
const ConversationSettingsNamespace = "ui-conversation"

// BusyEnterField carries the delivery mode for plain Enter while an agent is busy.
const BusyEnterField = "busyEnter"

// BusyEnterBehaviors are accepted at settings and input boundaries.
var BusyEnterBehaviors = []string{"queue", "steer"}

// DefaultBusyEnterBehavior preserves Enter-as-Queue for running conversations.
const DefaultBusyEnterBehavior = "queue"

// ConversationSettings is the durable conversation section.
type ConversationSettings struct {
	BusyEnter string `json:"busyEnter"`
}

// busyEnterSchema is DSH `ConversationSettingsFields[BUSY_ENTER_FIELD]`.
func busyEnterSchema() *schemastery.Schema {
	return schemastery.Union("queue", "steer").Default(DefaultBusyEnterBehavior)
}

// ConversationSettingsSchema is the schema for shared configuration values.
var ConversationSettingsSchema = schemastery.Object(schemastery.Field(BusyEnterField, busyEnterSchema()))
