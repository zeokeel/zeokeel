// Port of DSH packages/experimental/read-aloud/tests/message.spec.ts:
// windowed lookup of one assistant message in a stored Session log.

package readaloud

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/zeokeel/zeokeel/packages/core/session"
)

func storedLog(length int, replies map[int]session.SessionEvent) []session.SessionEvent {
	events := make([]session.SessionEvent, length)
	for seq := range events {
		if event, ok := replies[seq]; ok {
			events[seq] = event
		} else {
			events[seq] = prompt(seq)
		}
	}
	return events
}

func lengthOf(n int) *int { return &n }

func expectReply(t *testing.T, got *StoredReply, err error, want *StoredReply) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}
}

func expectReads(t *testing.T, handle *logDouble, want ...readCall) {
	t.Helper()
	if got := handle.takeReads(); !reflect.DeepEqual(got, want) {
		t.Fatalf("reads %v, want %v", got, want)
	}
}

func TestSearchesFromTheNewestWindowBackwardWhenTheLogLengthIsKnownAndJoinsTheTextBlocks(t *testing.T) {
	never := context.Background()
	handle := logHandle(storedLog(600, map[int]session.SessionEvent{10: reply(10, "early", "第一段。", "第二段。"), 590: reply(590, "late", "最新。")}))
	got, err := FindReply(never, handle, "late", lengthOf(600))
	expectReply(t, got, err, &StoredReply{Seq: 590, Markdown: "最新。"})
	expectReads(t, handle, readCall{344, 256})
	got, err = FindReply(never, handle, "early", lengthOf(600))
	expectReply(t, got, err, &StoredReply{Seq: 10, Markdown: "第一段。第二段。"})
	expectReads(t, handle, readCall{344, 256}, readCall{88, 256}, readCall{0, 88})
	got, err = FindReply(never, handle, "absent", lengthOf(600))
	expectReply(t, got, err, nil)
	got, err = FindReply(never, handle, "early", lengthOf(0))
	expectReply(t, got, err, nil)
}

func TestSearchesForwardUntilAShortWindowWhenTheLogLengthIsUnknown(t *testing.T) {
	never := context.Background()
	handle := logHandle(storedLog(300, map[int]session.SessionEvent{280: reply(280, "second-window", "找到了。")}))
	got, err := FindReply(never, handle, "second-window", nil)
	expectReply(t, got, err, &StoredReply{Seq: 280, Markdown: "找到了。"})
	expectReads(t, handle, readCall{0, 256}, readCall{256, 256})
	got, err = FindReply(never, handle, "absent", nil)
	expectReply(t, got, err, nil)
	exact := logHandle(storedLog(256, nil))
	got, err = FindReply(never, exact, "absent", nil)
	expectReply(t, got, err, nil)
	expectReads(t, exact, readCall{0, 256}, readCall{256, 256})
}

func TestMatchesOnlyAnAssistantMessageWithTheRequestedIdentity(t *testing.T) {
	never := context.Background()
	handle := logHandle([]session.SessionEvent{prompt(0, "shared"), reply(1, "shared", "回答。"), reply(2, "other", "别的。")})
	got, err := FindReply(never, handle, "shared", lengthOf(3))
	expectReply(t, got, err, &StoredReply{Seq: 1, Markdown: "回答。"})
	got, err = ReplyAt(never, handle, "shared", 1)
	expectReply(t, got, err, &StoredReply{Seq: 1, Markdown: "回答。"})
	for _, seq := range []int{0, 2, 9} {
		got, err = ReplyAt(never, handle, "shared", seq)
		expectReply(t, got, err, nil)
	}
}

func TestStopsReadingWhenTheCallerCancels(t *testing.T) {
	handle := logHandle(storedLog(10, nil))
	cancelled, cancel := context.WithCancelCause(context.Background())
	cancel(errors.New("listener left"))
	if _, err := FindReply(cancelled, handle, "x", lengthOf(10)); err == nil || err.Error() != "listener left" {
		t.Fatal(err)
	}
	if _, err := ReplyAt(cancelled, handle, "x", 0); err == nil || err.Error() != "listener left" {
		t.Fatal(err)
	}
	expectReads(t, handle)
}
