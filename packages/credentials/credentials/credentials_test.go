// Port of DSH packages/credentials/credentials/tests/credentials.spec.ts,
// tests/api-key.spec.ts and tests/reference-fallback.spec.ts.

package credentials

import (
	"errors"
	"regexp"
	"sync"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"
)

var testRef = mustRef("DEEPSEEK_API_KEY")

func mustRef(value string) CredentialRef {
	ref, err := NewCredentialRef(value)
	if err != nil {
		panic(err)
	}
	return ref
}

func bootMemory(t *testing.T, seed map[string]string) cordis.Context {
	t.Helper()
	root := cordis.Root()
	if _, err := root.Plugin(memoryPlugin{seed: seed}, nil); err != nil {
		t.Fatal(err)
	}
	return root
}

func service(t *testing.T, ctx cordis.Context) CredentialProvider {
	t.Helper()
	provider, ok := ctx.Get(Key)
	if !ok {
		t.Fatal("credentials service not mounted")
	}
	return provider
}

type refEvents struct {
	mu   sync.Mutex
	refs []CredentialRef
}

func (e *refEvents) list() []CredentialRef {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]CredentialRef(nil), e.refs...)
}

func listenRefs(t *testing.T, ctx cordis.Context) *refEvents {
	t.Helper()
	events := &refEvents{}
	if _, err := ctx.On(EventReferenceUpdated, func(args []cordis.Value) cordis.EventResult {
		events.mu.Lock()
		events.refs = append(events.refs, args[0].(CredentialRef))
		events.mu.Unlock()
		return cordis.Continue()
	}); err != nil {
		t.Fatal(err)
	}
	return events
}

// describe('credentialRef')

func TestCredentialRefBrandsPOSIXShellIdentifiers(t *testing.T) {
	for _, value := range []string{"DEEPSEEK_API_KEY", "_private", "lower_case9"} {
		ref, err := NewCredentialRef(value)
		if err != nil || string(ref) != value {
			t.Fatalf("%q: %v %v", value, ref, err)
		}
	}
}

func TestCredentialRefRejectsEveryOtherShape(t *testing.T) {
	for _, invalid := range []string{"", "9LEADING", "WITH-DASH", "WITH SPACE", "ns:key"} {
		_, err := NewCredentialRef(invalid)
		var typeErr *TypeError
		if !errors.As(err, &typeErr) {
			t.Fatalf("%q: want TypeError, got %v", invalid, err)
		}
	}
}

// describe('isCredentialKeySegment')

func TestIsCredentialKeySegmentAnswersWhetherCredentialKeyWouldAcceptTheSegment(t *testing.T) {
	for _, valid := range []string{"llm-pi-ai", "openai-codex", "a", "z9"} {
		if !IsCredentialKeySegment(valid) {
			t.Fatalf("%q should be valid", valid)
		}
	}
	for _, invalid := range []string{"", "My_Proxy", "z.ai", "UPPER", "9leading", "a/b"} {
		if IsCredentialKeySegment(invalid) {
			t.Fatalf("%q should be invalid", invalid)
		}
	}
}

// describe('the credentials seam through the memory provider')

func TestMountsAsCtxCredentialsAndResolvesASeededReferenceWithItsSource(t *testing.T) {
	ctx := bootMemory(t, map[string]string{"DEEPSEEK_API_KEY": "sk-seeded"})
	provider := service(t, ctx)
	resolved, _ := provider.Resolve(testRef)
	if resolved == nil || *resolved != (ResolvedCredential{Value: "sk-seeded", Source: "memory"}) {
		t.Fatalf("resolve: %+v", resolved)
	}
	info, _ := provider.Describe(testRef)
	if info != (CredentialInfo{Configured: true, Source: "memory", Writable: true}) {
		t.Fatalf("describe: %+v", info)
	}
}

func TestTreatsAnEmptyStoredValueAsAbsentEverywhere(t *testing.T) {
	ctx := bootMemory(t, map[string]string{"DEEPSEEK_API_KEY": ""})
	provider := service(t, ctx)
	if resolved, _ := provider.Resolve(testRef); resolved != nil {
		t.Fatalf("resolve: %+v", resolved)
	}
	if info, _ := provider.Describe(testRef); info != (CredentialInfo{Configured: false, Writable: true}) {
		t.Fatalf("describe: %+v", info)
	}
}

func TestStoresThroughSetRemovesThroughUnsetAndEmitsTheCommittedChange(t *testing.T) {
	ctx := bootMemory(t, nil)
	events := listenRefs(t, ctx)
	provider := service(t, ctx)
	if err := provider.Set(testRef, "sk-live"); err != nil {
		t.Fatal(err)
	}
	if resolved, _ := provider.Resolve(testRef); resolved == nil || resolved.Value != "sk-live" || resolved.Source != "memory" {
		t.Fatalf("resolve: %+v", resolved)
	}
	if err := provider.Unset(testRef); err != nil {
		t.Fatal(err)
	}
	if resolved, _ := provider.Resolve(testRef); resolved != nil {
		t.Fatalf("resolve after unset: %+v", resolved)
	}
	if got := events.list(); len(got) != 2 || got[0] != testRef || got[1] != testRef {
		t.Fatalf("events: %v", got)
	}
}

func TestRejectsAnEmptySetAndKeepsAnAbsentUnsetSilent(t *testing.T) {
	ctx := bootMemory(t, nil)
	events := listenRefs(t, ctx)
	provider := service(t, ctx)
	if err := provider.Set(testRef, ""); err == nil || !regexp.MustCompile(`empty value`).MatchString(err.Error()) {
		t.Fatalf("set: %v", err)
	}
	if err := provider.Unset(testRef); err != nil {
		t.Fatal(err)
	}
	if got := events.list(); len(got) != 0 {
		t.Fatalf("events: %v", got)
	}
}

func TestRemovesTheServiceWithItsFiber(t *testing.T) {
	root := cordis.Root()
	fiber, err := root.Plugin(memoryPlugin{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := root.Get(Key); !ok {
		t.Fatal("credentials should be defined")
	}
	if err := fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	if _, ok := root.Get(Key); ok {
		t.Fatal("credentials should be undefined after dispose")
	}
}

// describe('normalizeApiKey') — tests/api-key.spec.ts

func TestNormalizeApiKeyAcceptsAPrintableASCIIKeyUnchanged(t *testing.T) {
	if got := NormalizeApiKey("sk-0123456789abcdef"); got != (ApiKeyCheck{OK: true, Value: "sk-0123456789abcdef"}) {
		t.Fatalf("%+v", got)
	}
}

func TestNormalizeApiKeyTrimsSurroundingWhitespaceBeforeJudging(t *testing.T) {
	if got := NormalizeApiKey("  sk-abc\t\n"); got != (ApiKeyCheck{OK: true, Value: "sk-abc"}) {
		t.Fatalf("%+v", got)
	}
}

func TestNormalizeApiKeyRejectsEmpty(t *testing.T) {
	for _, raw := range []string{"", "   ", "\t"} {
		if got := NormalizeApiKey(raw); got != (ApiKeyCheck{OK: false, Reason: ApiKeyEmpty}) {
			t.Fatalf("%q: %+v", raw, got)
		}
	}
}

func TestNormalizeApiKeyRejectsIllegalCharacters(t *testing.T) {
	for _, raw := range []string{"sk-\U0001F600abc", "sk-你好", "sk-abc，", "sk-abc def", "sk-abc\x01", "sk-café"} {
		if got := NormalizeApiKey(raw); got != (ApiKeyCheck{OK: false, Reason: ApiKeyIllegalCharacters}) {
			t.Fatalf("%q: %+v", raw, got)
		}
	}
}

func TestNormalizeApiKeyAcceptsThePrintableASCIIBoundaryCharacters(t *testing.T) {
	if got := NormalizeApiKey("!~"); got != (ApiKeyCheck{OK: true, Value: "!~"}) {
		t.Fatalf("%+v", got)
	}
}

// tests/reference-fallback.spec.ts — the launch environment is the process
// layer (launchEnvironment), replaced here.

func withLaunchEnvironment(t *testing.T, values map[string]string) {
	t.Helper()
	previous := launchEnvironment
	launchEnvironment = func(name string) (string, bool) {
		value, ok := values[name]
		return value, ok
	}
	t.Cleanup(func() { launchEnvironment = previous })
}

func TestReferenceReadsWithoutAServiceReadTheLaunchEnvironment(t *testing.T) {
	ref := mustRef("TEST_PROVIDER_KEY")
	for _, value := range []*string{nil, new(""), new("ambient-key")} {
		values := map[string]string{}
		if value != nil {
			values[string(ref)] = *value
		}
		withLaunchEnvironment(t, values)
		ctx := cordis.Root()
		got, ok, err := ResolveCredentialRef(ctx, ref)
		want := value != nil && *value != ""
		if err != nil || ok != want || (want && got != *value) {
			t.Fatalf("%v: resolve %q %v %v", value, got, ok, err)
		}
		configured, err := CredentialRefConfigured(ctx, ref)
		if err != nil || configured != want {
			t.Fatalf("%v: configured %v %v", value, configured, err)
		}
	}
}

// stubProvider answers nothing and counts resolve calls.
type stubProvider struct {
	MemoryCredentials
	resolves int
}

func (s *stubProvider) Resolve(CredentialRef) (*ResolvedCredential, error) {
	s.resolves++
	return nil, nil
}

func (s *stubProvider) Describe(CredentialRef) (CredentialInfo, error) {
	return CredentialInfo{Configured: false, Writable: true}, nil
}

func TestReferenceReadsTreatTheServiceAsAuthoritativeIncludingItsAbsenceOfAValue(t *testing.T) {
	ref := mustRef("TEST_PROVIDER_KEY")
	withLaunchEnvironment(t, map[string]string{string(ref): "ambient-key"})
	ctx := cordis.Root()
	stub := &stubProvider{}
	if _, err := ctx.Provide(Key, CredentialProvider(stub)); err != nil {
		t.Fatal(err)
	}
	if configured, err := CredentialRefConfigured(ctx, ref); err != nil || configured {
		t.Fatalf("configured: %v %v", configured, err)
	}
	if stub.resolves != 0 {
		t.Fatal("resolve should not have been called")
	}
	if _, ok, err := ResolveCredentialRef(ctx, ref); err != nil || ok {
		t.Fatalf("resolve: %v %v", ok, err)
	}
	if stub.resolves != 1 {
		t.Fatalf("resolve calls: %d", stub.resolves)
	}
}

func TestReferenceReadsReturnTheStoredValueVerbatimOnEveryRead(t *testing.T) {
	ref := mustRef("TEST_PROVIDER_KEY")
	withLaunchEnvironment(t, map[string]string{string(ref): "ambient-key"})
	ctx := bootMemory(t, map[string]string{string(ref): " stored-key "})
	if got, ok, err := ResolveCredentialRef(ctx, ref); err != nil || !ok || got != " stored-key " {
		t.Fatalf("resolve: %q %v %v", got, ok, err)
	}
	if configured, err := CredentialRefConfigured(ctx, ref); err != nil || !configured {
		t.Fatalf("configured: %v %v", configured, err)
	}
}
