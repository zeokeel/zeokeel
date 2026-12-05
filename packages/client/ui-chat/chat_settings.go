// Port of DSH packages/client/ui-chat/src/chat-settings.ts.
//
// Chat display preferences stored in the Host user-settings document.

package uichat

import "github.com/zeokeel/zeokeel/third_party/schemastery"

// Settings namespace and fields owned by the Chat target.
const (
	ChatSettingsNamespace = "ui-chat"
	TranscriptViewField   = "transcriptView"
	CollapseTimingField   = "collapseTiming"
	FoldedRepliesField    = "foldedReplies"
)

// CollapseTimings are the points when a completed Turn returns to its historical presentation.
var CollapseTimings = []string{"completion", "next-input"}

// DefaultCollapseTiming preserves completion-time folding when no timing preference is saved.
const DefaultCollapseTiming = "completion"

// FoldedReplies are the Assistant replies kept visible while a completed Turn folds its process.
var FoldedReplies = []string{"all", "final"}

// DefaultFoldedReplies keeps every Assistant reply visible when no preference is saved.
const DefaultFoldedReplies = "all"

// TranscriptViewModes are the work-details presentation modes a user can choose.
var TranscriptViewModes = []string{"compact", "standard", "detailed", "verbose"}

// LegacyTranscriptViewMode is the saved value from the two-mode generation of
// this setting; read as `detailed`, never offered or written back.
const LegacyTranscriptViewMode = "normal"

// LegacyExpandedTranscriptViewMode is read as `detailed`, without being offered or written back.
const LegacyExpandedTranscriptViewMode = "expanded"

// transcriptViewSettingValues are every value the durable field accepts.
var transcriptViewSettingValues = append(append([]string{}, TranscriptViewModes...), LegacyTranscriptViewMode, LegacyExpandedTranscriptViewMode)

// DefaultTranscriptViewMode is the default work details for non-Desktop Web clients.
const DefaultTranscriptViewMode = "detailed"

// PerformanceUsageModes are the performance and usage detail levels accepted by user settings.
var PerformanceUsageModes = []string{"compact", "detailed"}

// DefaultPerformanceUsage preserves detailed accounting for users without an explicit preference.
const DefaultPerformanceUsage = "detailed"

// DefaultLinkOpening preserves the built-in browser for users without an explicit preference.
const DefaultLinkOpening = "sidebar"

// ChatSettings is the durable Chat section shared by the Host schema and browser scope.
type ChatSettings struct {
	TranscriptView   *string `json:"transcriptView,omitempty"`
	CollapseTiming   string  `json:"collapseTiming,omitempty"`
	FoldedReplies    string  `json:"foldedReplies,omitempty"`
	PerformanceUsage string  `json:"performanceUsage"`
	LinkOpening      string  `json:"linkOpening"`
}

func anyStrings(list []string) []any {
	out := make([]any, len(list))
	for i, s := range list {
		out[i] = s
	}
	return out
}

// ChatSettingsFields builds the durable Chat field schemas (DSH
// `ChatSettingsFields`, in its key order); each call returns fresh schemas.
func ChatSettingsFields() map[string]*schemastery.Schema {
	return map[string]*schemastery.Schema{
		CollapseTimingField: schemastery.Union(anyStrings(CollapseTimings)...).Default(DefaultCollapseTiming),
		FoldedRepliesField:  schemastery.Union(anyStrings(FoldedReplies)...).Default(DefaultFoldedReplies),
		"linkOpening":       schemastery.Union("sidebar", "new-tab").Default(DefaultLinkOpening),
		"performanceUsage":  schemastery.Union(anyStrings(PerformanceUsageModes)...).Default(DefaultPerformanceUsage),
		// Missing and unrecognized modes defer to the client's default.
		TranscriptViewField: schemastery.Union(anyStrings(transcriptViewSettingValues)...).Loose(),
	}
}

// chatSettingsOrder is the DSH key order of ChatSettingsFields.
var chatSettingsOrder = []string{CollapseTimingField, FoldedRepliesField, "linkOpening", "performanceUsage", TranscriptViewField}

// ChatSettingsSchema is the schema for shared configuration values.
var ChatSettingsSchema = func() *schemastery.Schema {
	fields := ChatSettingsFields()
	list := make([]schemastery.Prop, 0, len(chatSettingsOrder))
	for _, key := range chatSettingsOrder {
		list = append(list, schemastery.Field(key, fields[key]))
	}
	return schemastery.Object(list...)
}()
