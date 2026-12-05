// A DOM-level UI driver for the shell's own window, used to test the shipped
// frontend without touching it.
//
// The shell owns the window, so it can run a script in the page
// (`WebviewWindow.ExecJS`) and the page reports back over the shell's own
// origin. That makes the DSH frontend scriptable by role and text —
// `button:has-text("插件")`, `[role="switch"]` — which is what a runner needs:
// element coordinates in a WebKit window are not stable, the document is.
//
// Off by default: without ZEOKEEL_UI_E2E the shell installs nothing.
package main

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"
)

// EnvUIE2E enables the in-window automation endpoint.
const EnvUIE2E = "ZEOKEEL_UI_E2E"

// UIE2EPath receives one automation request: `{js} -> {value|error}`.
const UIE2EPath = "/zeokeel-ui-e2e"

// UIE2EResultPath receives the page's answer: `{value|error}`.
const UIE2EResultPath = "/zeokeel-ui-e2e/result"

// UIE2EPollPath returns the answer of one submitted request, or an empty body
// while it is still running.
const UIE2EPollPath = "/zeokeel-ui-e2e/poll"

// UIE2EEnabled reports whether this launch installed the automation endpoint.
func UIE2EEnabled() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(EnvUIE2E))) {
	case "", "0", "off", "false", "no":
		return false
	}
	return true
}

type uiE2ERequest struct {
	JS string `json:"js"`
}

type uiE2EResponse struct {
	Value json.RawMessage `json:"value,omitempty"`
	Error string          `json:"error,omitempty"`
}

// uiE2EScript is the page half: it evaluates the caller's expression and posts
// the JSON-encoded result (or the thrown message) back to the shell, so the
// request itself can answer immediately and the runner polls for the outcome.
func uiE2EScript(requestID, expression string) string {
	encoded, _ := json.Marshal(expression)
	id, _ := json.Marshal(requestID)
	return `(function(){
  const report = (payload) => fetch("` + UIE2EResultPath + `?id=" + encodeURIComponent(` + string(id) + `), {
    method: "POST", credentials: "same-origin", headers: {"Content-Type": "application/json"},
    body: JSON.stringify(payload),
  }).catch(() => {});
  try {
    const value = eval(` + string(encoded) + `);
    Promise.resolve(value).then(
      (resolved) => { let data = null; try { data = JSON.stringify(resolved === undefined ? null : resolved) } catch (e) { data = "null" } report({ value: data }) },
      (failure) => report({ error: String((failure && failure.message) || failure) }));
  } catch (failure) {
    report({ error: String((failure && failure.message) || failure) });
  }
})()`
}

// serveUIE2E runs one expression in the window; the answer arrives later on
// UIE2EResultPath, keyed by the request id the shell handed out.
func (s *Shell) serveUIE2E(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if s.e2e == nil {
		w.WriteHeader(http.StatusNotFound)
		_ = json.NewEncoder(w).Encode(uiE2EResponse{Error: "ZeoKeel: UI automation is disabled"})
		return
	}
	var request uiE2ERequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&request); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(uiE2EResponse{Error: "ZeoKeel: malformed automation request"})
		return
	}
	id, err := s.e2e.Submit(request.JS)
	if err != nil {
		w.WriteHeader(http.StatusServiceUnavailable)
		_ = json.NewEncoder(w).Encode(uiE2EResponse{Error: err.Error()})
		return
	}
	if wait, _ := time.ParseDuration(r.URL.Query().Get("wait")); wait > 0 {
		answer, err := s.e2e.Await(id, wait)
		if err != nil {
			s.e2e.Drop(id)
			w.WriteHeader(http.StatusGatewayTimeout)
			_ = json.NewEncoder(w).Encode(uiE2EResponse{Error: err.Error()})
			return
		}
		_ = json.NewEncoder(w).Encode(answer)
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]string{"id": id})
}

// serveUIE2EPoll answers one pending request's result: the JSON answer when the
// page has reported, `202` while it is still running, `404` for an unknown id.
func (s *Shell) serveUIE2EPoll(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	if s.e2e == nil {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	id := r.URL.Query().Get("id")
	response, ok := s.e2e.Take(id)
	if !ok {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	_ = json.NewEncoder(w).Encode(response)
}

// serveUIE2EResult stores one page answer for the waiting request.
func (s *Shell) serveUIE2EResult(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if s.e2e == nil || r.Method != http.MethodPost {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	var response uiE2EResponse
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&response); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	s.e2e.Deliver(r.URL.Query().Get("id"), response)
	w.WriteHeader(http.StatusNoContent)
}

// uiE2EBridge holds the requests waiting for their page answers.
type uiE2EBridge struct {
	// exec runs one script in the window.
	exec func(script string)

	mu       sync.Mutex
	pending  map[string]chan uiE2EResponse
	sequence int
}

// newUIE2EBridge wires the bridge to a window executor.
func newUIE2EBridge(exec func(script string)) *uiE2EBridge {
	return &uiE2EBridge{exec: exec, pending: map[string]chan uiE2EResponse{}}
}

// Submit runs one expression and returns the id its answer will carry, or an
// error when the page is not ready to accept it.
func (b *uiE2EBridge) Submit(expression string) (string, error) {
	if b == nil || b.exec == nil {
		return "", errors.New("ZeoKeel: UI automation needs a live window")
	}
	suffix := make([]byte, 8)
	if _, err := rand.Read(suffix); err != nil {
		return "", err
	}
	id := hex.EncodeToString(suffix)
	answer := make(chan uiE2EResponse, 1)
	b.mu.Lock()
	b.pending[id] = answer
	b.sequence++
	b.mu.Unlock()
	b.exec(uiE2EScript(id, expression))
	return id, nil
}

// Await blocks for the answer of one request.
func (b *uiE2EBridge) Await(id string, timeout time.Duration) (uiE2EResponse, error) {
	b.mu.Lock()
	answer, ok := b.pending[id]
	b.mu.Unlock()
	if !ok {
		return uiE2EResponse{}, errors.New("ZeoKeel: unknown automation request")
	}
	select {
	case response := <-answer:
		b.mu.Lock()
		delete(b.pending, id)
		b.mu.Unlock()
		return response, nil
	case <-time.After(timeout):
		b.mu.Lock()
		delete(b.pending, id)
		b.mu.Unlock()
		return uiE2EResponse{}, errors.New("ZeoKeel: the page did not answer in time")
	}
}

// Deliver hands one page answer to its waiting request.
func (b *uiE2EBridge) Deliver(id string, response uiE2EResponse) {
	if b == nil {
		return
	}
	b.mu.Lock()
	answer, ok := b.pending[id]
	b.mu.Unlock()
	if !ok {
		return
	}
	select {
	case answer <- response:
	default:
	}
}

// Take returns one request's answer when the page has reported it.
func (b *uiE2EBridge) Take(id string) (uiE2EResponse, bool) {
	b.mu.Lock()
	answer, known := b.pending[id]
	b.mu.Unlock()
	if !known {
		return uiE2EResponse{}, false
	}
	select {
	case response := <-answer:
		b.Drop(id)
		return response, true
	default:
		return uiE2EResponse{}, false
	}
}

// Drop forgets one request (the runner gave up).
func (b *uiE2EBridge) Drop(id string) {
	b.mu.Lock()
	delete(b.pending, id)
	b.mu.Unlock()
}
