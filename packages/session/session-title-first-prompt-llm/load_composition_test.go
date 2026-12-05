// Port of DSH packages/session/session-title-first-prompt-llm/tests/
// loader-composition.spec.ts, first case: the title service and one model
// provider load through the real Loader with the required deployment policy.
//
// Not ported from that file: "titles a session on an inherited pi-ai route that
// cannot stop reasoning" — it drives @deepseek-ai/dsh-llm-pi-ai against
// llm-pi-ai/tests/mock-server.ts (an Anthropic-SSE mock server). The Go build
// has no mock-server counterpart for that route, so the composition cannot be
// reproduced; the effort-inheritance behaviour it observes is covered by
// TestSelectsTheLeastSupportedReasoningEffort.

package sessiontitlefirstpromptllm

import (
	"os"
	"path/filepath"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
	appboot "github.com/zeokeel/zeokeel/packages/boot/app-boot"
	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	"github.com/zeokeel/zeokeel/packages/session/session-projection"
	sessiontitle "github.com/zeokeel/zeokeel/packages/session/session-title"
	"github.com/zeokeel/zeokeel/third_party/loader"
)

const loaderComposition = `- name: '@deepseek-ai/dsh-llm'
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
    maxInputBytes: 1000
    maxOutputTokens: 32
    timeoutMs: 1000
    provider: title-route
    model: title-model
`

// loaderModules is DSH's `context.loader.internal.import` module map.
func loaderModules() map[string]registry.Factory {
	return map[string]registry.Factory{
		llm.PackageName:               func() cordis.Plugin { return llm.Plugin{} },
		session.PackageName:           func() cordis.Plugin { return session.Plugin{} },
		sessionprojection.PackageName: func() cordis.Plugin { return sessionprojection.Plugin{} },
		agent.PackageName:             func() cordis.Plugin { return &agent.Plugin{} },
		sessiontitle.PackageName:      func() cordis.Plugin { return &sessiontitle.Plugin{} },
		PackageName:                   func() cordis.Plugin { return Plugin{} },
	}
}

func TestLoaderCompositionLoadsServiceAndOneModelProvider(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "cordis.yml")
	if err := os.WriteFile(path, []byte(loaderComposition), 0o600); err != nil {
		t.Fatal(err)
	}
	modules := loaderModules()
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
	// Every configured row must have activated (DSH: no unloaded entries).
	for _, entry := range l.Entries() {
		if entry.Disabled() || entry.IsGroup() {
			continue
		}
		if !entry.Active() {
			t.Fatalf("entry %s (%s) did not activate", entry.Name(), entry.ID())
		}
	}

	runtime, _ := cordis.Get(root, llm.Key)
	adapter := &recordingAdapter{script: firstTitleScript}
	if _, err := runtime.RegisterAdapter(root, []string{"title-route"}, adapter); err != nil {
		t.Fatal(err)
	}
	sessions, _ := cordis.Get(root, session.Key)
	titles, _ := cordis.Get(root, sessiontitle.Key)
	s, err := sessions.Create(root, "loader-title", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Append(session.EventTurnStart, map[string]any{"turn": 1.0}, nil); err != nil {
		t.Fatal(err)
	}
	message := appendHumanPrompt(s, "Compose a title through Loader")
	titles.Idle()
	if _, err := s.Append(session.EventRequestHeader, map[string]any{
		"header": map[string]any{"config": map[string]any{"provider": "main-route", "model": "main-model"}},
		"reason": "initial",
	}, nil); err != nil {
		t.Fatal(err)
	}
	titles.Idle()

	requests := adapter.requests()
	if len(requests) != 1 {
		t.Fatalf("%d requests", len(requests))
	}
	if requests[0].Provider != "title-route" || requests[0].Model != "title-model" {
		t.Fatalf("%s/%s", requests[0].Provider, requests[0].Model)
	}
	got := titles.Get(s)
	if got == nil || got.Title != "First-message model title" || len(got.MessageSeqs) != 1 || got.MessageSeqs[0] != message.Seq ||
		got.Source.Kind != "provider" || got.Source.Provider != Name || got.Source.Model == nil ||
		got.Source.Model.Provider != "title-route" || got.Source.Model.Model != "title-model" {
		t.Fatalf("%+v", got)
	}
}
