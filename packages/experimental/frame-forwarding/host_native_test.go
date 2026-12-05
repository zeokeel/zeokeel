// Port of DSH packages/experimental/frame-forwarding/tests/native.host.spec.ts.
//
// The addon binding checks the build record, wraps the receiver's exports,
// reads the fields of presentation errors, and rejects protocol mismatches
// before loading the addon.

package frameforwarding

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"testing"

	"github.com/zeokeel/zeokeel/internal/nodeos"
	sharedtexture "github.com/zeokeel/zeokeel/packages/shared-texture/shared-texture"
)

var nativePlatform = nodeos.Platform() + "-" + nodeos.Arch()

func currentRecord() map[string]any {
	return map[string]any{"platform": nativePlatform, "protocolVersion": FrameForwardingProtocolVersion, "capabilities": FrameForwardingCapabilityNames}
}

// recordingAddon stands in for the addon and records every call.
type recordingAddon struct {
	mu    sync.Mutex
	calls [][]any
	emit  func(FrameForwardingReceiverEvent)
}

type addonBudget struct{ bytes int64 }

func (a *recordingAddon) record(call ...any) {
	a.mu.Lock()
	a.calls = append(a.calls, call)
	a.mu.Unlock()
}

func (a *recordingAddon) CreateBudget(maxBytes int64) (any, error) { return addonBudget{maxBytes}, nil }
func (a *recordingAddon) Create(maxFrames int, maxBytes int64, onEvent func(FrameForwardingReceiverEvent), budget any,
	displayAdapter string, readbackTimeoutMs int64) (any, string, error) {
	a.record("create", maxFrames, maxBytes, budget, displayAdapter, readbackTimeoutMs)
	a.emit = onEvent
	onEvent(FrameForwardingReceiverEvent{Type: "connected", ConnectionID: 1, PID: 7})
	return "native", "1|7|secret|name", nil
}
func (a *recordingAddon) Send(native any, connectionID FrameConnectionID, json string) error {
	a.record("send", native, connectionID, json)
	return nil
}
func (a *recordingAddon) Release(native any, deliveryID FrameForwardingDeliveryID) bool {
	a.record("release", native, deliveryID)
	return deliveryID == 1
}
func (a *recordingAddon) AttachSink(native any, rx string, sink sharedtexture.SharedTextureNativeSink, timeoutMs int64) error {
	a.record("attachSink", native, rx, sink, timeoutMs)
	return nil
}
func (a *recordingAddon) SetDeliverable(native any, state *FrameForwardingDeliverable) {
	a.record("setDeliverable", native, state)
}
func (a *recordingAddon) Close(native any) *Future {
	a.record("close", native)
	return Settled(nil)
}

// fakeAddon writes the build record beside an addon path and makes the loader
// return addon for it.
func fakeAddon(t *testing.T, record any) (string, *recordingAddon) {
	t.Helper()
	root := t.TempDir()
	path := filepath.Join(root, "frame-forwarding.node")
	encoded, _ := json.Marshal(record)
	if err := os.WriteFile(filepath.Join(root, "frame-forwarding.json"), encoded, 0o644); err != nil {
		t.Fatal(err)
	}
	addon := &recordingAddon{}
	previous := loadAddon
	loadAddon = func(loaded string) (Addon, error) {
		if loaded != path {
			return nil, fmt.Errorf("unexpected addon %s", loaded)
		}
		return addon, nil
	}
	t.Cleanup(func() { loadAddon = previous })
	return path, addon
}

func TestTheLoaderExpectsTheProtocolVersionAndHandshakeCapabilitiesTheNativeSourcesDeclare(t *testing.T) {
	if FrameForwardingProtocolVersion != 2 {
		t.Fatal(FrameForwardingProtocolVersion)
	}
	if !reflect.DeepEqual(FrameForwardingCapabilityNames, []string{"transferable-tx", "producer-local-handles"}) {
		t.Fatal(FrameForwardingCapabilityNames)
	}
}

func TestRefusesAnAddonWhoseBuildRecordNamesAnIncompatibleBuild(t *testing.T) {
	with := func(key string, value any) map[string]any {
		record := currentRecord()
		record[key] = value
		return record
	}
	for _, c := range []struct {
		name   string
		record any
	}{
		{"another platform", with("platform", "other-arch")},
		{"another protocol version", with("protocolVersion", FrameForwardingProtocolVersion+1)},
		{"the fixed-size packets of protocol 1", with("protocolVersion", 1)},
		{"a protocol 1 receiver without transferable channels", map[string]any{"platform": nativePlatform, "protocolVersion": FrameForwardingProtocolVersion}},
		{"other capabilities", with("capabilities", []string{"transferable-tx", "other"})},
		{"the capabilities of the 0.2.2 receiver", with("capabilities", []string{"transferable-tx"})},
		{"capabilities that are not a list", with("capabilities", "transferable-tx")},
		{"no fields", nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			path, _ := fakeAddon(t, c.record)
			if _, err := LoadFrameForwardingBindings(path); !errorIs(err, "install a compatible Desktop build") {
				t.Fatal(err)
			}
		})
	}
}

func TestRequiresAnAbsoluteAddonPathSuppliedByDesktop(t *testing.T) {
	if _, err := LoadFrameForwardingBindings("frame-forwarding.node"); !errorIs(err, "must be absolute") {
		t.Fatal(err)
	}
}

func TestRefusesAnAddonWithoutABuildRecord(t *testing.T) {
	if _, err := LoadFrameForwardingBindings(filepath.Join(t.TempDir(), "missing-frame-forwarding", "frame-forwarding.node")); err == nil {
		t.Fatal("loaded")
	}
}

// Go-only: without a Node-API runtime a compatible addon is still refused,
// which the forwarder reports as `receiver-unavailable`.
func TestACompatibleAddonIsRefusedWithoutANodeAPIRuntime(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "frame-forwarding.node")
	encoded, _ := json.Marshal(currentRecord())
	if err := os.WriteFile(filepath.Join(root, "frame-forwarding.json"), encoded, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadFrameForwardingBindings(path); !errorIs(err, "Node-API addon") {
		t.Fatal(err)
	}
}

func TestWrapsBudgetsAndReceiversOverTheAddonExports(t *testing.T) {
	path, _ := fakeAddon(t, currentRecord())
	bindings, err := LoadFrameForwardingBindings(path)
	if err != nil {
		t.Fatal(err)
	}
	var events []FrameForwardingReceiverEvent
	budget, _ := bindings.CreateBudget(4096)
	receiver, err := bindings.CreateReceiver(FrameForwardingReceiverOptions{MaxFrames: 2, MaxBytes: 4096, Budget: budget, ReadbackTimeoutMs: 500},
		func(event FrameForwardingReceiverEvent) { events = append(events, event) })
	if err != nil {
		t.Fatal(err)
	}
	if receiver.Tx() != "1|7|secret|name" {
		t.Fatal(receiver.Tx())
	}
	sameJSON(t, events, []FrameForwardingReceiverEvent{{Type: "connected", ConnectionID: 1, PID: 7}})
	if err := receiver.Send(1, `{"type":"viewport"}`); err != nil {
		t.Fatal(err)
	}
	if !receiver.Release(1) || receiver.Release(2) {
		t.Fatal("release")
	}
	first := receiver.Close()
	if receiver.Close() != first {
		t.Fatal("close not memoized")
	}
	if err := first.Wait(); err != nil {
		t.Fatal(err)
	}
	adapter := FrameForwardingAdapterID("d")
	if _, err := bindings.CreateReceiver(FrameForwardingReceiverOptions{MaxFrames: 1, MaxBytes: 1, Budget: &FrameForwardingBudget{}, DisplayAdapter: &adapter, ReadbackTimeoutMs: 1},
		func(FrameForwardingReceiverEvent) {}); !errorIs(err, "budget from createBudget()") {
		t.Fatal(err)
	}
}

func TestPassesADisplayAdapterStringAndConnectionScopedControlThroughToTheAddon(t *testing.T) {
	path, addon := fakeAddon(t, currentRecord())
	bindings, err := LoadFrameForwardingBindings(path)
	if err != nil {
		t.Fatal(err)
	}
	budget, _ := bindings.CreateBudget(8192)
	adapter := FrameForwardingAdapterID("0:1")
	receiver, err := bindings.CreateReceiver(FrameForwardingReceiverOptions{MaxFrames: 3, MaxBytes: 8192, Budget: budget, DisplayAdapter: &adapter, ReadbackTimeoutMs: 10},
		func(FrameForwardingReceiverEvent) {})
	if err != nil {
		t.Fatal(err)
	}
	_ = receiver.Send(4, `{"type":"viewport"}`)
	receiver.Release(1)
	_ = receiver.AttachSink("rx-1", firstSink, 5000)
	gate := &FrameForwardingDeliverable{ConnectionID: 4, Visible: true, MaxGeneration: 2}
	receiver.SetDeliverable(gate)
	receiver.SetDeliverable(nil)
	_ = receiver.Close().Wait()
	want := [][]any{
		{"create", 3, int64(8192), addonBudget{8192}, "0:1", int64(10)}, {"send", "native", FrameConnectionID(4), `{"type":"viewport"}`},
		{"release", "native", FrameForwardingDeliveryID(1)}, {"attachSink", "native", "rx-1", firstSink, int64(5000)},
		{"setDeliverable", "native", gate}, {"setDeliverable", "native", (*FrameForwardingDeliverable)(nil)},
		{"close", "native"},
	}
	if !reflect.DeepEqual(addon.calls, want) {
		t.Fatalf("%#v", addon.calls)
	}
}

func TestReadsTheSourceRequestAndErrorOfAPresentationErrorAndPassesOtherEventsUnchanged(t *testing.T) {
	path, addon := fakeAddon(t, currentRecord())
	bindings, err := LoadFrameForwardingBindings(path)
	if err != nil {
		t.Fatal(err)
	}
	var events []FrameForwardingReceiverEvent
	budget, _ := bindings.CreateBudget(4096)
	if _, err := bindings.CreateReceiver(FrameForwardingReceiverOptions{MaxFrames: 1, MaxBytes: 4096, Budget: budget, ReadbackTimeoutMs: 10},
		func(event FrameForwardingReceiverEvent) { events = append(events, event) }); err != nil {
		t.Fatal(err)
	}
	emit := func(text string) {
		addon.emit(FrameForwardingReceiverEvent{Type: "presentation-error", ConnectionID: 1, Text: &text})
	}
	emit(`{"source":"presentation","requestId":"tile","error":"Native frame transfer failed: renderer import failed"}`)
	emit(`{"source":"producer","error":"Invalid native frame metadata: metadata is not valid JSON"}`)
	emit(`{"source":"producer","requestId":7,"error":"unnamed request"}`)
	// Text the receiver did not write as presentation-error JSON is reported
	// as a presentation failure.
	malformed := []string{"not json", "null", `{"source":"desktop","error":"x"}`, `{"source":"producer","error":1}`, `{"error":"x"}`, `{"source":"producer"}`}
	for _, text := range malformed {
		emit(text)
	}
	addon.emit(FrameForwardingReceiverEvent{Type: "presentation-invalidated", ConnectionID: 1, Text: ptr("Desktop invalidated a presented frame")})
	want := []FrameForwardingReceiverEvent{
		{Type: "presentation-error", ConnectionID: 1, Source: SourcePresentation, RequestID: ptr("tile"), Text: ptr("Native frame transfer failed: renderer import failed")},
		{Type: "presentation-error", ConnectionID: 1, Source: SourceProducer, Text: ptr("Invalid native frame metadata: metadata is not valid JSON")},
		{Type: "presentation-error", ConnectionID: 1, Source: SourceProducer, Text: ptr("unnamed request")},
	}
	for _, text := range malformed {
		want = append(want, FrameForwardingReceiverEvent{Type: "presentation-error", ConnectionID: 1, Source: SourcePresentation, Text: ptr(text)})
	}
	want = append(want, FrameForwardingReceiverEvent{Type: "presentation-invalidated", ConnectionID: 1, Text: ptr("Desktop invalidated a presented frame")})
	if !reflect.DeepEqual(events[1:], want) {
		sameJSON(t, events[1:], want)
		t.Fatalf("%+v", events[1:])
	}
}
