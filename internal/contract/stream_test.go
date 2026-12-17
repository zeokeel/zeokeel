package contract

import (
	"context"
	"encoding/json"
	"testing"
)

type recSink struct{ events []string }

func (r *recSink) Emit(_ context.Context, event string, _ json.RawMessage) error {
	r.events = append(r.events, event)
	return nil
}

func TestStreamSinkFromContext(t *testing.T) {
	if StreamSinkFrom(context.Background()) != nil {
		t.Fatal("no sink by default")
	}
	s := &recSink{}
	ctx := WithStreamSink(context.Background(), s)
	if err := StreamSinkFrom(ctx).Emit(ctx, "delta", json.RawMessage(`{}`)); err != nil {
		t.Fatal(err)
	}
	if len(s.events) != 1 || s.events[0] != "delta" {
		t.Fatalf("got %v", s.events)
	}
}
