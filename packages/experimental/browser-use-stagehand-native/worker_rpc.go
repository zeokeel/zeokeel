// Port of DSH packages/experimental/browser-use-stagehand-native/src/worker-rpc.ts:
// one-shot reply channels carry browser operations and their results.
//
// Protocol frames are preserved: a request is `{method, args, reply}` where
// `reply` is a one-shot port, and a response is either `{ok: true, value}` or
// `{ok: false, error, name?, code?}`. What does not survive is the
// structured-clone boundary: Go frames carry values instead of being cloned
// into a Worker heap, so a non-transferable argument or result cannot fail the
// way DSH's `postMessage` does (PARITY.md `## 偏差`).

package browserusestagehandnative

import (
	"context"
	"errors"
	"fmt"
	"sync"
)

// Port is one in-memory one-shot reply channel (DSH `MessagePort`). It is
// usable from any goroutine: senders post frames, the receiving request reads
// the first one, and Close ends the channel for both sides.
type Port struct {
	mu       sync.Mutex
	closed   bool
	messages chan any
	done     chan struct{}
	once     sync.Once
}

// NewPort creates one open reply channel.
func NewPort() *Port {
	return &Port{messages: make(chan any, 1), done: make(chan struct{})}
}

// Send posts one frame (DSH `port.postMessage`). A frame posted after the other
// side released the channel is dropped, exactly as a MessagePort message to a
// closed peer is discarded; only a request that never reaches its peer fails.
func (p *Port) Send(frame any) error {
	select {
	case p.messages <- frame:
		return nil
	case <-p.done:
		return nil
	}
}

// Messages is the frame stream.
func (p *Port) Messages() <-chan any { return p.messages }

// Done closes when the channel closed.
func (p *Port) Done() <-chan struct{} { return p.done }

// Close releases the channel (idempotent).
func (p *Port) Close() {
	p.once.Do(func() {
		p.mu.Lock()
		p.closed = true
		p.mu.Unlock()
		close(p.done)
	})
}

// Sender is the transport a request is posted to (DSH `Worker` or its
// `parentPort`).
type Sender interface {
	Send(frame any) error
}

// MalformedResponseMessage is DSH's reply-validation failure text.
const MalformedResponseMessage = "Stagehand Worker returned a malformed response"

// ClosedReplyMessage is DSH's reply-channel shutdown text.
const ClosedReplyMessage = "Stagehand Worker reply channel closed"

// CanceledRequestMessage is DSH's cancellation text for a request whose abort
// carried no error reason.
const CanceledRequestMessage = "Stagehand Worker request canceled"

// Request sends one operation and releases its reply channel after the
// response or a peer shutdown (DSH `request`).
func Request(target Sender, method string, args any, signal context.Context) (any, error) {
	if err := waitError(signal); err != nil {
		return nil, err
	}
	reply := NewPort()
	defer reply.Close()
	if err := target.Send(map[string]any{"method": method, "args": args, "reply": reply}); err != nil {
		return nil, workerFailure(err.Error(), err)
	}
	done := context.Background().Done()
	if signal != nil {
		done = signal.Done()
	}
	// A reply posted before the channel closed is still delivered, exactly as a
	// queued MessagePort message survives `port.close()`.
	answer := func(raw any) (any, error) {
		response, err := parseResponse(raw)
		if err != nil {
			return nil, workerFailure(MalformedResponseMessage, err)
		}
		if response.ok {
			return response.value, nil
		}
		return nil, operationFailure(response)
	}
	delivered := func() (any, bool) {
		select {
		case raw := <-reply.Messages():
			return raw, true
		default:
			return nil, false
		}
	}
	for {
		select {
		case raw := <-reply.Messages():
			return answer(raw)
		case <-reply.Done():
			if raw, buffered := delivered(); buffered {
				return answer(raw)
			}
			return nil, workerFailure(ClosedReplyMessage, nil)
		case <-done:
			// DSH rethrows an Error reason and reports a bare abort as canceled.
			if cause := context.Cause(signal); cause != nil &&
				!errors.Is(cause, context.Canceled) && !errors.Is(cause, context.DeadlineExceeded) {
				return nil, cause
			}
			if raw, buffered := delivered(); buffered {
				return answer(raw)
			}
			return nil, workerFailure(CanceledRequestMessage, context.Canceled)
		}
	}
}

// responseFrame is one validated reply (DSH `responseSchema`).
type responseFrame struct {
	ok    bool
	value any
	error string
	name  string
	code  string
}

// parseResponse validates one untrusted reply frame. DSH's schema is strict,
// so an undeclared member, a missing `value`, or a non-string `error` is
// malformed.
func parseResponse(raw any) (responseFrame, error) {
	object, ok := raw.(map[string]any)
	if !ok {
		return responseFrame{}, errors.New("the response is not an object")
	}
	status, present := object["ok"]
	okValue, isBoolean := status.(bool)
	if !present || !isBoolean {
		return responseFrame{}, errors.New(`"ok" is not a boolean`)
	}
	if okValue {
		value, hasValue := object["value"]
		if !hasValue {
			return responseFrame{}, errors.New(`the success response has no "value"`)
		}
		if err := assertOnlyKeys(object, "ok", "value"); err != nil {
			return responseFrame{}, err
		}
		return responseFrame{ok: true, value: value}, nil
	}
	message, present := object["error"]
	text, isString := message.(string)
	if !present || !isString {
		return responseFrame{}, errors.New(`"error" is not a string`)
	}
	if err := assertOnlyKeys(object, "ok", "error", "name", "code"); err != nil {
		return responseFrame{}, err
	}
	response := responseFrame{error: text}
	if name, present := object["name"]; present {
		response.name, isString = name.(string)
		if !isString {
			return responseFrame{}, errors.New(`"name" is not a string`)
		}
	}
	if code, present := object["code"]; present {
		response.code, isString = code.(string)
		if !isString {
			return responseFrame{}, errors.New(`"code" is not a string`)
		}
	}
	return response, nil
}

// assertOnlyKeys rejects an undeclared member (DSH's `.strict()` objects).
func assertOnlyKeys(object map[string]any, declared ...string) error {
	for key := range object {
		known := false
		for _, name := range declared {
			if key == name {
				known = true
				break
			}
		}
		if !known {
			return fmt.Errorf("unrecognized key %q", key)
		}
	}
	return nil
}

// operationFailure rebuilds one worker operation failure on the host (DSH
// `operationFailure`): a StagehandError keeps its code; any other failure,
// including an unknown name or code, becomes STAGEHAND_OPERATION_FAILED.
func operationFailure(response responseFrame) error {
	if response.name == ErrorName && IsStagehandErrorCode(response.code) {
		return NewStagehandError(response.error, response.code, nil)
	}
	return NewStagehandError(response.error, CodeOperationFailed, nil)
}

// workerFailure builds one protocol or transport failure (DSH
// `workerFailure`).
func workerFailure(message string, cause error) error {
	return NewStagehandError(message, CodeWorkerFailed, cause)
}

// requestFrame is one validated request (DSH `requestSchema`).
type requestFrame struct {
	method string
	args   any
	reply  *Port
}

// parseRequest validates one untrusted request envelope. DSH's schema is
// strict, so a non-string method, a missing member, or an undeclared member
// fails before any operation runs.
func parseRequest(raw any) (requestFrame, error) {
	object, ok := raw.(map[string]any)
	if !ok {
		return requestFrame{}, errors.New("the request is not an object")
	}
	method, present := object["method"]
	text, isString := method.(string)
	if !present || !isString {
		return requestFrame{}, errors.New(`"method" is not a string`)
	}
	args, hasArgs := object["args"]
	if !hasArgs {
		return requestFrame{}, errors.New(`the request has no "args" member`)
	}
	reply, present := object["reply"]
	port, isPort := reply.(*Port)
	if !present || !isPort {
		return requestFrame{}, errors.New(`"reply" is not a reply channel`)
	}
	if err := assertOnlyKeys(object, "method", "args", "reply"); err != nil {
		return requestFrame{}, err
	}
	return requestFrame{method: text, args: args, reply: port}, nil
}

// Answer validates and answers one request without leaving rejected callbacks
// unobserved (DSH `answer`). A rejected StagehandError sends its name and code
// beside the message; the reply channel is always released.
func Answer(raw any, execute func(method string, args any) (any, error)) error {
	frame, err := parseRequest(raw)
	if err != nil {
		return err
	}
	defer frame.reply.Close()
	value, err := execute(frame.method, frame.args)
	if err != nil {
		var stagehand *StagehandError
		if errors.As(err, &stagehand) {
			return frame.reply.Send(map[string]any{
				"ok": false, "error": err.Error(), "name": stagehand.Name, "code": stagehand.Code,
			})
		}
		return frame.reply.Send(map[string]any{"ok": false, "error": err.Error()})
	}
	return frame.reply.Send(map[string]any{"ok": true, "value": value})
}

// waitError is DSH `signal.throwIfAborted()`.
func waitError(c context.Context) error {
	if c == nil {
		return nil
	}
	if cause := context.Cause(c); cause != nil {
		return cause
	}
	return nil
}
