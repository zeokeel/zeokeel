// Port of DSH packages/experimental/timeline/src/policy.ts.

package timeline

import (
	"math"
	"strings"
)

// TimelineConfigID is the profile entry id used by the Timeline settings form.
const TimelineConfigID = "timeline-experimental"

// MinuteMs: reports and the sidebar never operate below minute resolution.
const MinuteMs = 60000

// PromptLimit is the maximum number of characters in one editable prompt.
const PromptLimit = 32768

// Default report cadence (also used while the client loads its configuration).
var defaultReportCadence = struct {
	IntervalMs    float64
	RollupFactors []float64
}{IntervalMs: 15 * MinuteMs, RollupFactors: []float64{4, 4}}

// HistoryMs is the display window in milliseconds.
const HistoryMs = 7 * 24 * 60 * MinuteMs

// MaxAnnotations is the maximum active discussions in one Session.
const MaxAnnotations = 512

// OutputLanguages are the languages Timeline can request from the model.
var OutputLanguages = []string{"en", "zh-CN", "ja", "es", "fr", "de", "ru", "pt"}

// Languages include the current app language and the agent's own choice.
var Languages = append([]string{"ui", "chat"}, OutputLanguages...)

// LanguageText is the fixed text of one output language.
type LanguageText struct {
	Label      string
	NoActivity string
	Priority   string
}

// languageText: native names also identify the required language in model instructions.
var languageText = map[string]LanguageText{
	"en":    {Label: "English", NoActivity: "No activity.", Priority: "Timeline priority changed"},
	"zh-CN": {Label: "简体中文", NoActivity: "无活动。", Priority: "时间线优先级已更改"},
	"ja":    {Label: "日本語", NoActivity: "活動はありません。", Priority: "タスクの優先度が変更されました"},
	"es":    {Label: "Español", NoActivity: "Sin actividad.", Priority: "Cambió la prioridad de las tareas"},
	"fr":    {Label: "Français", NoActivity: "Aucune activité.", Priority: "La priorité des tâches a changé"},
	"de":    {Label: "Deutsch", NoActivity: "Keine Aktivität.", Priority: "Aufgabenpriorität geändert"},
	"ru":    {Label: "Русский", NoActivity: "Нет активности.", Priority: "Приоритет задач изменён"},
	"pt":    {Label: "Português (Brasil)", NoActivity: "Sem atividade.", Priority: "A prioridade das tarefas mudou"},
}

// ProgressPrecisions are the supported counts of displayed decimal places.
var ProgressPrecisions = []float64{0, 1, 2, 3}

// appLanguage resolves Harness language tags; unsupported language packs use English output.
func appLanguage(locale string) string {
	primary := strings.Split(strings.ToLower(locale), "-")[0]
	if primary == "zh" {
		return "zh-CN"
	}
	for _, language := range OutputLanguages {
		if language == primary {
			return language
		}
	}
	return "en"
}

// outputLanguage resolves the language Timeline requires of the model; ""
// when following the chat sets no requirement.
func outputLanguage(language, uiLanguage string) string {
	if language == "chat" {
		return ""
	}
	if language == "ui" {
		return uiLanguage
	}
	return language
}

// fixedText selects the text that Timeline writes without the model.
func fixedText(language, uiLanguage string) LanguageText {
	selected := outputLanguage(language, uiLanguage)
	if selected == "" {
		selected = uiLanguage
	}
	return languageText[selected]
}

// taskLanguageInstruction: language applies only to saved task-tree content.
func taskLanguageInstruction(language string) string {
	return "For Timeline task-tree content only, write titles, descriptions, progress notes, results, and discussion replies in " + languageText[language].Label + ". Follow the user's language instructions for all other work and conversation."
}

// languageInstruction is the fixed policy used only in independent report queries.
func languageInstruction(language string) string {
	return "All titles, descriptions, user-facing texts must be written in " + languageText[language].Label + "."
}

// minuteAt rounds a timestamp down to a whole minute.
func minuteAt(time float64) float64 { return math.Floor(time/MinuteMs) * MinuteMs }
