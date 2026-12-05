// Port of DSH packages/experimental/browser-use-stagehand-native/tests/worker-rpc.spec.ts:
// reply channels retain their errors and release canceled channels.

package browserusestagehandnative

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
)

// channelPair is one connected sender/port pair.
type channelPair struct {
	sender *portSender
	port   *Port
}

// portSender delivers frames into one port, like a Worker's parentPort.
type portSender struct {
	mu     sync.Mutex
	frames []any
	port   *Port
}

func (s *portSender) Send(frame any) error {
	s.mu.Lock()
	s.frames = append(s.frames, frame)
	port, _ := frame.(map[string]any)["reply"].(*Port)
	s.mu.Unlock()
	s.port = port
	return nil
}

// received returns the first posted frame.
func (s *portSender) received(t *testing.T) map[string]any {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		s.mu.Lock()
		if len(s.frames) > 0 {
			frame, _ := s.frames[0].(map[string]any)
			s.mu.Unlock()
			return frame
		}
		s.mu.Unlock()
		time.Sleep(time.Millisecond)
	}
	t.Fatal("no frame reached the peer")
	return nil
}

// TestRequestRoundTripsOneOperation covers DSH's dedicated reply channel.
func TestRequestRoundTripsOneOperation(t *testing.T) {
	sender := &portSender{}
	type outcome struct {
		value any
		err   error
	}
	results := make(chan outcome, 1)
	go func() {
		value, err := Request(sender, "extract", map[string]any{"pageId": "tab-1", "instruction": "Read the heading."}, nil)
		results <- outcome{value: value, err: err}
	}()
	frame := sender.received(t)
	if frame["method"] != "extract" {
		t.Fatalf("method = %v", frame["method"])
	}
	if err := Answer(frame, func(method string, args any) (any, error) {
		if method != "extract" {
			t.Fatalf("execute method = %q", method)
		}
		return map[string]any{"heading": "Fixture", "count": 2}, nil
	}); err != nil {
		t.Fatal(err)
	}
	result := <-results
	if result.err != nil {
		t.Fatal(result.err)
	}
	encoded, _ := json.Marshal(result.value)
	if string(encoded) != `{"count":2,"heading":"Fixture"}` {
		t.Fatalf("value = %s", encoded)
	}
}

// TestAnswerReportsAnOperationRejection covers DSH's non-Stagehand failures.
func TestAnswerReportsAnOperationRejection(t *testing.T) {
	for _, failure := range []error{errors.New("Browser operation failed"), errors.New("Browser operation refused")} {
		t.Run(failure.Error(), func(t *testing.T) {
			sender := &portSender{}
			results := make(chan error, 1)
			go func() {
				_, err := Request(sender, "navigate", map[string]any{"url": "https://example.com"}, nil)
				results <- err
			}()
			frame := sender.received(t)
			if err := Answer(frame, func(string, any) (any, error) { return nil, failure }); err != nil {
				t.Fatal(err)
			}
			err := <-results
			var stagehand *StagehandError
			if !errors.As(err, &stagehand) {
				t.Fatalf("error = %T %v", err, err)
			}
			if stagehand.Code != CodeOperationFailed || stagehand.Message != failure.Error() {
				t.Fatalf("error = %+v", stagehand.HarnessError)
			}
		})
	}
}

// TestRequestRebuildsAStagehandErrorFromItsNameAndCode covers DSH's identity
// transport.
func TestRequestRebuildsAStagehandErrorFromItsNameAndCode(t *testing.T) {
	sender := &portSender{}
	results := make(chan error, 1)
	go func() {
		_, err := Request(sender, "act", map[string]any{"instruction": "Click the button."}, nil)
		results <- err
	}()
	if err := Answer(sender.received(t), func(string, any) (any, error) {
		return nil, NewStagehandError("Button missing", CodeActFailed, nil)
	}); err != nil {
		t.Fatal(err)
	}
	err := <-results
	var stagehand *StagehandError
	if !errors.As(err, &stagehand) {
		t.Fatalf("error = %T", err)
	}
	if stagehand.Name != ErrorName || stagehand.Code != CodeActFailed || stagehand.Message != "Button missing" {
		t.Fatalf("error = %+v", stagehand.HarnessError)
	}
}

// TestUnknownTransportedIdentityBecomesAnOperationFailure covers DSH's
// classification of a foreign name or code.
func TestUnknownTransportedIdentityBecomesAnOperationFailure(t *testing.T) {
	responses := []map[string]any{
		{"ok": false, "error": "Unknown failure", "name": ErrorName, "code": "STAGEHAND_UNKNOWN"},
		{"ok": false, "error": "Foreign failure", "name": "OtherError", "code": CodeActFailed},
	}
	for _, response := range responses {
		t.Run(response["error"].(string), func(t *testing.T) {
			sender := &portSender{}
			results := make(chan error, 1)
			go func() {
				_, err := Request(sender, "act", map[string]any{"instruction": "Click the button."}, nil)
				results <- err
			}()
			frame := sender.received(t)
			reply, ok := frame["reply"].(*Port)
			if !ok {
				t.Fatal("no reply channel")
			}
			if err := reply.Send(response); err != nil {
				t.Fatal(err)
			}
			reply.Close()
			err := <-results
			var stagehand *StagehandError
			if !errors.As(err, &stagehand) {
				t.Fatalf("error = %T", err)
			}
			if stagehand.Code != CodeOperationFailed || stagehand.Message != response["error"] {
				t.Fatalf("error = %+v", stagehand.HarnessError)
			}
		})
	}
}

// TestMalformedResponsesRejectAndCloseTheReplyChannel covers DSH's strict reply
// schema.
func TestMalformedResponsesRejectAndCloseTheReplyChannel(t *testing.T) {
	responses := []map[string]any{
		{"ok": true, "value": "unexpected", "extra": true},
		{"ok": false, "error": 42},
		{"value": "missing status"},
	}
	for name, response := range responses {
		t.Run(string(rune('a'+name)), func(t *testing.T) {
			sender := &portSender{}
			results := make(chan error, 1)
			go func() {
				_, err := Request(sender, "tabs", map[string]any{"action": "list"}, nil)
				results <- err
			}()
			frame := sender.received(t)
			reply := frame["reply"].(*Port)
			if err := reply.Send(response); err != nil {
				t.Fatal(err)
			}
			reply.Close()
			err := <-results
			var stagehand *StagehandError
			if !errors.As(err, &stagehand) || stagehand.Code != CodeWorkerFailed || stagehand.Message != MalformedResponseMessage {
				t.Fatalf("error = %v", err)
			}
		})
	}
}

// TestPeerShutdownRejectsInsteadOfHanging covers DSH's reply-channel close.
func TestPeerShutdownRejectsInsteadOfHanging(t *testing.T) {
	sender := &portSender{}
	results := make(chan error, 1)
	go func() {
		_, err := Request(sender, "observe", map[string]any{"instruction": "Find a button."}, nil)
		results <- err
	}()
	frame := sender.received(t)
	frame["reply"].(*Port).Close()
	err := <-results
	var stagehand *StagehandError
	if !errors.As(err, &stagehand) || stagehand.Code != CodeWorkerFailed || !strings.Contains(stagehand.Message, ClosedReplyMessage) {
		t.Fatalf("error = %v", err)
	}
}

// TestCancellationReleasesTheReplyChannel covers DSH's abort path.
func TestCancellationReleasesTheReplyChannel(t *testing.T) {
	t.Run("with an error reason", func(t *testing.T) {
		sender := &portSender{}
		controller, cancel := context.WithCancelCause(context.Background())
		results := make(chan error, 1)
		go func() {
			_, err := Request(sender, "act", map[string]any{"instruction": "Click."}, controller)
			results <- err
		}()
		frame := sender.received(t)
		cancel(errors.New("Session disposed"))
		err := <-results
		if err == nil || err.Error() != "Session disposed" {
			t.Fatalf("error = %v", err)
		}
		reply := frame["reply"].(*Port)
		select {
		case <-reply.Done():
		default:
			t.Fatal("the canceled request did not release its reply channel")
		}
	})
	t.Run("without a reason", func(t *testing.T) {
		sender := &portSender{}
		controller, cancel := context.WithCancel(context.Background())
		results := make(chan error, 1)
		go func() {
			_, err := Request(sender, "act", map[string]any{"instruction": "Click."}, controller)
			results <- err
		}()
		sender.received(t)
		cancel()
		err := <-results
		var stagehand *StagehandError
		if !errors.As(err, &stagehand) || stagehand.Code != CodeWorkerFailed || stagehand.Message != CanceledRequestMessage {
			t.Fatalf("error = %v", err)
		}
	})
}

// TestAnAlreadyCanceledRequestIsNotDispatched covers DSH's pre-dispatch check.
func TestAnAlreadyCanceledRequestIsNotDispatched(t *testing.T) {
	sender := &portSender{}
	controller, cancel := context.WithCancelCause(context.Background())
	cancel(errors.New("Canceled before dispatch"))
	if _, err := Request(sender, "tabs", nil, controller); err == nil || err.Error() != "Canceled before dispatch" {
		t.Fatalf("error = %v", err)
	}
	sender.mu.Lock()
	defer sender.mu.Unlock()
	if len(sender.frames) != 0 {
		t.Fatalf("frames = %v", sender.frames)
	}
}

// TestAnswerRejectsMalformedEnvelopesBeforeInvokingTheOperation covers DSH's
// request schema.
func TestAnswerRejectsMalformedEnvelopesBeforeInvokingTheOperation(t *testing.T) {
	invoked := false
	err := Answer(map[string]any{"method": 42, "args": map[string]any{}}, func(string, any) (any, error) {
		invoked = true
		return nil, nil
	})
	if err == nil {
		t.Fatal("a malformed envelope was accepted")
	}
	if invoked {
		t.Fatal("the operation ran for a malformed envelope")
	}
}

// TestAnAbandonedReplyDoesNotBreakTheProtocol covers DSH's dropped message to a
// released peer port: answering a canceled request must not fail the worker.
func TestAnAbandonedReplyDoesNotBreakTheProtocol(t *testing.T) {
	reply := NewPort()
	reply.Close()
	err := Answer(map[string]any{"method": "ready", "args": nil, "reply": reply},
		func(string, any) (any, error) { return "ready", nil })
	if err != nil {
		t.Fatalf("an abandoned reply failed the protocol: %v", err)
	}
}
