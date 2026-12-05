// Go-only test helpers shared by the ported specs. The catalog under test is the
// real @deepseek-ai/dsh-session-format-catalog port, including the installed
// Session validation (`validateInstalledCurrentSessionArtifact` /
// `validateInstalledCurrentSessionHeader`) that DSH's specs reach through the
// package export, and the adopted `Session.fromRestore` helper below drives the
// ported @deepseek-ai/dsh-session (packages/core/session).

package sessionformatv3tov4_test

import (
	"encoding/json"
	"regexp"
	"testing"

	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"

	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
	catalogpkg "github.com/zeokeel/zeokeel/packages/session/session-format-catalog"
	v0tov1 "github.com/zeokeel/zeokeel/packages/session/session-format-v0-to-v1"
	v1tov2 "github.com/zeokeel/zeokeel/packages/session/session-format-v1-to-v2"
	v2tov3 "github.com/zeokeel/zeokeel/packages/session/session-format-v2-to-v3"
	v4 "github.com/zeokeel/zeokeel/packages/session/session-format-v3-to-v4"
)

// j parses a JSON literal (the TypeScript object literals of the specs).
func j(s string) sf.Value {
	v, err := sf.ParseJSON([]byte(s))
	if err != nil {
		panic(err.Error() + ": " + s)
	}
	return v
}

func o(s string) *sf.Object { return j(s).(*sf.Object) }

// rt is `JSON.parse(JSON.stringify(value))`.
func rt(v sf.Value) sf.Value { return j(sf.Stringify(v)) }

func set(types ...string) map[string]bool {
	out := map[string]bool{}
	for _, t := range types {
		out[t] = true
	}
	return out
}

func events(values ...sf.Value) []sf.Event {
	out := make([]sf.Event, len(values))
	for i, v := range values {
		if v != nil {
			out[i] = v.(*sf.Object)
		}
	}
	return out
}

func expectError(t *testing.T, err error, pattern string) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected error matching %q, got nil", pattern)
	}
	if !regexp.MustCompile(pattern).MatchString(err.Error()) {
		t.Fatalf("expected error matching %q, got %q", pattern, err.Error())
	}
}

// expectErrorText is vitest `toThrow('substring')`.
func expectErrorText(t *testing.T, err error, text string) {
	t.Helper()
	expectError(t, err, regexp.QuoteMeta(text))
}

func expectAnyError(t *testing.T, err error) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected an error, got nil")
	}
}

func expectNoError(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}

func expectEqual(t *testing.T, actual, expected sf.Value) {
	t.Helper()
	if !sf.DeepEqual(actual, expected) {
		t.Fatalf("values differ\n got: %s\nwant: %s", sf.Stringify(actual), sf.Stringify(expected))
	}
}

func expectJSON(t *testing.T, actual sf.Value, expected string) {
	t.Helper()
	expectEqual(t, actual, j(expected))
}

// matchObject mirrors vitest toMatchObject: objects match recursively by subset,
// arrays element-wise with equal length.
func matchObject(actual, expected sf.Value) bool {
	switch e := expected.(type) {
	case *sf.Object:
		a, ok := sf.AsObject(actual)
		if !ok {
			return false
		}
		for _, k := range e.Keys() {
			if !a.Has(k) || !matchObject(a.At(k), e.At(k)) {
				return false
			}
		}
		return true
	case []sf.Value:
		a, ok := sf.AsArray(actual)
		if !ok || len(a) != len(e) {
			return false
		}
		for i := range e {
			if !matchObject(a[i], e[i]) {
				return false
			}
		}
		return true
	}
	return sf.DeepEqual(actual, expected)
}

func expectMatch(t *testing.T, actual, expected sf.Value) {
	t.Helper()
	if !matchObject(actual, expected) {
		t.Fatalf("value does not match\n got: %s\nwant: %s", sf.Stringify(actual), sf.Stringify(expected))
	}
}

// must panics on an unexpected error (the test fails with the panic message).
// adoptDetached is DSH `Session.fromRestore(id, events, header, cut, 'detached')`
// over the ported @deepseek-ai/dsh-session. projections is the installed
// message-projection list (DSH passes it only for the image-offload case).
func adoptDetached(t *testing.T, artifact *sf.Artifact, projections ...*session.SessionMessageProjection) *session.Session {
	t.Helper()
	idValue, _ := artifact.Header.At("id").(string)
	id := session.SessionID(idValue)
	header, err := session.ValidateRestoredSessionHeader(id, artifact.Header)
	if err != nil {
		t.Fatalf("adopt header: %v", err)
	}
	seed := make([]session.SessionEvent, len(artifact.Events))
	for i, event := range artifact.Events {
		seed[i], err = session.EventFromValue(event)
		if err != nil {
			t.Fatalf("adopt event %d: %v", i, err)
		}
	}
	adopted, err := session.RestoreSession(id, seed, header, session.SessionLogOffset(artifact.InheritedEventCount), session.SeedDetached, projections)
	if err != nil {
		t.Fatalf("adopt session: %v", err)
	}
	return adopted
}

// derivedMessagesValue is DSH `session.deriveMessages()` as a JSON value.
func derivedMessagesValue(t *testing.T, s *session.Session) sf.Value {
	t.Helper()
	messages, err := s.DeriveMessages()
	if err != nil {
		t.Fatalf("deriveMessages: %v", err)
	}
	raw, err := json.Marshal(messages)
	if err != nil {
		t.Fatalf("marshal messages: %v", err)
	}
	value, err := sf.ParseJSON(raw)
	if err != nil {
		t.Fatalf("parse messages: %v", err)
	}
	return value
}

func must[T any](v T, err error) T {
	if err != nil {
		panic("unexpected error: " + err.Error())
	}
	return v
}

// knownSessionEventTypes is a private copy of KNOWN_SESSION_EVENT_TYPES
// (DSH packages/core/session/src/known-event-types.ts).
var knownSessionEventTypes = set(
	"action-cards/decision", "agent-preset/selected", "agent/inbox/spliced", "approval/asked", "approval/decided",
	"approval/policy", "assistant/attempt", "assistant/message", "command/done", "command/run", "compaction/end",
	"compaction/prune", "compaction/start", "compaction/summary", "deliverables/presented", "developer/message",
	"feedback/message-delete", "feedback/message-put", "feedback/record", "goal/change", "hook/invoked", "hook/result",
	"image/offload", "job/registered", "job/settled", "llm/retry", "llm/retry-started", "model/selection",
	"permission/preset", "plan/mode", "request/context", "request/header", "sandbox/mode", "schedule/change",
	"session-log-deepseek/delivery-accepted", "session/end-seed", "session/title", "session/title-llm-request",
	"step/end", "step/start", "subagent/catalog", "subagent/descriptor", "subagent/model-selection-policy",
	"system/message", "team/member", "team/message/delivered", "team/message/queued", "team/mode", "team/task",
	"todo/write", "tool-workflow/agent-end", "tool-workflow/agent-start", "tool-workflow/run-end",
	"tool-workflow/run-start", "tool/call", "tool/ptc-dispatch", "tool/ptc-dispatch-start", "tool/result",
	"turn/end", "turn/start", "user/message", "web/deepseek-search-llm-request", "working-directory/change",
	"workspace-root/change", "workspace/changes",
)

func catalogOptions(v3ToV4 *sf.Migration) sf.CatalogOptions {
	restore := func(artifact *sf.Artifact) (*sf.Artifact, error) {
		return v4.RestoreReleasedV4Artifact(artifact, knownSessionEventTypes)
	}
	return sf.CatalogOptions{
		ChainOptions: sf.ChainOptions{
			CurrentVersion: 4,
			Migrations:     []*sf.Migration{v0tov1.SessionFormatV0ToV1, v1tov2.SessionFormatV1ToV2, v2tov3.SessionFormatV2ToV3, v3ToV4},
			RestoreCurrentHeader: func(header sf.Header) (sf.Header, error) {
				if err := v4.AssertReleasedV4Header(header); err != nil {
					return nil, err
				}
				return header, nil
			},
		},
		Codecs: []sf.Codec{
			v0tov1.ReleasedV0SessionFormatCodec, v0tov1.ReleasedV1SessionFormatCodec, v1tov2.ReleasedV2SessionFormatCodec,
			v4.ReleasedV3SessionFormatCodec, v4.ReleasedV4SessionFormatCodec,
		},
		CurrentEncoder:            v4.ReleasedV4SessionFormatCodec,
		RestoreCurrent:            restore,
		RestoreTransformedCurrent: restore,
	}
}

func mustCatalog(options sf.CatalogOptions) sf.Catalog {
	catalog, err := sf.CreateSessionFormatCatalog(options)
	if err != nil {
		panic(err)
	}
	return catalog
}

// sessionFormatCatalog is the static first-party catalog from
// @deepseek-ai/dsh-session-format-catalog, including the installed Session
// validation (validateSessionLog) that DSH's spec drives through the real
// package export.
var sessionFormatCatalog = catalogpkg.SessionFormatCatalog

// createSessionFormatCatalogWithChildren binds one parent's historical children.
func createSessionFormatCatalogWithChildren(children []sf.Value) sf.Catalog {
	catalog, err := catalogpkg.CreateSessionFormatCatalogWithChildren(children)
	if err != nil {
		panic(err)
	}
	return catalog
}

// historicalSessionFormatCatalog decodes V0–V3 for historical child identity.
var historicalSessionFormatCatalog = func() sf.Catalog {
	restore := func(artifact *sf.Artifact) (*sf.Artifact, error) {
		return v2tov3.RestoreReleasedV3Artifact(artifact, v4.ReleasedV3EventTypes)
	}
	return mustCatalog(sf.CatalogOptions{
		ChainOptions: sf.ChainOptions{
			CurrentVersion: 3,
			Migrations:     []*sf.Migration{v0tov1.SessionFormatV0ToV1, v1tov2.SessionFormatV1ToV2, v2tov3.SessionFormatV2ToV3},
			RestoreCurrentHeader: func(header sf.Header) (sf.Header, error) {
				if err := v2tov3.AssertReleasedV3Header(header); err != nil {
					return nil, err
				}
				return header, nil
			},
		},
		Codecs: []sf.Codec{
			v0tov1.ReleasedV0SessionFormatCodec, v0tov1.ReleasedV1SessionFormatCodec, v1tov2.ReleasedV2SessionFormatCodec,
			v4.ReleasedV3SessionFormatCodec,
		},
		CurrentEncoder:            v2tov3.ReleasedV3SessionFormatCodec,
		RestoreCurrent:            restore,
		RestoreTransformedCurrent: restore,
	})
}()

var strictCurrent = sf.RestoreOptions{Recovery: sf.RecoveryStrict, Validation: sf.ValidationCurrent}

// restoreRows decodes rows through a restore and finishes it, returning the first error.
func restoreRows(catalog sf.Catalog, header sf.Value, options sf.RestoreOptions, rows ...sf.Value) (*sf.Artifact, error) {
	restore, err := catalog.CreateRestore(header, options)
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		if err := restore.DecodeRow(row); err != nil {
			return nil, err
		}
	}
	return restore.Finish()
}

// encodeRoundTrip is `JSON.parse(JSON.stringify(catalog.encodeCurrentEvent(event)))`.
func encodeRoundTrip(catalog sf.Catalog, event sf.Value) (sf.Value, error) {
	encoded, err := catalog.EncodeCurrentEvent(event.(*sf.Object))
	if err != nil {
		return nil, err
	}
	return rt(encoded), nil
}

// recoverableAfterNull creates a recoverable V4 decoder that already discarded a null row.
func recoverableAfterNull(t *testing.T, header sf.Value) (sf.ArtifactDecoder, *sf.EventCollector) {
	t.Helper()
	decoder := must(v4.ReleasedV4SessionFormatCodec.CreateDecoder(header, sf.RecoveryRecoverable))
	output := &sf.EventCollector{}
	expectNoError(t, decoder.DecodeRow(nil, output))
	return decoder, output
}

func eventsValue(events []sf.Event) []sf.Value {
	out := make([]sf.Value, len(events))
	for i, e := range events {
		out[i] = e
	}
	return out
}

// artifactValue is the artifact's JSON image (`{ header, inheritedEventCount, events }`).
func artifactValue(a *sf.Artifact) sf.Value {
	return sf.NewObject("header", a.Header, "inheritedEventCount", a.InheritedEventCount, "events", eventsValue(a.Events))
}

// physicalHeader is `{ type: 'session', ...header }`.
func physicalHeader(header *sf.Object) *sf.Object {
	out := sf.NewObject("type", "session")
	header.Range(func(k string, v sf.Value) bool { out.Set(k, v); return true })
	return out
}

// derivedMessageIDs is DSH `session.deriveMessages().map(message => message.id)`.
func derivedMessageIDs(t *testing.T, s *session.Session) []string {
	t.Helper()
	messages, err := s.DeriveMessages()
	if err != nil {
		t.Fatalf("deriveMessages: %v", err)
	}
	ids := make([]string, len(messages))
	for i, message := range messages {
		ids[i] = string(message.ID)
	}
	return ids
}

// derivedRoles is DSH `session.deriveMessages().map(message => message.role)`.
func derivedRoles(t *testing.T, s *session.Session) sf.Value {
	t.Helper()
	messages, err := s.DeriveMessages()
	if err != nil {
		t.Fatalf("deriveMessages: %v", err)
	}
	roles := make([]sf.Value, len(messages))
	for i, message := range messages {
		roles[i] = message.Role
	}
	return sf.Arr(roles...)
}

// messageSourceValue is one derived message's `source` as a JSON value.
func messageSourceValue(t *testing.T, message llm.Message) sf.Value {
	t.Helper()
	raw, err := json.Marshal(message.Source)
	if err != nil {
		t.Fatalf("marshal source: %v", err)
	}
	return j(string(raw))
}

// sessionEvents adopts format events into the ported Session model
// (DSH's `events as SessionEvent[]` after the format-level checks).
func sessionEvents(t *testing.T, events []sf.Event) []session.SessionEvent {
	t.Helper()
	out := make([]session.SessionEvent, len(events))
	for i, event := range events {
		adopted, err := session.EventFromValue(event)
		if err != nil {
			t.Fatalf("adopt event %d: %v", i, err)
		}
		out[i] = adopted
	}
	return out
}

// seedValues renders adopted Session events back to format events for the
// released-v4 restoration under test.
func seedValues(events []session.SessionEvent) []sf.Event {
	out := make([]sf.Event, len(events))
	for i, event := range events {
		out[i] = event.ToObject()
	}
	return out
}
