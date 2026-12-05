package messagefeedback

import (
	"reflect"
	"sync"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

// queueRefs is the number of operations admitted on one Session's chain.
func queueRefs(service *MessageFeedbackService, id session.SessionID) int {
	service.mu.Lock()
	defer service.mu.Unlock()
	if queue := service.queues[id]; queue != nil {
		return queue.refs
	}
	return 0
}

// DSH chains every operation of one Session onto its promise tail, so
// operations run in arrival order even when many wait at once.
func TestRunsOneSessionsOperationsInArrivalOrder(t *testing.T) {
	service, err := NewMessageFeedbackService(cordis.Context{}, Config{MaxNoteBytes: 1})
	if err != nil {
		t.Fatal(err)
	}
	const waiting = 32
	release := make(chan struct{})
	started := make(chan struct{})
	var mu sync.Mutex
	var order []int
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		_, _ = enqueue(service, "fifo", func() (struct{}, error) {
			close(started)
			<-release
			return struct{}{}, nil
		})
	}()
	<-started
	admitted := func(n int) {
		deadline := time.Now().Add(5 * time.Second)
		for {
			service.mu.Lock()
			refs := service.queues["fifo"].refs
			service.mu.Unlock()
			if refs == n {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("operation %d was not admitted", n)
			}
			time.Sleep(time.Millisecond)
		}
	}
	for i := range waiting {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _ = enqueue(service, "fifo", func() (struct{}, error) {
				mu.Lock()
				order = append(order, i)
				mu.Unlock()
				return struct{}{}, nil
			})
		}()
		admitted(i + 2)
	}
	close(release)
	wg.Wait()
	want := make([]int, waiting)
	for i := range want {
		want[i] = i
	}
	if !reflect.DeepEqual(order, want) {
		t.Fatalf("operations ran out of arrival order: %v", order)
	}
	service.mu.Lock()
	defer service.mu.Unlock()
	if len(service.queues) != 0 {
		t.Fatalf("settled queues were retained: %v", service.queues)
	}
}

// DSH `MessageFeedbackService.enqueue` chains each complete operation of one
// Session onto that Session's promise tail (`operationTails`), so a later
// request observes the earlier request's committed event (decision D11: same-
// session FIFO). This pins the ordering through the public Remote-facing API:
// the second Put cannot read the log until the first Put has appended and
// flushed its own event, so it must see it.
func TestPublicOperationsObserveTheirPredecessorsCommittedEvent(t *testing.T) {
	h := setupHarness(t, 64)
	const id = session.SessionID("fifo-public-api")
	fixture := newMessageFixture(string(id), 0, "")
	h.persistence.persist(fixture.session)
	firstID, secondID := fixture.assistantMessageIDs[0], fixture.assistantMessageIDs[1]
	base := len(h.persistence.events(id))

	firstRead := make(chan struct{})
	release := make(chan struct{})
	// Release the parked read even when an assertion fails first: the service
	// drain waits for every admitted operation, so a stuck hook would hang the
	// test binary instead of reporting the ordering failure.
	var releaseOnce sync.Once
	releaseFirst := func() { releaseOnce.Do(func() { close(release) }) }
	t.Cleanup(releaseFirst)
	var mu sync.Mutex
	var observed []int
	reads := 0
	h.persistence.mu.Lock()
	h.persistence.onRead = func() {
		mu.Lock()
		reads++
		index := reads
		observed = append(observed, len(h.persistence.events(id)))
		mu.Unlock()
		if index == 1 {
			close(firstRead)
			<-release
		}
	}
	h.persistence.mu.Unlock()

	var wg sync.WaitGroup
	var first, second MessageFeedbackPutResult
	var firstErr, secondErr error
	wg.Add(1)
	go func() {
		defer wg.Done()
		first, firstErr = h.service.Put(put(h, id, firstID, RatingPositive, nil))
	}()
	select {
	case <-firstRead:
	case <-time.After(5 * time.Second):
		t.Fatal("the first operation never reached its log read")
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		second, secondErr = h.service.Put(put(h, id, secondID, RatingNegative, nil))
	}()
	// Wait until the second Put is admitted on the same chain (FIFO) or until
	// it has already read the log (no chain), so "the first operation settles
	// first" is not the reason the second one runs later.
	deadline := time.Now().Add(5 * time.Second)
	for {
		mu.Lock()
		reads := len(observed)
		mu.Unlock()
		if queueRefs(h.service, id) == 2 || reads == 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the second operation was neither admitted on the chain nor started")
		}
		time.Sleep(time.Millisecond)
	}
	releaseFirst()
	wg.Wait()

	if firstErr != nil || secondErr != nil {
		t.Fatal(firstErr, secondErr)
	}
	if !first.OK || !second.OK {
		t.Fatal(jsonOf([]MessageFeedbackPutResult{first, second}))
	}
	if want := []int{base, base + 1}; !reflect.DeepEqual(observed, want) {
		t.Fatalf("each operation saw %v events, want %v (a later operation started before its predecessor committed)", observed, want)
	}
	if got := len(h.persistence.events(id)); got != base+2 {
		t.Fatalf("committed %d events, want %d", got, base+2)
	}
	listed := must(h.service.List(MessageFeedbackListRequest{SessionID: id}))
	if len(listed.Value.Items) != 2 {
		t.Fatal(jsonOf(listed))
	}
	if got := []llm.MessageID{listed.Value.Items[0].MessageID, listed.Value.Items[1].MessageID}; !reflect.DeepEqual(got, []llm.MessageID{firstID, secondID}) {
		t.Fatalf("event order %v, want [%s %s]", got, firstID, secondID)
	}
}
