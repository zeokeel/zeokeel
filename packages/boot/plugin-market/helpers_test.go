package pluginmarket

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/packages/api/gateway"
	plugindetail "github.com/zeokeel/zeokeel/packages/util/plugin-detail"
)

// route answers one request: a response, or a transport error.
type route func(*http.Request) (*http.Response, error)

// routes is a RoundTripper answering requests by URL with a fresh response
// each time (DSH `vi.stubGlobal('fetch', …)`); any other URL fails the test,
// or answers 404 when fallback404 is set.
type routes struct {
	t           *testing.T
	mu          sync.Mutex
	table       map[string]route
	called      []string
	fallback404 bool
}

func serve(t *testing.T, table map[string]route) *routes {
	return &routes{t: t, table: table}
}

func (r *routes) RoundTrip(request *http.Request) (*http.Response, error) {
	url := request.URL.String()
	r.mu.Lock()
	r.called = append(r.called, url)
	answer, ok := r.table[url]
	fallback := r.fallback404
	r.mu.Unlock()
	if !ok {
		if fallback {
			answer = respond(404, "missing")
		} else {
			r.t.Errorf("unexpected fetch %s", url)
			return nil, fmt.Errorf("unexpected fetch %s", url)
		}
	}
	response, err := answer(request)
	if response != nil && response.Request == nil {
		response.Request = request
	}
	return response, err
}

func (r *routes) set(table map[string]route) {
	r.mu.Lock()
	r.table = table
	r.mu.Unlock()
}

func (r *routes) calls() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.called...)
}

// respond is a route answering status with body.
func respond(status int, body string) route {
	return func(*http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: status,
			Status:     fmt.Sprintf("%d %s", status, http.StatusText(status)),
			Header:     http.Header{},
			Body:       io.NopCloser(strings.NewReader(body)),
		}, nil
	}
}

// fail is a route failing the request with err.
func fail(err error) route {
	return func(*http.Request) (*http.Response, error) { return nil, err }
}

func ok(body string) route { return respond(200, body) }

// expectDetailFailure checks err is a DetailFailure with reason.
func expectDetailFailure(t *testing.T, err error, reason plugindetail.DetailFailureReason) *plugindetail.DetailFailure {
	t.Helper()
	failure, found := plugindetail.AsDetailFailure(err)
	if !found {
		t.Fatalf("error = %v, want DetailFailure %s", err, reason)
	}
	if failure.Reason != reason {
		t.Fatalf("reason = %s (%s), want %s", failure.Reason, failure.Message, reason)
	}
	return failure
}

var errOffline = errors.New("offline")

// jsonOf is value's JSON as generic data.
func jsonOf(t *testing.T, value any) any {
	t.Helper()
	bytes, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var decoded any
	if err := json.Unmarshal(bytes, &decoded); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	return decoded
}

func parseWant(t *testing.T, want string) any {
	t.Helper()
	var decoded any
	if err := json.Unmarshal([]byte(want), &decoded); err != nil {
		t.Fatalf("want %s: %v", want, err)
	}
	return decoded
}

// subset reports whether got matches want as vitest's toMatchObject does:
// objects match the keys want lists, arrays match element by element.
func subset(got, want any) bool {
	switch w := want.(type) {
	case map[string]any:
		g, isObject := got.(map[string]any)
		if !isObject {
			return false
		}
		for key, value := range w {
			field, present := g[key]
			if !present || !subset(field, value) {
				return false
			}
		}
		return true
	case []any:
		g, isArray := got.([]any)
		if !isArray || len(g) != len(w) {
			return false
		}
		for i := range w {
			if !subset(g[i], w[i]) {
				return false
			}
		}
		return true
	default:
		return reflect.DeepEqual(got, want)
	}
}

// matchJSON is toMatchObject against a JSON literal.
func matchJSON(t *testing.T, got any, want string) {
	t.Helper()
	value := jsonOf(t, got)
	if !subset(value, parseWant(t, want)) {
		encoded, _ := json.Marshal(value)
		t.Fatalf("got %s\nwant match %s", encoded, want)
	}
}

// equalJSON is toEqual against a JSON literal.
func equalJSON(t *testing.T, got any, want string) {
	t.Helper()
	value := jsonOf(t, got)
	if !reflect.DeepEqual(value, parseWant(t, want)) {
		encoded, _ := json.Marshal(value)
		t.Fatalf("got %s\nwant %s", encoded, want)
	}
}

// remoteOf is a Remote failure as DSH `remoteErrorOf` reads it.
func remoteOf(t *testing.T, err error) map[string]any {
	t.Helper()
	if err == nil {
		t.Fatal("resolved")
	}
	remote := gateway.RemoteErrorOf(err)
	if remote == nil {
		t.Fatalf("error %v (%T) is not a RemoteError", err, err)
	}
	details := remote.Details
	if details == nil {
		details = map[string]any{}
	}
	return map[string]any{"code": remote.Code, "message": remote.Message, "details": details}
}

// eventually polls condition until it holds (DSH `vi.waitFor`).
func eventually(t *testing.T, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !condition() {
		if time.Now().After(deadline) {
			t.Fatal("condition never held")
		}
		time.Sleep(time.Millisecond)
	}
}
