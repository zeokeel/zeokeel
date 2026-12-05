// Port of DSH packages/session/session-title-first-prompt-llm/tests/
// loader-composition.spec.ts, second case: a title on an inherited pi-ai route
// that cannot stop reasoning.
//
// DSH boots @deepseek-ai/dsh-llm-pi-ai from the same `cordis.yml` and points it
// at llm-pi-ai/tests/mock-server.ts (an Anthropic-SSE stand-in). This build's
// standalone mock server (packages/test-support/llm-mock-server) speaks the
// same Messages protocol, so the composition is reproduced end to end: the
// title request inherits the logged route but not its effort, so the output
// cap holds the visible title instead of max-effort thinking.

package sessiontitlefirstpromptllm

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
	appboot "github.com/zeokeel/zeokeel/packages/boot/app-boot"
	"github.com/zeokeel/zeokeel/packages/core/session"
	llmpiai "github.com/zeokeel/zeokeel/packages/llm/llm-pi-ai"
	sessiontitle "github.com/zeokeel/zeokeel/packages/session/session-title"
	llmmockserver "github.com/zeokeel/zeokeel/packages/test-support/llm-mock-server"
	"github.com/zeokeel/zeokeel/third_party/loader"
)

// TestTitlesASessionOnAnInheritedPiAiRouteThatCannotStopReasoning ports the
// second loader-composition case.
func TestTitlesASessionOnAnInheritedPiAiRouteThatCannotStopReasoning(t *testing.T) {
	t.Setenv("PI_TITLE_KEY", "test-key")
	server, err := llmmockserver.Start(llmmockserver.Options{
		Sequence:    []string{"success"},
		SuccessText: "hello",
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = server.Close() })

	composition := fmt.Sprintf(`- name: '@deepseek-ai/dsh-llm'
- name: '@deepseek-ai/dsh-session'
- name: '@deepseek-ai/dsh-session-projection'
- name: '@deepseek-ai/dsh-agent'
- name: '@deepseek-ai/dsh-session-title'
  config:
    fallbackMaxWords: 5
    fallbackMaxBytes: 40
    maxTitleBytes: 80
- name: '@deepseek-ai/dsh-session-title-first-prompt-llm'
  config:
    targetWords: 5
    targetCjkCharacters: 10
    maxInputBytes: 4096
    maxOutputTokens: 64
    timeoutMs: 60000
- name: '@deepseek-ai/dsh-llm-pi-ai'
  config:
    providers:
      gateway:
        apiKeyEnv: PI_TITLE_KEY
        api: anthropic-messages
        baseURL: %q
        reasoning: max
        models:
          - id: adaptive-model
            reasoningEfforts: { low: low, high: high, max: max }
            compat:
              forceAdaptiveThinking: true
`, server.BaseURL)

	dir := t.TempDir()
	path := filepath.Join(dir, "cordis.yml")
	if err := os.WriteFile(path, []byte(composition), 0o600); err != nil {
		t.Fatal(err)
	}
	modules := loaderModules()
	modules[llmpiai.PackageName] = func() cordis.Plugin { return &llmpiai.Plugin{} }
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	l, _, err := loader.Start(root, loader.Options{
		BaseDir: dir,
		Lookup: func(name string) (registry.Factory, bool) {
			factory, ok := modules[name]
			return factory, ok
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := appboot.MountRootInclude(l, path, nil); err != nil {
		t.Fatal(err)
	}
	root.WhenIdle()
	for _, entry := range l.Entries() {
		if entry.Disabled() || entry.IsGroup() {
			continue
		}
		if !entry.Active() {
			t.Fatalf("entry %s (%s) did not activate: %v", entry.Name(), entry.ID(), entry.ActivationError())
		}
	}

	sessions, _ := cordis.Get(root, session.Key)
	titles, _ := cordis.Get(root, sessiontitle.Key)
	s, err := sessions.Create(root, "pi-ai-title", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Append(session.EventTurnStart, map[string]any{"turn": 1}, nil); err != nil {
		t.Fatal(err)
	}
	message := appendHumanPrompt(s, "Compose a title through Loader")
	titles.Idle()
	if _, err := s.Append(session.EventRequestHeader, map[string]any{
		"header": map[string]any{"config": map[string]any{
			"provider": "gateway", "model": "adaptive-model", "reasoningEffort": "max",
		}},
		"reason": "initial",
	}, nil); err != nil {
		t.Fatal(err)
	}
	titles.Idle()

	records := server.Requests()
	if len(records) != 1 {
		t.Fatalf("%d requests", len(records))
	}
	record := records[0]
	if record.Path != "/v1/messages" {
		t.Fatalf("path = %q", record.Path)
	}
	body, ok := record.Body.(map[string]any)
	if !ok {
		t.Fatalf("body = %#v", record.Body)
	}
	if body["model"] != "adaptive-model" || body["max_tokens"] != float64(64) {
		t.Fatalf("model = %#v max_tokens = %#v", body["model"], body["max_tokens"])
	}
	if thinking, _ := body["thinking"].(map[string]any); thinking["type"] != "adaptive" {
		t.Fatalf("thinking = %#v", body["thinking"])
	}
	if output, _ := body["output_config"].(map[string]any); output["effort"] != "low" {
		t.Fatalf("output_config = %#v", body["output_config"])
	}
	got := titles.Get(s)
	if got == nil || got.Title != "hello" || len(got.MessageSeqs) != 1 || got.MessageSeqs[0] != message.Seq ||
		got.Source.Kind != "provider" || got.Source.Provider != Name || got.Source.Model == nil ||
		got.Source.Model.Provider != "gateway" || got.Source.Model.Model != "adaptive-model" {
		t.Fatalf("%+v", got)
	}
}
