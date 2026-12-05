// Port of DSH packages/api/settings-controller/tests/settings-controller.host.spec.ts.
//
// Remote form operations over real Cordis profile configuration, plus the
// seam behaviours DSH drives by spying on `ctx.settings` and which Go drives
// through Internals.Forms.

package settingscontroller

import (
	"context"
	"encoding/json"
	"errors"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
	"strings"
	"sync"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/api/gateway"
	"github.com/zeokeel/zeokeel/packages/settings/settings"
	"github.com/zeokeel/zeokeel/packages/typert/registry"
)

// mount boots the settings owner on root.
func mount(t *testing.T, root cordis.Context, internals Internals) *SettingsController {
	t.Helper()
	if _, err := root.Plugin(&Plugin{Internals: internals}, nil); err != nil {
		t.Fatalf("settings-controller: %v", err)
	}
	controller, ok := root.Get(Key)
	if !ok || controller == nil {
		t.Fatal("settingsController is not mounted")
	}
	return controller
}

// remoteError reads a Remote failure from err.
func remoteError(t *testing.T, err error) *gateway.RemoteError {
	t.Helper()
	remote := gateway.RemoteErrorOf(err)
	if remote == nil {
		t.Fatalf("expected a Remote failure, got %v", err)
	}
	return remote
}

func TestSettingsRemotePublishesFormOperationsAndTheCredentialsNamespace(t *testing.T) {
	f := newFixture(t)
	root := f.root
	mount(t, root, Internals{})

	var methods []string
	for _, descriptor := range registry.Of(root).Local().List() {
		if descriptor.Namespace != Namespace {
			continue
		}
		methods = append(methods, descriptor.Method+"@"+descriptor.Service)
		if descriptor.Invocation.Kind != "direct" {
			t.Fatalf("%s invocation = %+v", descriptor.Method, descriptor.Invocation)
		}
	}
	want := "describe@settingsController update@settingsController replace@settingsController mutate@settingsController openSettingsDocument@settingsController"
	if got := strings.Join(methods, " "); got != want {
		t.Fatalf("settings methods = %q, want %q", got, want)
	}
	if _, ok := root.Get(CredentialsKey); !ok {
		t.Fatal("credentialsController is not mounted beside settings")
	}
}

func TestSettingsRedactsEveryDescribedLayerAndAppliesMutationsThroughTheConsumer(t *testing.T) {
	f := newFixture(t)
	controller := mount(t, f.root, Internals{})

	described, err := controller.Describe()
	if err != nil {
		t.Fatal(err)
	}
	if !described.Writable || !described.HasDocument {
		t.Fatalf("describe = %+v", described)
	}
	encoded, err := json.Marshal(described)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(encoded), "private") {
		t.Fatalf("describe leaked a secret: %s", encoded)
	}
	model := f.row("first")
	if model == nil {
		t.Fatal("no first namespace")
	}
	revision := float64(model.Revision)
	saved, err := controller.Mutate(model.NS, []pathOpWire{{Op: "set", Path: []string{"count"}, Value: 5.0}}, &revision)
	if err != nil {
		t.Fatal(err)
	}
	if got := valueMember(saved.Value, "count"); got != 5.0 {
		t.Fatalf("mutate value = %v", saved.Value)
	}
	// The mutation applied through the consumer: the row was reloaded with the
	// new config, and the read-back row carries it.
	if reloaded := f.row("first"); reloaded == nil || valueMember(reloaded.Value, "count") != 5.0 {
		t.Fatalf("reloaded row = %+v", reloaded)
	}
	if _, err := controller.Update(model.NS, map[string]any{"count": 7.0}, &revision); err == nil {
		t.Fatal("a stale write was accepted")
	} else if failure := remoteError(t, err); failure.Code != CodeSettingsConflict {
		t.Fatalf("stale write = %+v", failure)
	}
	if _, err := controller.Update("first", map[string]any{"count": 0}, nil); err == nil {
		t.Fatal("an invalid config was accepted")
	} else if failure := remoteError(t, err); failure.Code != CodeSettingsRejected {
		t.Fatalf("invalid config = %+v", failure)
	}
	if _, err := controller.Update("", map[string]any{}, nil); err == nil {
		t.Fatal("an empty namespace was accepted")
	} else if failure := remoteError(t, err); failure.Code != "gateway/bad-request" {
		t.Fatalf("empty namespace = %+v", failure)
	}
	if _, err := controller.Update("missing", map[string]any{}, nil); err == nil {
		t.Fatal("an unknown namespace was accepted")
	} else if failure := remoteError(t, err); failure.Code != CodeSettingsRejected {
		t.Fatalf("unknown namespace = %+v", failure)
	}
	replaced, err := controller.Replace(model.NS, map[string]any{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	// Replace resets every live field: the form exposes only volatile fields,
	// so the mutated count returns to its schema default.
	if got := valueMember(replaced.Value, "count"); got != 2.0 {
		t.Fatalf("replace value = %v", replaced.Value)
	}
}

func TestSettingsReportsAnAbsentConfigFormService(t *testing.T) {
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	controller := mount(t, root, Internals{})

	_, err := controller.Describe()
	if err == nil || !strings.Contains(err.Error(), "settings service is absent") {
		t.Fatalf("describe = %v", err)
	}
	_, err = controller.Update("missing", map[string]any{}, nil)
	if failure := remoteError(t, err); failure.Code != gateway.CodeInternal {
		t.Fatalf("update = %+v", failure)
	} else if len(failure.Details) != 0 {
		t.Fatalf("details = %v", failure.Details)
	}
}

func TestSettingsOpensTheProfilePatchAndContainsOpenerFailureAndCancellation(t *testing.T) {
	f := newFixture(t)
	var mu sync.Mutex
	var opened []string
	failNext := false
	controller := mount(t, f.root, Internals{OpenTextFile: func(_ context.Context, path string) error {
		mu.Lock()
		defer mu.Unlock()
		opened = append(opened, path)
		if failNext {
			return errors.New("no editor")
		}
		return nil
	}})

	signal, abort := context.WithCancel(context.Background())
	defer abort()
	if _, err := controller.OpenSettingsDocument(signal); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	first := opened[0]
	mu.Unlock()
	if first != f.profile.PatchPath {
		t.Fatalf("opened %q, want %q", first, f.profile.PatchPath)
	}
	mu.Lock()
	failNext = true
	mu.Unlock()
	if _, err := controller.OpenSettingsDocument(signal); err == nil {
		t.Fatal("an opener failure was accepted")
	} else if failure := remoteError(t, err); failure.Code != gateway.CodeInternal || !strings.HasPrefix(failure.Message, "path open failed: ") {
		t.Fatalf("opener failure = %+v", failure)
	}
	abort()
	if _, err := controller.OpenSettingsDocument(signal); err == nil {
		t.Fatal("a cancelled call was accepted")
	} else if failure := remoteError(t, err); failure.Code != gateway.CodeCancelled {
		t.Fatalf("cancelled call = %+v", failure)
	}
}

// fakeForms is a settings seam the test drives directly: DSH replaces single
// provider methods with `vi.spyOn`, which Go cannot do on a service object.
type fakeForms struct {
	mu          sync.Mutex
	descriptors []settings.SettingsDescriptor
	describeErr error
	updateErr   error
	onUpdate    func()
	prepare     func() (string, error)
	writable    bool
	updates     int
}

func (f *fakeForms) Describe(settings.SettingsDescribeOptions) ([]settings.SettingsDescriptor, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.describeErr != nil {
		return nil, f.describeErr
	}
	return append([]settings.SettingsDescriptor(nil), f.descriptors...), nil
}

func (f *fakeForms) Update(_ string, _ any, _ *int) error {
	f.mu.Lock()
	onUpdate := f.onUpdate
	err := f.updateErr
	f.updates++
	f.mu.Unlock()
	if onUpdate != nil {
		onUpdate()
	}
	return err
}

func (*fakeForms) Replace(_ string, _ any, _ *int) error { return nil }

func (*fakeForms) Mutate(_ string, _ []settings.SettingsPathOp, _ *int) error { return nil }

func (f *fakeForms) PrepareDocument() (string, error) {
	f.mu.Lock()
	prepare := f.prepare
	f.mu.Unlock()
	if prepare == nil {
		return "/tmp/cordis.patch.yml", nil
	}
	return prepare()
}

func (f *fakeForms) Writable() bool { return f.writable }

func TestSettingsDoesNotOpenAPatchCancelledWhilePreparationIsPending(t *testing.T) {
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	prepared := make(chan struct{})
	opened := 0
	forms := &fakeForms{prepare: func() (string, error) {
		<-prepared
		return "/tmp/cordis.patch.yml", nil
	}, writable: true}
	controller := mount(t, root, Internals{Forms: forms, OpenTextFile: func(context.Context, string) error {
		opened++
		return nil
	}})
	signal, abort := context.WithCancel(context.Background())
	defer abort()
	outcome := make(chan error, 1)
	go func() {
		_, err := controller.OpenSettingsDocument(signal)
		outcome <- err
	}()
	abort()
	close(prepared)
	select {
	case err := <-outcome:
		if failure := remoteError(t, err); failure.Code != gateway.CodeCancelled {
			t.Fatalf("cancelled preparation = %+v", failure)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the cancelled opening never returned")
	}
	if opened != 0 {
		t.Fatalf("opener was called %d times after cancellation", opened)
	}
}

func TestSettingsOmitsAbsentOptionalDescriptorFieldsAndContainsPrimitiveWriteFailures(t *testing.T) {
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	forms := &fakeForms{
		descriptors: []settings.SettingsDescriptor{{
			NS: "first", Schema: json.RawMessage(`{}`), Value: map[string]any{},
			AutoGenerate: true, Applies: "live", Revision: 0,
		}},
		updateErr: errors.New("storage unavailable"),
		writable:  true,
	}
	controller := mount(t, root, Internals{Forms: forms})

	described, err := controller.Describe()
	if err != nil {
		t.Fatal(err)
	}
	if len(described.Namespaces) != 1 {
		t.Fatalf("namespaces = %+v", described.Namespaces)
	}
	encoded, err := json.Marshal(described.Namespaces[0])
	if err != nil {
		t.Fatal(err)
	}
	const want = `{"ns":"first","autoGenerate":true,"schema":{},"value":{},"applies":"live","secrets":[],"revision":0}`
	if string(encoded) != want {
		t.Fatalf("namespace view = %s, want %s", encoded, want)
	}
	_, err = controller.Update("first", map[string]any{}, nil)
	if failure := remoteError(t, err); failure.Code != CodeSettingsRejected || failure.Message != "storage unavailable" {
		t.Fatalf("primitive write failure = %+v", failure)
	}
}

func TestSettingsReportsAFormRemovedAfterItsWriteCommitted(t *testing.T) {
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	forms := &fakeForms{
		descriptors: []settings.SettingsDescriptor{{
			NS: "first", Schema: json.RawMessage(`{}`), Value: map[string]any{},
			AutoGenerate: true, Applies: "live", Revision: 0,
		}},
		writable: true,
	}
	forms.onUpdate = func() {
		forms.mu.Lock()
		forms.descriptors = nil
		forms.mu.Unlock()
	}
	controller := mount(t, root, Internals{Forms: forms})

	_, err := controller.Update("first", map[string]any{}, nil)
	failure := remoteError(t, err)
	if failure.Code != gateway.CodeInternal || failure.Message != `settings namespace "first" was disposed after the update` {
		t.Fatalf("dispose after write = %+v", failure)
	}
}

func TestSettingsClassifiesDocumentPreparationFailuresAndCancellationDuringOpening(t *testing.T) {
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	forms := &fakeForms{writable: true}
	signal, abort := context.WithCancel(context.Background())
	defer abort()
	var cancelOpening context.CancelFunc = abort
	controller := mount(t, root, Internals{Forms: forms, OpenTextFile: func(context.Context, string) error {
		cancelOpening()
		return errors.New("opening cancelled")
	}})

	forms.mu.Lock()
	forms.prepare = func() (string, error) { return "", errors.New("unreadable profile") }
	forms.mu.Unlock()
	if _, err := controller.OpenSettingsDocument(signal); err == nil {
		t.Fatal("an unreadable profile was opened")
	} else if failure := remoteError(t, err); failure.Code != gateway.CodeInternal ||
		failure.Message != "settings document preparation failed: unreadable profile" {
		t.Fatalf("preparation failure = %+v", failure)
	}

	forms.mu.Lock()
	forms.prepare = func() (string, error) {
		abort()
		return "", errors.New("preparation cancelled")
	}
	forms.mu.Unlock()
	if _, err := controller.OpenSettingsDocument(signal); err == nil {
		t.Fatal("a cancelled preparation was accepted")
	} else if failure := remoteError(t, err); failure.Code != gateway.CodeCancelled {
		t.Fatalf("cancelled preparation = %+v", failure)
	}

	// The opener aborts a live call and then fails: cancellation wins.
	forms.mu.Lock()
	forms.prepare = nil
	forms.mu.Unlock()
	live, cancelLive := context.WithCancel(context.Background())
	defer cancelLive()
	cancelOpening = cancelLive
	if _, err := controller.OpenSettingsDocument(live); err == nil {
		t.Fatal("a cancelled opening was accepted")
	} else if failure := remoteError(t, err); failure.Code != gateway.CodeCancelled {
		t.Fatalf("cancelled opening = %+v", failure)
	}
}

// valueMember reads one member of a settings value whether the host handed the
// fixture a plain Go map or the ordered object the wire now carries (D12).
func valueMember(value any, key string) any {
	if object, ok := sf.AsObject(value); ok {
		return object.At(key)
	}
	if record, ok := value.(map[string]any); ok {
		return record[key]
	}
	return nil
}
