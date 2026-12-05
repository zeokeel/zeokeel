package timer

import (
	"errors"
	"sync/atomic"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"
)

type probe struct{ ctx cordis.Context }

func (*probe) Name() string { return "probe" }
func (p *probe) Activate(ctx cordis.Context, _ cordis.Value) error {
	p.ctx = ctx
	return nil
}

func setup(t *testing.T) (*TimerService, *probe, *cordis.Fiber) {
	t.Helper()
	root := cordis.Root()
	if _, err := root.Plugin(Plugin{}, nil); err != nil {
		t.Fatal(err)
	}
	service, ok := root.Get(Key)
	if !ok {
		t.Fatal("timer service missing")
	}
	p := &probe{}
	fiber, err := root.Plugin(p, nil)
	if err != nil {
		t.Fatal(err)
	}
	return service, p, fiber
}

func TestTimeoutFiresAndIsCancelledByUnload(t *testing.T) {
	service, p, fiber := setup(t)
	fired := make(chan struct{}, 1)
	if _, err := service.Timeout(p.ctx, func() { fired <- struct{}{} }, time.Millisecond); err != nil {
		t.Fatal(err)
	}
	select {
	case <-fired:
	case <-time.After(time.Second):
		t.Fatal("timeout did not fire")
	}
	var late atomic.Bool
	if _, err := service.Timeout(p.ctx, func() { late.Store(true) }, 50*time.Millisecond); err != nil {
		t.Fatal(err)
	}
	if err := fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond)
	if late.Load() {
		t.Fatal("timeout survived fiber disposal")
	}
}

func TestSleep(t *testing.T) {
	service, p, fiber := setup(t)
	if err := service.Sleep(p.ctx, time.Millisecond); err != nil {
		t.Fatal(err)
	}
	result := make(chan error, 1)
	go func() { result <- service.Sleep(p.ctx, time.Hour) }()
	time.Sleep(20 * time.Millisecond)
	_ = fiber.Dispose()
	select {
	case err := <-result:
		if !errors.Is(err, ErrDisposed) || err.Error() != "Context has been disposed" {
			t.Fatalf("got %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("sleep not rejected")
	}
}

func TestIntervalAndTicks(t *testing.T) {
	service, p, fiber := setup(t)
	var count atomic.Int32
	stop, err := service.Interval(p.ctx, func() { count.Add(1) }, 2*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(30 * time.Millisecond)
	stop()
	time.Sleep(5 * time.Millisecond)
	seen := count.Load()
	if seen == 0 {
		t.Fatal("interval never ran")
	}
	time.Sleep(20 * time.Millisecond)
	if count.Load() != seen {
		t.Fatal("interval ran after dispose")
	}
	ticks, err := service.Ticks(p.ctx, 2*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := ticks.Next(); !ok || err != nil {
		t.Fatalf("next: %v %v", ok, err)
	}
	ticks.Return()
	if ok, err := ticks.Next(); ok || err != nil {
		t.Fatalf("after return: %v %v", ok, err)
	}
	pending, _ := service.Ticks(p.ctx, time.Hour)
	result := make(chan error, 1)
	go func() { _, err := pending.Next(); result <- err }()
	time.Sleep(10 * time.Millisecond)
	_ = fiber.Dispose()
	if err := <-result; !errors.Is(err, ErrDisposed) {
		t.Fatalf("got %v", err)
	}
}

func TestDebounceAndThrottle(t *testing.T) {
	service, p, fiber := setup(t)
	calls := make(chan []any, 10)
	debounced, err := service.Debounce(p.ctx, func(args ...any) { calls <- args }, 20*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	debounced.Call(1)
	debounced.Call(2)
	select {
	case args := <-calls:
		if len(args) != 1 || args[0] != 2 {
			t.Fatalf("debounce args %v", args)
		}
	case <-time.After(time.Second):
		t.Fatal("debounce did not fire")
	}
	throttled, err := service.Throttle(p.ctx, func(args ...any) { calls <- args }, 50*time.Millisecond, false)
	if err != nil {
		t.Fatal(err)
	}
	throttled.Call("a")
	if args := <-calls; args[0] != "a" {
		t.Fatalf("leading %v", args)
	}
	throttled.Call("b")
	throttled.Call("c")
	_ = fiber.Dispose()
	time.Sleep(80 * time.Millisecond)
	select {
	case args := <-calls:
		t.Fatalf("trailing call survived disposal: %v", args)
	default:
	}
	throttled.Call("d")
	select {
	case args := <-calls:
		t.Fatalf("disposed wrapper ran: %v", args)
	case <-time.After(20 * time.Millisecond):
	}
}
