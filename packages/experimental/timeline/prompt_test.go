// Port of DSH packages/experimental/timeline/tests/prompt.spec.ts: compact
// plain-language report output validation.

package timeline

import (
	"encoding/json"
	"strings"
	"testing"
)

func summaryResponse(t *testing.T, progress []string) string {
	t.Helper()
	encoded, err := json.Marshal(map[string]any{"progress": progress, "uncertainties": []any{}, "userActions": []any{}})
	if err != nil {
		t.Fatal(err)
	}
	return string(encoded)
}

func TestAcceptsShortEnglishAndChineseOutput(t *testing.T) {
	summary, err := parseSummary(summaryResponse(t, []string{
		"Opening another plan now keeps the selected task.",
		"Next, check that older plans still open.",
	}), "en")
	if err != nil || len(summary.Progress) != 2 {
		t.Fatalf("english = %#v, %v", summary, err)
	}
	summary, err = parseSummary(summaryResponse(t, []string{
		"切换计划后，所选任务仍会保留。", "下一步检查旧计划能否正常打开。",
	}), "zh-CN")
	if err != nil || summary.Uncertainties == nil || len(summary.Uncertainties) != 0 {
		t.Fatalf("chinese = %#v, %v", summary, err)
	}
}

func TestRejectsLongSentencesCodeAndTooManyEntries(t *testing.T) {
	for name, test := range map[string]struct {
		text     string
		language string
	}{
		"long english":   {summaryResponse(t, []string{"Ready.", strings.Repeat("x", 321)}), "en"},
		"code":           {summaryResponse(t, []string{"Changed `activeTreeId`."}), "en"},
		"newline":        {summaryResponse(t, []string{"The guide is ready.\nCheck it now."}), "en"},
		"long chinese":   {summaryResponse(t, []string{strings.Repeat("一", 161)}), "zh-CN"},
		"five entries":   {summaryResponse(t, []string{"One.", "Two.", "Three.", "Four.", "Five."}), "en"},
		"unknown length": {summaryResponse(t, []string{strings.Repeat("x", 321)}), "en"},
	} {
		if _, err := parseSummary(test.text, test.language); err == nil {
			t.Fatalf("%s was accepted", name)
		}
	}
}

func TestSelectsTheLimitOfEachLineByScript(t *testing.T) {
	if summary, err := parseSummary(summaryResponse(t, []string{strings.Repeat("一", 160)}), ""); err != nil || len(summary.Progress) != 1 {
		t.Fatalf("160 chinese characters: %#v, %v", summary, err)
	}
	for name, text := range map[string]string{
		"chinese":  summaryResponse(t, []string{strings.Repeat("一", 161)}),
		"japanese": summaryResponse(t, []string{strings.Repeat("あ", 161)}),
	} {
		if _, err := parseSummary(text, ""); err == nil || !strings.Contains(err.Error(), "Use at most 160 characters for Chinese or Japanese") {
			t.Fatalf("%s: %v", name, err)
		}
	}
	if summary, err := parseSummary(summaryResponse(t, []string{strings.Repeat("x", 320)}), ""); err != nil || len(summary.Progress) != 1 {
		t.Fatalf("320 latin characters: %#v, %v", summary, err)
	}
	if summary, err := parseSummary(summaryResponse(t, []string{strings.Repeat("x", 200) + " 保存"}), ""); err != nil || len(summary.Progress) != 1 {
		t.Fatalf("mixed text: %#v, %v", summary, err)
	}
	if _, err := parseSummary(summaryResponse(t, []string{strings.Repeat("x", 321)}), ""); err == nil {
		t.Fatal("321 latin characters were accepted")
	}
}

func TestRejectsAnOversizedMalformedReportWithBoundedDiagnostics(t *testing.T) {
	progress := make([]any, 20000)
	encoded, err := json.Marshal(map[string]any{"progress": progress, "uncertainties": []any{}, "userActions": []any{}})
	if err != nil {
		t.Fatal(err)
	}
	_, err = parseSummary(string(encoded), "en")
	if err == nil {
		t.Fatal("an oversized malformed report was accepted")
	}
	if len(err.Error()) >= 4096 {
		t.Fatalf("diagnostic is %d bytes", len(err.Error()))
	}
}

func TestKeepsBoundedUsefulSentences(t *testing.T) {
	progress := []string{
		"The restart check passed.",
		"The saved plan and all its completed tasks were still present when the user opened the same session after a restart.",
	}
	if len(strings.Split(progress[1], " ")) <= 20 {
		t.Fatal("fixture sentence is too short")
	}
	summary, err := parseSummary(summaryResponse(t, progress), "en")
	if err != nil || len(summary.Progress) != 2 || summary.Progress[0] != progress[0] || summary.Progress[1] != progress[1] {
		t.Fatalf("summary = %#v, %v", summary, err)
	}
	for name, test := range map[string]struct {
		text     string
		language string
	}{
		"chinese 51": {summaryResponse(t, []string{strings.Repeat("一", 51)}), "zh-CN"},
		"latin 101":  {summaryResponse(t, []string{strings.Repeat("x", 101)}), "en"},
		"two sentences": {
			summaryResponse(t, []string{"The guide is ready. Check it now."}), "en",
		},
		"chinese two": {summaryResponse(t, []string{"指南已完成。请查看。"}), "zh-CN"},
	} {
		if summary, err := parseSummary(test.text, test.language); err != nil || len(summary.Progress) != 1 {
			t.Fatalf("%s: %#v, %v", name, summary, err)
		}
	}
}

func TestKeepsAShortPreviewAndAcceptedNextSteps(t *testing.T) {
	progress := []string{
		"The planner keeps saved changes after restart.",
		"A restart check preserved the edited plan and completed work.",
		"Recovery after an interrupted save still needs a check.",
		"Next, test that interruption before the release.",
	}
	summary, err := parseSummary(summaryResponse(t, progress), "en")
	if err != nil || len(summary.Progress) != 4 {
		t.Fatalf("summary = %#v, %v", summary, err)
	}
	for index, line := range progress {
		if summary.Progress[index] != line {
			t.Fatalf("progress[%d] = %q, want %q", index, summary.Progress[index], line)
		}
	}
}

func TestKeepsConciseOutputRulesInEveryAddedLanguage(t *testing.T) {
	for _, test := range []struct{ language, text string }{
		{"ja", "別の計画を開いても、選択したタスクが保持されます。"},
		{"es", "El plan conserva la tarea seleccionada."},
		{"fr", "Le plan conserve la tâche sélectionnée."},
		{"de", "Der Plan behält die ausgewählte Aufgabe."},
		{"ru", "План сохраняет выбранную задачу."},
		{"pt", "O plano mantém a tarefa selecionada."},
	} {
		summary, err := parseSummary(summaryResponse(t, []string{test.text}), test.language)
		if err != nil || len(summary.Progress) != 1 || summary.Progress[0] != test.text {
			t.Fatalf("%s: %#v, %v", test.language, summary, err)
		}
	}
	if _, err := parseSummary(summaryResponse(t, []string{strings.Repeat("あ", 161)}), "ja"); err == nil {
		t.Fatal("an oversized Japanese line was accepted")
	}
	if summary, err := parseSummary(summaryResponse(t, []string{"完了しました。次を確認します。"}), "ja"); err != nil || len(summary.Progress) != 1 {
		t.Fatalf("japanese two sentences: %#v, %v", summary, err)
	}
	words := make([]string, 41)
	for index := range words {
		words[index] = "palavra"
	}
	if _, err := parseSummary(summaryResponse(t, []string{strings.Join(words, " ")}), "pt"); err == nil {
		t.Fatal("an oversized Portuguese line was accepted")
	}
}

func TestStripsJSONFencesAndRequiresAReportObject(t *testing.T) {
	fenced := "```json\n" + summaryResponse(t, []string{"Ready."}) + "\n```"
	if summary, err := parseSummary(fenced, "en"); err != nil || len(summary.Progress) != 1 {
		t.Fatalf("fenced summary = %#v, %v", summary, err)
	}
	for _, text := range []string{"not json", "{}", summaryResponse(t, nil)} {
		if _, err := parseSummary(text, "en"); err == nil {
			t.Fatalf("%q was accepted", text)
		}
	}
}
