//go:build live

// The same M2 journey with the REAL DeepSeek model (HANDOFF.md §3 阶段 1.8,
// DSH decision D13). Build-tagged so no default `go test ./...` needs a key or
// the network; it also skips when DEEPSEEK_API_KEY is absent. The key is only
// read from the environment: never logged, written, or echoed.
//
//	export DEEPSEEK_API_KEY=...        # never commit this
//	DEEPSEEK_MODEL=deepseek-chat go test -tags purego,live -run TestLiveM2Journey ...
//	ZEOKEEL_M2_MODEL=<model id>        # optional; DEEPSEEK_MODEL wins

package m2journey

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/gatewaytest"
	deepseekauth "github.com/zeokeel/zeokeel/packages/account/deepseek-auth"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	userapproval "github.com/zeokeel/zeokeel/packages/interaction/user-approval"
	llmdeepseekapikey "github.com/zeokeel/zeokeel/packages/llm/llm-deepseek-api-key"
	launchenvironment "github.com/zeokeel/zeokeel/packages/util/launch-environment"
)

// liveProvider is the official DeepSeek route.
const liveProvider = "deepseek-official"

// TestLiveM2Journey drives create → prompt → real streaming answer → a real
// bash call that needs approval (rejected once, then approved) → turn/end →
// durable log, against the real model.
func TestLiveM2Journey(t *testing.T) {
	apiKey := os.Getenv("DEEPSEEK_API_KEY")
	if apiKey == "" {
		t.Skip("DEEPSEEK_API_KEY is not set: the live journey needs a real key (D13); TestM2JourneyCreatePromptBashApprovalTurnEnd covers the same path with a scripted model")
	}
	model := os.Getenv("DEEPSEEK_MODEL")
	if model == "" {
		model = os.Getenv("ZEOKEEL_M2_MODEL")
	}
	if model == "" {
		model = "deepseek-chat"
	}
	t.Logf("live provider=%s model=%s (key present, never printed)", liveProvider, model)

	h := composeJourney(t, options{
		provider: liveProvider,
		model:    model,
		mode:     "workspace-write",
		extra: []gatewaytest.Step{
			{Plugin: provideLaunchEnvironment{}, Config: nil},
			{Plugin: deepseekauth.Plugin{}, Config: nil},
			{Plugin: llmdeepseekapikey.Plugin{}, Config: map[string]any{
				"models": []any{map[string]any{"id": model}},
			}},
		},
	})
	if models, err := h.llm.ListModels(liveProvider); err != nil || len(models) == 0 {
		t.Fatalf("the live provider advertises no model (%v): the key was not resolvable", err)
	}

	// The same approval plane as the scripted journey: reject once, then grant.
	decisions := []userapproval.ApprovalOutcome{
		userapproval.OutcomeRejected,
		userapproval.OutcomeAllowedOnce,
	}
	var mu sync.Mutex
	asked := 0
	if _, err := userapproval.OnRequest(h.Host.Root, func(_ context.Context, request userapproval.ApprovalRequestEvent, next func() (userapproval.ApprovalOutcome, error)) (userapproval.ApprovalOutcome, error) {
		mu.Lock()
		defer mu.Unlock()
		asked++
		if len(decisions) == 0 {
			return userapproval.OutcomeUnavailable, nil
		}
		outcome := decisions[0]
		decisions = decisions[1:]
		return outcome, nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := tools.OnPreExecute(h.Host.Root, func(_ context.Context, exec *tools.ToolExecution, next func() (tools.PreToolDecision, error)) (tools.PreToolDecision, error) {
		if exec == nil || exec.Name != "bash" {
			return next()
		}
		return tools.AskDecision("The live journey asks before running a shell command.",
			map[string]string{"en": "Run the shell command?"}), nil
	}); err != nil {
		t.Fatal(err)
	}

	liveMarker := "m2-live.txt"
	sessionID := h.createSession(t)
	live, ok := h.sessions.Get(session.SessionID(sessionID))
	if !ok {
		t.Fatalf("created Session %s is not in the store", sessionID)
	}
	if err := h.presets.Set(live, "workspace-write"); err != nil {
		t.Fatalf("permission preset switch: %v", err)
	}

	mux := h.Host.Dial(t)
	mux.Open("follow", "session/follow",
		`{"request":{"address":{"kind":"session","sessionId":`+jsonString(sessionID)+`},"assistantStream":true}}`)

	h.prompt(t, sessionID, "m2-live-request",
		"Use the bash tool to write the exact text live-ok into the file "+liveMarker+
			" in the current directory. If the tool call is rejected, retry the exact same command once. "+
			"Afterwards answer in one short sentence.")

	var frames []string
	for {
		frame := mux.Read()
		frames = append(frames, frame)
		if strings.Contains(frame, `"type":"turn/end"`) {
			break
		}
		if len(frames) > 20000 {
			t.Fatalf("follow delivered %d frames without turn/end", len(frames))
		}
	}
	journal := assertWireShapeLoose(t, frames)
	if !containsString(journal, string(session.EventTurnEnd)) {
		t.Fatalf("no turn/end in %v", journal)
	}
	if !containsString(journal, userapproval.EventAsked) {
		t.Fatalf("the live journey never asked for approval: %v", journal)
	}
	mu.Lock()
	askCount := asked
	mu.Unlock()
	t.Logf("live journey: %d frames, %d approvals asked, journal %v", len(frames), askCount, journal)

	// The approved command ran on the real shell and wrote the file.
	data, err := os.ReadFile(filepath.Join(h.workspace, liveMarker))
	if err != nil || strings.TrimSpace(string(data)) != "live-ok" {
		t.Fatalf("%s = %q (%v)", liveMarker, data, err)
	}
	// The turn is durable and replays.
	path, size := h.waitStored(t, live)
	if size <= 0 {
		t.Fatalf("artifact %q is empty", path)
	}
	header, replayed := h.waitReplay(t, live)
	if string(header.ID) != sessionID || len(replayed) == 0 {
		t.Fatalf("reopen: header %v, %d events", header.ID, len(replayed))
	}
	_, assistant := messageTexts(t, replayed)
	if len(assistant) == 0 {
		t.Fatal("no assistant message replayed")
	}
	t.Logf("live journey durable: %s (%d bytes), replayed %d events, last answer %q",
		path, size, len(replayed), assistant[len(assistant)-1])
}

// provideLaunchEnvironment publishes the process environment snapshot the
// credentials fallback reads, so DEEPSEEK_API_KEY resolves without being
// copied anywhere.
type provideLaunchEnvironment struct{}

func (provideLaunchEnvironment) Name() string { return "m2-launch-environment" }

func (provideLaunchEnvironment) Activate(ctx cordis.Context, _ cordis.Value) error {
	snapshot := launchenvironment.CreateLaunchEnvironmentSnapshot([]launchenvironment.LaunchEnvironmentLayerInput{{
		Source: launchenvironment.SourceProcess,
		Values: processEnvironment(),
	}})
	_, err := ctx.Provide(launchenvironment.LaunchEnvironmentKey, snapshot)
	return err
}

// processEnvironment snapshots os.Environ as a lookup map.
func processEnvironment() map[string]string {
	values := map[string]string{}
	for _, entry := range os.Environ() {
		if name, value, ok := strings.Cut(entry, "="); ok {
			values[name] = value
		}
	}
	return values
}
