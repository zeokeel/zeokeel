// Shared test helpers: DSH tests/translator.spec.ts `fixture` (a loopback
// provider plus a directly mounted translator) and assertion helpers.

package translator

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"
)

// wireRequest is one recorded loopback request.
type wireRequest struct {
	url     *url.URL
	method  string
	headers http.Header
	body    string
}

type wireLog struct {
	mu       sync.Mutex
	requests []wireRequest
}

func (l *wireLog) add(request wireRequest) {
	l.mu.Lock()
	l.requests = append(l.requests, request)
	l.mu.Unlock()
}

func (l *wireLog) all() []wireRequest {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]wireRequest{}, l.requests...)
}

type reply func(w http.ResponseWriter, r *http.Request, body string)

// loopback starts a provider server; handlers that hold a response open are
// released when the test closes every client connection.
func loopback(t *testing.T, handler reply) (*httptest.Server, *wireLog) {
	t.Helper()
	log := &wireLog{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		bytes, _ := io.ReadAll(r.Body)
		log.add(wireRequest{url: r.URL, method: r.Method, headers: r.Header.Clone(), body: string(bytes)})
		handler(w, r, string(bytes))
	}))
	t.Cleanup(func() {
		server.CloseClientConnections()
		server.Close()
	})
	return server, log
}

type anonymousFixture struct {
	root       cordis.Context
	fiber      *cordis.Fiber
	config     Config
	requests   *wireLog
	translator *Translator
}

// fixture mounts the translator against a loopback provider (DSH `fixture`).
func fixture(t *testing.T, handler reply, overrides map[string]any) anonymousFixture {
	t.Helper()
	server, log := loopback(t, handler)
	raw := map[string]any{
		"googleEndpoint": server.URL + "/google?client=legacy&q=stale&sl=fr&tl=ja&dt=x&fixture=retained",
		"bingEndpoint":   server.URL + "/bing?from=fr",
	}
	for key, value := range overrides {
		raw[key] = value
	}
	config, err := ResolveConfig(raw)
	if err != nil {
		t.Fatal(err)
	}
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	validated, err := ConfigSchema.Validate(raw)
	if err != nil {
		t.Fatal(err)
	}
	fiber, err := root.Plugin(&Plugin{}, validated)
	if err != nil {
		t.Fatal(err)
	}
	root.WhenIdle()
	translator, ok := cordis.Get(root, Key)
	if !ok {
		t.Fatal("translator service was not provided")
	}
	return anonymousFixture{root: root, fiber: fiber, config: config, requests: log, translator: translator}
}

func writeJSON(w http.ResponseWriter, payload string) {
	w.Header().Set("content-type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = io.WriteString(w, payload)
}

// holdOpen writes a partial body and keeps the response unfinished until
// the client goes away.
func holdOpen(entered chan<- struct{}) reply {
	return func(w http.ResponseWriter, r *http.Request, _ string) {
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "[")
		w.(http.Flusher).Flush()
		if entered != nil {
			select {
			case entered <- struct{}{}:
			default:
			}
		}
		<-r.Context().Done()
	}
}

func mustResolve(t *testing.T, translator *Translator, request TranslationRequest) TranslationSpec {
	t.Helper()
	spec, err := translator.Resolve(request)
	if err != nil {
		t.Fatal(err)
	}
	return spec
}

func mustTranslate(t *testing.T, translator *Translator, spec TranslationSpec) string {
	t.Helper()
	text, err := translator.Translate(spec, nil)
	if err != nil {
		t.Fatal(err)
	}
	return text
}

// expectCode asserts a TranslationError with code (and message when non-empty).
func expectCode(t *testing.T, err error, code, message string) {
	t.Helper()
	translation, ok := AsTranslationError(err)
	if !ok {
		t.Fatalf("expected TranslationError %s, got %v", code, err)
	}
	if translation.Code != code || (message != "" && translation.Message != message) {
		t.Fatalf("expected %s %q, got %s %q", code, message, translation.Code, translation.Message)
	}
}

func abortedContext(reason error) context.Context {
	ctx, cancel := context.WithCancelCause(context.Background())
	cancel(reason)
	return ctx
}

func expectSame(t *testing.T, err, want error) {
	t.Helper()
	if err != want {
		t.Fatalf("expected %v, got %v", want, err)
	}
}
