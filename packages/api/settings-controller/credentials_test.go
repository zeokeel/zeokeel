// Port of DSH packages/api/settings-controller/tests/credentials-controller.host.spec.ts.
//
// The credentials Remote namespace a configuration surface calls, over a
// memory credential provider (DSH's `MemoryCredentials` test store).

package settingscontroller

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/api/gateway"
	"github.com/zeokeel/zeokeel/packages/credentials/credentials"
	"github.com/zeokeel/zeokeel/packages/typert/registry"
)

// memoryCredentials is DSH's MemoryCredentials: an in-memory store whose
// describe reports the source layer `memory`.
type memoryCredentials struct {
	mu     sync.Mutex
	values map[string]string
	// describe, set and unset replace the store behaviour, the way the DSH
	// spec subclasses MemoryCredentials.
	describe func(ref credentials.CredentialRef) (credentials.CredentialInfo, error)
	set      func(ref credentials.CredentialRef, value string) error
	unset    func(ref credentials.CredentialRef) error
}

func newMemoryCredentials(seed map[string]string) *memoryCredentials {
	copied := make(map[string]string, len(seed))
	for ref, value := range seed {
		copied[ref] = value
	}
	return &memoryCredentials{values: copied}
}

func (m *memoryCredentials) Resolve(ref credentials.CredentialRef) (*credentials.ResolvedCredential, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	value, ok := m.values[string(ref)]
	if !ok {
		return nil, nil
	}
	return &credentials.ResolvedCredential{Value: value, Source: "memory"}, nil
}

func (m *memoryCredentials) Describe(ref credentials.CredentialRef) (credentials.CredentialInfo, error) {
	if m.describe != nil {
		return m.describe(ref)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	_, ok := m.values[string(ref)]
	return credentials.CredentialInfo{Configured: ok, Source: sourceOf(ok, "memory"), Writable: true}, nil
}

func (m *memoryCredentials) Set(ref credentials.CredentialRef, value string) error {
	if m.set != nil {
		return m.set(ref, value)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.values[string(ref)] = value
	return nil
}

func (m *memoryCredentials) Unset(ref credentials.CredentialRef) error {
	if m.unset != nil {
		return m.unset(ref)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.values, string(ref))
	return nil
}

func (*memoryCredentials) ReadRecord(credentials.CredentialKey) (*credentials.CredentialRecord, error) {
	return nil, nil
}

func (*memoryCredentials) DescribeRecord(credentials.CredentialKey) (credentials.CredentialRecordInfo, error) {
	return credentials.CredentialRecordInfo{}, nil
}

func (*memoryCredentials) ListRecords() ([]credentials.CredentialRecordEntry, error) { return nil, nil }

func (*memoryCredentials) ModifyRecord(key credentials.CredentialKey, _ credentials.RecordMutation) (*credentials.CredentialRecord, error) {
	return nil, fmt.Errorf("memory store does not carry record %q", key)
}

func (*memoryCredentials) DeleteRecord(credentials.CredentialKey) error { return nil }

func sourceOf(configured bool, source string) string {
	if !configured {
		return ""
	}
	return source
}

// credentialsPlugin provides the store as the `credentials` seam.
type credentialsPlugin struct{ store *memoryCredentials }

func (credentialsPlugin) Name() string { return "memory-credentials" }

func (p credentialsPlugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	var provider credentials.CredentialProvider = p.store
	_, err := ctx.Provide(credentials.Key, provider)
	return err
}

// bootCredentials mounts the credentials owner over store (nil leaves the
// provider absent) and returns a standalone controller for direct calls.
func bootCredentials(t *testing.T, store *memoryCredentials) *CredentialsController {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	if store != nil {
		if _, err := root.Plugin(credentialsPlugin{store: store}, nil); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := root.Plugin(&CredentialsPlugin{}, nil); err != nil {
		t.Fatal(err)
	}
	controller, ok := root.Get(CredentialsKey)
	if !ok || controller == nil {
		t.Fatal("credentialsController is not mounted")
	}
	return controller
}

func TestCredentialsPublishesTheNamespaceFromItsOwnServiceKey(t *testing.T) {
	controller := bootCredentials(t, newMemoryCredentials(nil))
	root := controller.ctx
	var published []string
	for _, descriptor := range registry.Of(root).Local().List() {
		if descriptor.Namespace != CredentialsNamespace {
			continue
		}
		published = append(published, descriptor.Method+"@"+descriptor.Service)
		if descriptor.Invocation.Kind != "direct" {
			t.Fatalf("%s invocation = %+v", descriptor.Method, descriptor.Invocation)
		}
	}
	want := "describe@credentialsController set@credentialsController unset@credentialsController"
	if got := strings.Join(published, " "); got != want {
		t.Fatalf("credentials methods = %q, want %q", got, want)
	}
}

func TestCredentialsReportsTheActionableConfigurationErrorWhileNoProviderIsMounted(t *testing.T) {
	controller := bootCredentials(t, nil)
	const message = "credentials service is absent: this deployment does not mount a credential provider (e.g. @deepseek-ai/dsh-credentials-local) in its composition"
	for _, call := range []func() error{
		func() error { _, err := controller.Describe([]string{"DEEPSEEK_API_KEY"}); return err },
		func() error { return controller.Set("DEEPSEEK_API_KEY", "sk-live") },
		func() error { return controller.Unset("DEEPSEEK_API_KEY") },
	} {
		failure := remoteError(t, call())
		if failure.Code != gateway.CodeInternal || failure.Message != message {
			t.Fatalf("absent provider = %+v", failure)
		}
		if len(failure.Details) != 0 {
			t.Fatalf("details = %v", failure.Details)
		}
	}
}

func TestCredentialsDescribesABatchOfReferencesAsOneMapValuesExcluded(t *testing.T) {
	controller := bootCredentials(t, newMemoryCredentials(map[string]string{"DEEPSEEK_API_KEY": "sk-seeded"}))
	described, err := controller.Describe([]string{"DEEPSEEK_API_KEY", "OPENAI_API_KEY"})
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(described)
	if err != nil {
		t.Fatal(err)
	}
	const want = `{"DEEPSEEK_API_KEY":{"configured":true,"source":"memory","writable":true},"OPENAI_API_KEY":{"configured":false,"writable":true}}`
	if string(encoded) != want {
		t.Fatalf("describe = %s, want %s", encoded, want)
	}
	if strings.Contains(string(encoded), "sk-seeded") {
		t.Fatalf("describe leaked a value: %s", encoded)
	}
}

func TestCredentialsReportsAnInvalidReferenceAsBadRequest(t *testing.T) {
	controller := bootCredentials(t, newMemoryCredentials(nil))
	for _, call := range []func() error{
		func() error {
			_, err := controller.Describe([]string{"DEEPSEEK_API_KEY", "not a var"})
			return err
		},
		func() error { return controller.Set("not a var", "sk-live") },
		func() error { return controller.Unset("not a var") },
	} {
		if failure := remoteError(t, call()); failure.Code != "gateway/bad-request" {
			t.Fatalf("invalid reference = %+v", failure)
		}
	}
}

func TestCredentialsAnswersTheLargestBatchAndRejectsOneMore(t *testing.T) {
	controller := bootCredentials(t, newMemoryCredentials(nil))
	accepted := make([]string, MaxDescribeRefs)
	for i := range accepted {
		accepted[i] = fmt.Sprintf("REF_%d", i)
	}
	described, err := controller.Describe(accepted)
	if err != nil {
		t.Fatal(err)
	}
	if len(described) != MaxDescribeRefs {
		t.Fatalf("described %d references, want %d", len(described), MaxDescribeRefs)
	}
	tooMany := append(append([]string(nil), accepted...), "REF_64")
	if _, err := controller.Describe(tooMany); err == nil {
		t.Fatal("a batch over the bound was accepted")
	} else if failure := remoteError(t, err); failure.Code != "gateway/bad-request" {
		t.Fatalf("oversized batch = %+v", failure)
	}
}

func TestCredentialsAnswersOnlyTheFieldsTheViewDeclares(t *testing.T) {
	// A store whose describe carries more than the view declares, as a foreign
	// provider might.
	store := newMemoryCredentials(nil)
	store.describe = func(credentials.CredentialRef) (credentials.CredentialInfo, error) {
		return credentials.CredentialInfo{Configured: true, Source: "memory", Writable: true, Masked: strings.Repeat("•", 9)}, nil
	}
	controller := bootCredentials(t, store)
	described, err := controller.Describe([]string{"DEEPSEEK_API_KEY"})
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(described)
	if err != nil {
		t.Fatal(err)
	}
	const want = `{"DEEPSEEK_API_KEY":{"configured":true,"source":"memory","writable":true,"masked":"` + "•••••••••" + `"}}`
	if string(encoded) != want {
		t.Fatalf("describe = %s, want %s", encoded, want)
	}
	// The store's value never rides, because the view type has no field for it.
	leaky := map[string]any{"configured": true, "value": "sk-leaked"}
	if strings.Contains(string(encoded), "sk-leaked") || strings.Contains(fmt.Sprintf("%v", leaky), string(encoded)) {
		t.Fatalf("describe leaked a value: %s", encoded)
	}
}

func TestCredentialsStoresAndRemovesThroughTheSameReferences(t *testing.T) {
	controller := bootCredentials(t, newMemoryCredentials(nil))
	if err := controller.Set("DEEPSEEK_API_KEY", "sk-live"); err != nil {
		t.Fatal(err)
	}
	described, err := controller.Describe([]string{"DEEPSEEK_API_KEY"})
	if err != nil {
		t.Fatal(err)
	}
	encoded, _ := json.Marshal(described)
	if string(encoded) != `{"DEEPSEEK_API_KEY":{"configured":true,"source":"memory","writable":true}}` {
		t.Fatalf("after set = %s", encoded)
	}
	if err := controller.Unset("DEEPSEEK_API_KEY"); err != nil {
		t.Fatal(err)
	}
	described, err = controller.Describe([]string{"DEEPSEEK_API_KEY"})
	if err != nil {
		t.Fatal(err)
	}
	encoded, _ = json.Marshal(described)
	if string(encoded) != `{"DEEPSEEK_API_KEY":{"configured":false,"writable":true}}` {
		t.Fatalf("after unset = %s", encoded)
	}
}

func TestCredentialsReportsARefusedWriteAsCredentialRejectedNamingOnlyTheReference(t *testing.T) {
	// A store whose provider-owned policy rejects an otherwise valid write.
	store := newMemoryCredentials(nil)
	store.set = func(credentials.CredentialRef, string) error {
		return errors.New("the stored document no longer parses")
	}
	controller := bootCredentials(t, store)
	failure := remoteError(t, controller.Set("DEEPSEEK_API_KEY", "sk-live"))
	if failure.Code != CodeCredentialRejected {
		t.Fatalf("refused write = %+v", failure)
	}
	if !strings.Contains(failure.Message, "no longer parses") {
		t.Fatalf("message = %q", failure.Message)
	}
	encoded, _ := json.Marshal(failure.Details)
	if string(encoded) != `{"ref":"DEEPSEEK_API_KEY"}` {
		t.Fatalf("details = %s", encoded)
	}
}

func TestCredentialsReportsAnEmptyValueAsBadRequest(t *testing.T) {
	controller := bootCredentials(t, newMemoryCredentials(nil))
	if failure := remoteError(t, controller.Set("DEEPSEEK_API_KEY", "")); failure.Code != "gateway/bad-request" {
		t.Fatalf("empty value = %+v", failure)
	}
}

func TestCredentialsStringifiesARefusalThatIsNotARemoteFailure(t *testing.T) {
	store := newMemoryCredentials(nil)
	store.set = func(credentials.CredentialRef, string) error { return errors.New("the store refused") }
	controller := bootCredentials(t, store)
	if failure := remoteError(t, controller.Set("DEEPSEEK_API_KEY", "sk-live")); failure.Message != "the store refused" {
		t.Fatalf("message = %q", failure.Message)
	}
}

// TestCredentialsReportsZodsValidationIssues pins the `issues` detail to the
// objects zod 4.6.6 (DSH's pinned version) emits for the two request schemas
// this namespace declares: an oversized batch reports the array bound alone,
// and one write validates `ref` before `value`.
func TestCredentialsReportsZodsValidationIssues(t *testing.T) {
	controller := bootCredentials(t, newMemoryCredentials(nil))
	issues := func(error_ error) []map[string]any {
		t.Helper()
		failure := remoteError(t, error_)
		decoded, ok := failure.Details["issues"].([]map[string]any)
		if !ok {
			t.Fatalf("issues = %#v", failure.Details["issues"])
		}
		return decoded
	}

	oversized := make([]string, MaxDescribeRefs+1)
	for i := range oversized {
		oversized[i] = "bad name"
	}
	_, err := controller.Describe(oversized)
	if failure := remoteError(t, err); failure.Message != "invalid payload for credentials.describe" {
		t.Fatalf("message = %q", failure.Message)
	}
	bound := issues(err)
	if len(bound) != 1 || bound[0]["origin"] != "array" || bound[0]["code"] != "too_big" ||
		bound[0]["maximum"] != MaxDescribeRefs || bound[0]["inclusive"] != true ||
		bound[0]["message"] != "Too big: expected array to have <=64 items" {
		t.Fatalf("oversized issues = %#v", bound)
	}
	if path, _ := bound[0]["path"].([]any); len(path) != 1 || path[0] != "refs" {
		t.Fatalf("oversized path = %#v", bound[0]["path"])
	}

	set := issues(controller.Set("not a var", ""))
	if len(set) != 2 {
		t.Fatalf("set issues = %#v", set)
	}
	reference := set[0]
	if reference["origin"] != "string" || reference["code"] != "invalid_format" || reference["format"] != "regex" ||
		reference["pattern"] != "/^[A-Za-z_][A-Za-z0-9_]*$/" ||
		reference["message"] != "Invalid string: must match pattern /^[A-Za-z_][A-Za-z0-9_]*$/" {
		t.Fatalf("reference issue = %#v", reference)
	}
	if path, _ := reference["path"].([]any); len(path) != 1 || path[0] != "ref" {
		t.Fatalf("reference path = %#v", reference["path"])
	}
	value := set[1]
	if value["origin"] != "string" || value["code"] != "too_small" || value["minimum"] != 1 ||
		value["inclusive"] != true || value["message"] != "Too small: expected string to have >=1 characters" {
		t.Fatalf("value issue = %#v", value)
	}
	if path, _ := value["path"].([]any); len(path) != 1 || path[0] != "value" {
		t.Fatalf("value path = %#v", value["path"])
	}
}
