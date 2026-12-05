// Port of DSH packages/experimental/speech-to-text-sensevoice/tests/model-sources.spec.ts:
// source races are controlled by response barriers and share preparation
// cancellation.

package speechtotextsensevoice

import (
	"context"
	"errors"
	"io"
	"net/http"
	"reflect"
	"sync"
	"testing"
	"time"

	speechtotext "github.com/zeokeel/zeokeel/packages/experimental/speech-to-text"
)

var probeOrigins = []string{"https://huggingface.co", "https://hf-mirror.com"}

const probePath = "/owner/model/resolve/pinned/model.onnx"

func downloadFailure(resource, source, reason, code string, status *int) speechtotext.SpeechDownloadFailure {
	return speechtotext.SpeechDownloadFailure{Resource: resource, Source: source, Reason: reason, Code: code, Status: status}
}

// pendingFetch is one controllable request.
type pendingFetch struct {
	request *http.Request
	settle  chan fetchResult
}

type fetchResult struct {
	response *http.Response
	err      error
}

// stubFetch replaces fetch for the test.
func stubFetch(t *testing.T, implementation func(*http.Request) (*http.Response, error)) {
	previous := fetch
	fetch = implementation
	t.Cleanup(func() { fetch = previous })
}

type raceFixture struct {
	mu       sync.Mutex
	requests map[string]*pendingFetch
	cancel   context.CancelCauseFunc
	signal   context.Context
	result   chan raceOutcome
}

type raceOutcome struct {
	urls []string
	err  error
}

func race(t *testing.T) *raceFixture {
	r := &raceFixture{requests: map[string]*pendingFetch{}, result: make(chan raceOutcome, 1)}
	stubFetch(t, func(request *http.Request) (*http.Response, error) {
		pending := &pendingFetch{request: request, settle: make(chan fetchResult, 1)}
		r.mu.Lock()
		r.requests[request.URL.String()] = pending
		r.mu.Unlock()
		select {
		case result := <-pending.settle:
			return result.response, result.err
		case <-request.Context().Done():
			return nil, context.Cause(request.Context())
		}
	})
	r.signal, r.cancel = context.WithCancelCause(context.Background())
	go func() {
		urls, err := OrderModelSources(probeOrigins[0]+probePath, probeOrigins, 50, r.signal)
		r.result <- raceOutcome{urls, err}
	}()
	t.Cleanup(func() { r.cancel(errors.New("teardown")) })
	return r
}

func (r *raceFixture) request(t *testing.T, origin string) *pendingFetch {
	t.Helper()
	var pending *pendingFetch
	eventually(t, func() bool {
		r.mu.Lock()
		defer r.mu.Unlock()
		pending = r.requests[origin+probePath]
		return pending != nil
	})
	return pending
}

func (r *raceFixture) wait(t *testing.T) raceOutcome {
	t.Helper()
	select {
	case outcome := <-r.result:
		return outcome
	case <-time.After(5 * time.Second):
		t.Fatal("ordering did not settle")
		return raceOutcome{}
	}
}

type trackedBody struct {
	io.Reader
	closed chan struct{}
}

func (b *trackedBody) Close() error {
	select {
	case <-b.closed:
	default:
		close(b.closed)
	}
	return nil
}

func respond(status int) *http.Response {
	return &http.Response{StatusCode: status, Body: http.NoBody, Header: http.Header{}}
}

func TestPrefersEachOriginAfterItsFirstSuccessfulResponseAndJoinsTheOtherRequest(t *testing.T) {
	for _, winner := range probeOrigins {
		t.Run(winner, func(t *testing.T) {
			r := race(t)
			request := r.request(t, winner)
			other := r.request(t, otherOrigin(winner))
			if request.request.Method != http.MethodHead {
				t.Fatalf("method %s", request.request.Method)
			}
			request.settle <- fetchResult{response: respond(200)}
			outcome := r.wait(t)
			if outcome.err != nil || !reflect.DeepEqual(outcome.urls, []string{winner + probePath, otherOrigin(winner) + probePath}) {
				t.Fatalf("outcome %+v", outcome)
			}
			if request.request.Context().Err() == nil || other.request.Context().Err() == nil {
				t.Fatal("probes not aborted")
			}
		})
	}
}

func otherOrigin(origin string) string {
	if origin == probeOrigins[0] {
		return probeOrigins[1]
	}
	return probeOrigins[0]
}

func TestIgnoresAFasterHTTPErrorAndReleasesAnyReturnedBodies(t *testing.T) {
	r := race(t)
	body := &trackedBody{Reader: http.NoBody, closed: make(chan struct{})}
	r.request(t, probeOrigins[0]).settle <- fetchResult{response: &http.Response{StatusCode: 503, Body: body}}
	r.request(t, probeOrigins[1]).settle <- fetchResult{response: respond(200)}
	outcome := r.wait(t)
	if !reflect.DeepEqual(outcome.urls, []string{probeOrigins[1] + probePath, probeOrigins[0] + probePath}) {
		t.Fatalf("outcome %+v", outcome)
	}
	select {
	case <-body.closed:
	default:
		t.Fatal("body not released")
	}
}

func TestPreservesConfiguredOrderIfEveryProbeFails(t *testing.T) {
	r := race(t)
	r.request(t, probeOrigins[0]).settle <- fetchResult{err: errors.New("offline")}
	r.request(t, probeOrigins[1]).settle <- fetchResult{response: respond(405)}
	outcome := r.wait(t)
	if !reflect.DeepEqual(outcome.urls, []string{probeOrigins[0] + probePath, probeOrigins[1] + probePath}) {
		t.Fatalf("outcome %+v", outcome)
	}
}

func TestBoundsProbesWithoutCancellingTheFollowingDownload(t *testing.T) {
	r := race(t)
	first, second := r.request(t, probeOrigins[0]), r.request(t, probeOrigins[1])
	outcome := r.wait(t)
	if !reflect.DeepEqual(outcome.urls, []string{probeOrigins[0] + probePath, probeOrigins[1] + probePath}) {
		t.Fatalf("outcome %+v", outcome)
	}
	if first.request.Context().Err() == nil || second.request.Context().Err() == nil || r.signal.Err() != nil {
		t.Fatal("probe deadline did not stay local")
	}
}

func TestRejectsPreparationCancellationAfterJoiningBothProbes(t *testing.T) {
	r := race(t)
	first, second := r.request(t, probeOrigins[0]), r.request(t, probeOrigins[1])
	reason := errors.New("cancelled")
	r.cancel(reason)
	outcome := r.wait(t)
	if outcome.err != reason {
		t.Fatalf("outcome %+v", outcome)
	}
	if first.request.Context().Err() == nil || second.request.Context().Err() == nil {
		t.Fatal("probes not aborted")
	}
}

func TestUsesASingleDeduplicatedOriginWithoutProbingAndRejectsAlreadyCancelledPreparation(t *testing.T) {
	called := false
	stubFetch(t, func(*http.Request) (*http.Response, error) { called = true; return respond(200), nil })
	urls, err := OrderModelSources(probeOrigins[0]+probePath, []string{"https://private.example", "https://private.example/"}, 50, context.Background())
	if err != nil || !reflect.DeepEqual(urls, []string{"https://private.example" + probePath}) {
		t.Fatalf("urls %v %v", urls, err)
	}
	cancelled, cancel := context.WithCancelCause(context.Background())
	cancel(errors.New("cancelled"))
	_, err = OrderModelSources(probeOrigins[0]+probePath, probeOrigins, 50, cancelled)
	expectError(t, err, "cancelled")
	if called {
		t.Fatal("probed")
	}
}
