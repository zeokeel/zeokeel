// Port of DSH packages/client/product-analytics/tests/collection.host.spec.ts.
// `collectEnvironment` is replaced through Plugin.collect; `deepseekAccount`,
// `productTelemetry` and `settings` are structural fakes. The real OTLP
// exporter case belongs to host-product-telemetry-otel (not ported).

package productanalytics

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/session"
	dshsettings "github.com/zeokeel/zeokeel/packages/settings/settings"
	agentlooptestkit "github.com/zeokeel/zeokeel/packages/test-support/agent-loop-testkit"
	"github.com/zeokeel/zeokeel/packages/typert/registry"
	"github.com/zeokeel/zeokeel/third_party/cosmokit"
)

var fixtureEnvironment = EnvironmentAttributes{
	OSName: "windows", OSVersion: ptr("win32 10.0.26300"), OSVersionFull: ptr("10.0.26300.9457"), OSBuild: ptr("26300"),
	OSArch: ptr("arm64"), AppArch: "x64", CPUModel: ptr("Fixture CPU"), CPULogicalCount: ptr[int64](16),
	CPUPhysicalCoreCount: ptr[int64](8), MemoryTotalBytes: ptr[int64](34359738368), MissingFields: map[string]MissingReason{},
}

func commonEnvironment() map[string]any {
	out := map[string]any{}
	for _, field := range fixtureEnvironment.metadata() {
		out[field[0].(string)] = field[1]
	}
	return out
}

type fakeAccount struct {
	calls atomic.Int32
	next  chan func() (map[string]any, error)
	base  func() (map[string]any, error)
}

func (a *fakeAccount) GetDeviceIdentity(context.Context) (map[string]any, error) {
	a.calls.Add(1)
	select {
	case next := <-a.next:
		return next()
	default:
		return a.base()
	}
}

type fakeTelemetry struct {
	mu      sync.Mutex
	records []map[string]any
	fail    atomic.Bool
}

func (f *fakeTelemetry) Emit(record map[string]any) error {
	if f.fail.Swap(false) {
		panic("exporter unavailable")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.records = append(f.records, record)
	return nil
}

func (f *fakeTelemetry) list() []map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]map[string]any(nil), f.records...)
}

type fakeCollector struct {
	calls atomic.Int32
	mu    sync.Mutex
	next  []func(QueryOptions) EnvironmentAttributes
	value EnvironmentAttributes
}

func (c *fakeCollector) collect(options QueryOptions) EnvironmentAttributes {
	c.calls.Add(1)
	c.mu.Lock()
	var next func(QueryOptions) EnvironmentAttributes
	if len(c.next) > 0 {
		next, c.next = c.next[0], c.next[1:]
	}
	value := c.value
	c.mu.Unlock()
	if next != nil {
		return next(options)
	}
	return value
}

type bench struct {
	root      cordis.Context
	fiber     *cordis.Fiber
	service   *ProductAnalytics
	account   *fakeAccount
	telemetry *fakeTelemetry
	collector *fakeCollector
}

var (
	accountKey   = cordis.NewServiceKey[DeviceIdentityProvider](DeepseekAccountServiceName)
	telemetryKey = cordis.NewServiceKey[ProductTelemetryEmitter](ProductTelemetryServiceName)
)

func newRoot(t *testing.T) cordis.Context {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	if _, err := root.Plugin(registry.Plugin{}, nil); err != nil {
		t.Fatal(err)
	}
	return root
}

func setup(t *testing.T, enabled bool) *bench {
	t.Helper()
	root := newRoot(t)
	b := &bench{root: root, telemetry: &fakeTelemetry{}, collector: &fakeCollector{value: fixtureEnvironment},
		account: &fakeAccount{next: make(chan func() (map[string]any, error), 4), base: func() (map[string]any, error) {
			return map[string]any{"deviceId": "login-device", "userId": "user-1", "osVersion": "fixture-os", "ignored": "private-field"}, nil
		}}}
	if _, err := root.Provide(accountKey, DeviceIdentityProvider(b.account)); err != nil {
		t.Fatal(err)
	}
	if _, err := root.Provide(telemetryKey, ProductTelemetryEmitter(b.telemetry)); err != nil {
		t.Fatal(err)
	}
	fiber, err := root.Plugin(&Plugin{collect: b.collector.collect}, map[string]any{"enabled": enabled, "appVersion": "test-version"})
	if err == nil && fiber.State() != cordis.Active {
		err = fiber.Error()
	}
	if err != nil {
		t.Fatal(err)
	}
	b.fiber = fiber
	service, ok := root.Get(Key)
	if !ok {
		t.Fatal("productAnalytics is not provided")
	}
	b.service = service
	return b
}

func event(name string, timestamp float64, attributes map[string]any) ProductEvent {
	if attributes == nil {
		attributes = map[string]any{}
	}
	return ProductEvent{EventName: name, Timestamp: timestamp, Attributes: attributes}
}

func TestDisabledCollectionReadsNothing(t *testing.T) {
	b := setup(t, false)
	if b.service.Enabled() {
		t.Fatal("enabled")
	}
	b.service.Report(event("desktop_app_launch", 100, nil))
	if b.collector.calls.Load() != 0 || b.account.calls.Load() != 0 || len(b.telemetry.list()) != 0 {
		t.Fatal("disabled collection did work")
	}
}

func TestReusesLoginIdentityAndCopiesApprovedFields(t *testing.T) {
	b := setup(t, true)
	b.service.Report(event("auth_page_click", 100, map[string]any{"button_name": "sign_in"}))
	records := b.telemetry.list()
	attributes := commonEnvironment()
	for k, v := range map[string]any{"button_name": "sign_in", "device_id": "login-device", "user_id": "user-1", "app_version": "test-version"} {
		attributes[k] = v
	}
	want := []map[string]any{{"eventName": "auth_page_click", "body": "auth_page_click", "timestamp": float64(100), "attributes": attributes}}
	if !reflect.DeepEqual(records, want) {
		t.Fatalf("records %v", records)
	}
	data, _ := json.Marshal(records)
	if strings.Contains(string(data), "private-") || strings.Contains(string(data), "missing_fields") {
		t.Fatalf("%s", data)
	}
}

func TestMissingIdentityKeepsTheEvent(t *testing.T) {
	b := setup(t, true)
	b.account.next <- func() (map[string]any, error) { return nil, errors.New("credential store unavailable") }
	b.service.Report(event("plugin_add_button_click", 100, nil))
	want := commonEnvironment()
	want["app_version"] = "test-version"
	if got := b.telemetry.list()[0]["attributes"]; !reflect.DeepEqual(got, want) {
		t.Fatalf("attributes %v", got)
	}
}

func TestUnloadSuppressesALateIdentity(t *testing.T) {
	b := setup(t, true)
	release := make(chan struct{})
	b.account.next <- func() (map[string]any, error) { <-release; return nil, nil }
	done := make(chan struct{})
	go func() { b.service.Report(event("desktop_app_launch", 100, nil)); close(done) }()
	waitFor(t, func() bool { return b.account.calls.Load() == 1 })
	if err := b.fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	close(release)
	<-done
	if len(b.telemetry.list()) != 0 {
		t.Fatal("emitted after unload")
	}
}

// TestCollectsLiveCompactionFromTheSessionFeed drives the real Session store:
// its append feed is the emitter every `session/event` listener sees.
func TestCollectsLiveCompactionFromTheSessionFeed(t *testing.T) {
	for _, enabled := range []bool{true, false} {
		b := setup(t, enabled)
		if err := agentlooptestkit.MountDependencies(b.root, nil); err != nil {
			t.Fatal(err)
		}
		store, _ := cordis.Get(b.root, session.Key)
		live, err := store.Prepare(session.SessionID("analytics-compaction"), nil)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := store.Enter(live); err != nil {
			t.Fatal(err)
		}
		if err := store.Announce(live); err != nil {
			t.Fatal(err)
		}
		if _, err := live.Append("turn/start", map[string]any{"turn": 1}, nil); err != nil {
			t.Fatal(err)
		}
		if _, err := live.Append("compaction/start", map[string]any{"compactionId": "analytics-compaction", "turn": 1}, nil); err != nil {
			t.Fatal(err)
		}
		if _, err := live.Append("compaction/start", map[string]any{"compactionId": "analytics-compaction"}, nil); err != nil {
			t.Fatal(err)
		}
		if enabled {
			waitFor(t, func() bool { return len(b.telemetry.list()) == 2 })
			triggers := map[any]bool{}
			for _, record := range b.telemetry.list() {
				attributes := record["attributes"].(map[string]any)
				triggers[attributes["trigger_type"]] = true
				if attributes["session_id"] != "analytics-compaction" {
					t.Fatalf("%v", attributes)
				}
			}
			if !triggers["manual"] || !triggers["auto"] {
				t.Fatalf("triggers %v", triggers)
			}
		} else {
			time.Sleep(20 * time.Millisecond)
			if len(b.telemetry.list()) != 0 || b.account.calls.Load() != 0 {
				t.Fatal("collected while disabled")
			}
		}
	}
}

func TestIsolatesExporterFailure(t *testing.T) {
	b := setup(t, true)
	b.account.next <- func() (map[string]any, error) { return nil, errors.New("account unavailable") }
	b.service.Report(event("desktop_app_launch", 1, nil))
	if _, ok := b.telemetry.list()[0]["attributes"].(map[string]any)["user_id"]; ok {
		t.Fatal("user_id present")
	}
	b.telemetry.fail.Store(true)
	b.service.Report(event("desktop_app_launch", 2, nil))
}

func TestRequiresTheExporterEvenWhenDisabled(t *testing.T) {
	root := newRoot(t)
	if _, err := root.Provide(accountKey, DeviceIdentityProvider(&fakeAccount{base: func() (map[string]any, error) { return nil, nil }})); err != nil {
		t.Fatal(err)
	}
	if _, err := root.Plugin(&Plugin{}, map[string]any{"enabled": false}); err != nil {
		t.Fatal(err)
	}
	if _, ok := root.Get(Key); ok {
		t.Fatal("activated without productTelemetry")
	}
	if _, err := root.Provide(telemetryKey, ProductTelemetryEmitter(&fakeTelemetry{})); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { _, ok := root.Get(Key); return ok })
	service, _ := root.Get(Key)
	if service.Enabled() {
		t.Fatal("enabled")
	}
}

type policyStream struct {
	values chan bool
	done   chan error
}

func watch(ctx context.Context, s *ProductAnalytics) *policyStream {
	p := &policyStream{values: make(chan bool), done: make(chan error, 1)}
	go func() {
		p.done <- s.WatchPolicy(ctx, func(v bool) error {
			select {
			case p.values <- v:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		})
	}()
	return p
}

func (p *policyStream) next(t *testing.T) bool {
	t.Helper()
	select {
	case v := <-p.values:
		return v
	case <-time.After(5 * time.Second):
		t.Fatal("no policy value")
	}
	return false
}

func (p *policyStream) ended(t *testing.T) {
	t.Helper()
	select {
	case <-p.done:
	case v := <-p.values:
		t.Fatalf("unexpected value %v", v)
	case <-time.After(5 * time.Second):
		t.Fatal("the stream did not end")
	}
}

func TestStreamsLivePolicyAndRejectsIntakeDisabledDuringIdentityLookup(t *testing.T) {
	b := setup(t, true)
	lifetime, cancel := context.WithCancel(context.Background())
	stream := watch(lifetime, b.service)
	if !stream.next(t) {
		t.Fatal("initial policy")
	}
	release := make(chan struct{})
	b.account.next <- func() (map[string]any, error) { <-release; return nil, nil }
	done := make(chan struct{})
	go func() { b.service.Report(event("auth_page_view", 1, nil)); close(done) }()
	waitFor(t, func() bool { return b.account.calls.Load() == 1 })
	disabled, _ := cosmokit.CreateVolatile(false)
	cosmokit.UpdateVolatile(b.service.config.Enabled, disabled)
	fiberCtx, _ := b.fiber.Context()
	fiberCtx.Emit("loader/volatile-update", []any{[]any{"enabled"}})
	if stream.next(t) {
		t.Fatal("policy did not change")
	}
	close(release)
	<-done
	if len(b.telemetry.list()) != 0 {
		t.Fatal("emitted while disabled")
	}
	cancel()
	stream.ended(t)
}

func TestWakesPolicyReadersOnDisposalAndRegistersHiddenSettings(t *testing.T) {
	b := setup(t, true)
	forms := dshsettings.New(b.root)
	if _, err := b.root.Provide(dshsettings.Key, forms); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool {
		presentation, ok := forms.PresentationOf(b.fiber)
		return ok && presentation.Auto != nil && !*presentation.Auto
	})
	stream := watch(context.Background(), b.service)
	stream.next(t)
	if err := b.fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	stream.ended(t)
	b.root.WhenIdle()
	if _, ok := forms.PresentationOf(b.fiber); ok {
		t.Fatal("presentation not withdrawn")
	}
}

func TestSharesOneEnvironmentQueryAndKeepsIdentityFresh(t *testing.T) {
	b := setup(t, true)
	pending := make(chan struct{})
	b.collector.next = []func(QueryOptions) EnvironmentAttributes{func(QueryOptions) EnvironmentAttributes { <-pending; return fixtureEnvironment }}
	var wg sync.WaitGroup
	wg.Add(1)
	go func() { defer wg.Done(); b.service.Report(event("auth_page_view", 1, nil)) }()
	waitFor(t, func() bool { return b.collector.calls.Load() == 1 && b.account.calls.Load() == 1 })
	b.account.next <- func() (map[string]any, error) {
		return map[string]any{"userId": "user-2", "osVersion": "untrusted-os"}, nil
	}
	wg.Add(1)
	go func() { defer wg.Done(); b.service.Report(event("desktop_app_launch", 2, nil)) }()
	waitFor(t, func() bool { return b.account.calls.Load() == 2 })
	if b.collector.calls.Load() != 1 || len(b.telemetry.list()) != 0 {
		t.Fatal("environment not shared")
	}
	close(pending)
	wg.Wait()
	users := map[any]bool{}
	for _, record := range b.telemetry.list() {
		attributes := record["attributes"].(map[string]any)
		users[attributes["user_id"]] = true
		if attributes["os_version_full"] != "10.0.26300.9457" {
			t.Fatal(attributes)
		}
	}
	if !users["user-1"] || !users["user-2"] {
		t.Fatalf("users %v", users)
	}
	b.service.Report(event("auth_page_view", 3, nil))
	if b.collector.calls.Load() != 1 || b.account.calls.Load() != 3 {
		t.Fatal("environment re-queried or identity cached")
	}
}

func TestCachesFailedEnvironmentFields(t *testing.T) {
	b := setup(t, true)
	b.collector.value = EnvironmentAttributes{OSName: "windows", AppArch: "x64", MissingFields: map[string]MissingReason{"os_version_full": "timeout"}}
	b.service.Report(event("auth_page_view", 1, nil))
	b.service.Report(event("auth_page_view", 2, nil))
	records := b.telemetry.list()
	if b.collector.calls.Load() != 1 || len(records) != 2 || records[0]["attributes"].(map[string]any)["missing_fields"] != "os_version_full=timeout" {
		t.Fatalf("%v", records)
	}
}

func TestAbortsEnvironmentSamplingOnDisposal(t *testing.T) {
	b := setup(t, true)
	pending := make(chan struct{})
	aborted := make(chan struct{})
	b.collector.next = []func(QueryOptions) EnvironmentAttributes{func(options QueryOptions) EnvironmentAttributes {
		<-options.Signal.Done()
		close(aborted)
		<-pending
		return fixtureEnvironment
	}}
	done := make(chan struct{})
	go func() { b.service.Report(event("desktop_app_launch", 1, nil)); close(done) }()
	waitFor(t, func() bool { return b.collector.calls.Load() == 1 })
	var disposed atomic.Bool
	disposal := make(chan struct{})
	go func() { _ = b.fiber.Dispose(); disposed.Store(true); close(disposal) }()
	<-aborted
	if disposed.Load() {
		t.Fatal("disposal did not wait for sampling")
	}
	close(pending)
	<-done
	<-disposal
	if len(b.telemetry.list()) != 0 {
		t.Fatal("emitted a late result")
	}
}

func TestEncodesFailedFieldsAsASortedScalar(t *testing.T) {
	b := setup(t, true)
	environment := fixtureEnvironment
	environment.MissingFields = map[string]MissingReason{"os_version_full": "timeout", "cpu_physical_core_count": "query-failed"}
	b.collector.value = environment
	b.service.Report(event("auth_page_view", 1, nil))
	if got := b.telemetry.list()[0]["attributes"].(map[string]any)["missing_fields"]; got != "cpu_physical_core_count=query-failed,os_version_full=timeout" {
		t.Fatal(got)
	}
}

func TestConfigSchemaJSON(t *testing.T) {
	expectSchemaJSON(t, Config, `{"uid":19,"refs":{"7":{"type":"boolean","meta":{"default":true,"volatile":true}},"8":{"type":"string","meta":{}},"13":{"type":"number","meta":{"step":1,"min":1,"max":2147483647,"default":5000}},"18":{"type":"number","meta":{"step":1,"min":1,"max":2147483647,"default":16384}},"19":{"type":"object","meta":{"default":{}},"dict":{"enabled":7,"appVersion":8,"environmentQueryTimeoutMillis":13,"environmentQueryMaxOutputBytes":18}}}}`)
}

func TestProductEventStrictCodec(t *testing.T) {
	var e ProductEvent
	for _, valid := range []string{
		`{"eventName":"desktop_app_launch","attributes":{},"timestamp":1}`,
		`{"eventName":"send_button_click","attributes":{"run_mode":"plan","msg_type":"steer","is_new_session":true,"agent_preset":"other"},"timestamp":2}`,
		`{"eventName":"install_plugin_result","attributes":{"input_value":"x","is_success":false,"duration":1.5},"timestamp":3}`,
	} {
		if err := json.Unmarshal([]byte(valid), &e); err != nil {
			t.Fatalf("%s: %v", valid, err)
		}
	}
	for _, invalid := range []string{
		`{"eventName":"desktop_app_launch","attributes":{"x":1},"timestamp":1}`,
		`{"eventName":"unknown","attributes":{},"timestamp":1}`,
		`{"eventName":"auth_page_click","attributes":{"button_name":"other"},"timestamp":1}`,
		`{"eventName":"auth_page_click","attributes":{},"timestamp":1}`,
		`{"eventName":"desktop_app_launch","attributes":{},"timestamp":"1"}`,
		`{"eventName":"desktop_app_launch","attributes":{},"timestamp":1,"extra":true}`,
		`{"eventName":"desktop_app_launch","timestamp":1}`,
	} {
		if err := json.Unmarshal([]byte(invalid), &e); err == nil {
			t.Fatalf("%s accepted", invalid)
		}
	}
}

func waitFor(t *testing.T, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !condition() {
		if time.Now().After(deadline) {
			t.Fatal("condition not reached")
		}
		time.Sleep(2 * time.Millisecond)
	}
}
