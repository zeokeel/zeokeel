// DSH vendor/http has no spec; these cover the ported surface.

package http

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	nethttp "net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	cordis "github.com/zeokeel/zeokeel-kernel"
)

func mount(t *testing.T, config map[string]any) (cordis.Context, *Http) {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	var value cordis.Value
	if config != nil {
		value = config
	}
	fiber, err := root.Plugin(Plugin{}, value)
	if err == nil {
		err = fiber.Error()
	}
	if err != nil {
		t.Fatal(err)
	}
	service, ok := cordis.Get(root, Key)
	if !ok {
		t.Fatal("ctx.http missing")
	}
	return root, service
}

func echoServer(t *testing.T) *httptest.Server {
	server := httptest.NewServer(nethttp.HandlerFunc(func(w nethttp.ResponseWriter, r *nethttp.Request) {
		switch r.URL.Path {
		case "/json":
			body, _ := io.ReadAll(r.Body)
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"method": r.Method, "query": r.URL.RawQuery, "body": string(body),
				"type": r.Header.Get("Content-Type"), "x": r.Header.Get("X-Test"),
			})
		case "/text":
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte("hello"))
		case "/slow":
			select {
			case <-time.After(2 * time.Second):
			case <-r.Context().Done():
			}
		case "/missing":
			w.WriteHeader(404)
		case "/ws":
			conn, err := websocket.Accept(w, r, nil)
			if err != nil {
				return
			}
			kind, data, err := conn.Read(r.Context())
			if err == nil {
				_ = conn.Write(r.Context(), kind, data)
			}
			_ = conn.Close(websocket.StatusNormalClosure, "")
		default:
			w.WriteHeader(204)
		}
	}))
	t.Cleanup(server.Close)
	return server
}

func TestGetAndPostJSON(t *testing.T) {
	_, h := mount(t, nil)
	server := echoServer(t)
	got, err := h.Get(server.URL+"/json", &RequestConfig{Config: Config{Intercept: Intercept{Headers: map[string]string{"x-test": "1"}}}})
	if err != nil {
		t.Fatal(err)
	}
	object := got.(map[string]any)
	if object["method"] != "GET" || object["x"] != "1" {
		t.Fatal(object)
	}
	got, err = h.Post(server.URL+"/json", map[string]any{"a": "<b>"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	object = got.(map[string]any)
	if object["method"] != "POST" || object["body"] != `{"a":"<b>"}` || object["type"] != "application/json" {
		t.Fatal(object)
	}
}

func TestParamsAndBaseURL(t *testing.T) {
	_, h := mount(t, nil)
	server := echoServer(t)
	extended := h.Extend(Config{Intercept: Intercept{BaseURL: server.URL + "/"}})
	got, err := extended.Get("json?z=0", &RequestConfig{Params: map[string]any{"b": 2, "a": "x y", "n": nil}})
	if err != nil {
		t.Fatal(err)
	}
	if query := got.(map[string]any)["query"]; query != "z=0&a=x+y&b=2" {
		t.Fatal(query)
	}
	if _, err := h.Get("relative", nil); err == nil || err.Error() != "Invalid URL: relative" {
		t.Fatal(err)
	}
	text, err := extended.Get("text", nil)
	if err != nil || text != "hello" {
		t.Fatal(text, err)
	}
}

func TestInterceptConfig(t *testing.T) {
	root, h := mount(t, nil)
	server := echoServer(t)
	scoped := h.For(root.Intercept(ServiceName, map[string]any{"baseUrl": server.URL}))
	if _, err := scoped.Get("/text", nil); err != nil {
		t.Fatal(err)
	}
}

func TestTimeoutAndStatusError(t *testing.T) {
	_, h := mount(t, map[string]any{"timeout": 50})
	server := echoServer(t)
	_, err := h.Get(server.URL+"/slow", nil)
	var httpError *HttpError
	if !errors.As(err, &httpError) || httpError.Code != "TIMEOUT" || httpError.Message != "request timeout" {
		t.Fatal(err)
	}
	_, err = h.Get(server.URL+"/missing", nil)
	if !errors.As(err, &httpError) || httpError.Code != "STATUS_ERROR" || httpError.Message != "Not Found" || httpError.Response.StatusCode != 404 {
		t.Fatal(err)
	}
	response, err := h.Request(server.URL+"/missing", nil)
	if err != nil || response.StatusCode != 404 {
		t.Fatal(response, err)
	}
	_ = response.Body.Close()
	_, err = h.Get("http://127.0.0.1:1/", nil)
	if !IsError(err) || !strings.HasPrefix(err.Error(), "fetch http://127.0.0.1:1/ failed") || errors.Unwrap(err) == nil {
		t.Fatal(err)
	}
}

func TestDataAndFileURLs(t *testing.T) {
	_, h := mount(t, nil)
	response, err := h.Request("data:text/plain;base64,aGVsbG8=", nil)
	if err != nil || response.Header.Get("Content-Type") != "text/plain" {
		t.Fatal(response, err)
	}
	data, _ := io.ReadAll(response.Body)
	if string(data) != "hello" {
		t.Fatal(string(data))
	}
	response, _ = h.Request("data:,a%20b", nil)
	data, _ = io.ReadAll(response.Body)
	if string(data) != "a b" {
		t.Fatal(string(data))
	}
	response, _ = h.RequestMethod("POST", "data:,x", nil)
	if response.StatusCode != 405 || response.Status != "Method Not Allowed" {
		t.Fatal(response.StatusCode)
	}

	file := filepath.Join(t.TempDir(), "a.txt")
	_ = os.WriteFile(file, []byte("file body"), 0o644)
	fileURL := (&url.URL{Scheme: "file", Path: filepath.ToSlash(file)}).String()
	if !strings.HasPrefix(filepath.ToSlash(file), "/") {
		fileURL = "file:///" + filepath.ToSlash(file)
	}
	response, err = h.Request(fileURL, nil)
	if err != nil || response.StatusCode != 200 {
		t.Fatal(response, err)
	}
	data, _ = io.ReadAll(response.Body)
	if string(data) != "file body" {
		t.Fatal(string(data))
	}
	response, _ = h.RequestMethod("POST", fileURL, nil)
	if response.StatusCode != 405 {
		t.Fatal(response.StatusCode)
	}
	// DSH helpers pass lowercase `get`, which the built-in handlers refuse.
	if _, err := h.Get(fileURL, nil); !IsError(err) {
		t.Fatal(err)
	}
}

func TestFetchWaterfallInterception(t *testing.T) {
	root, h := mount(t, nil)
	if _, err := root.OnWaterfallAsync(EventFetch, func(_ context.Context, args []cordis.Value, next *cordis.AsyncWaterfallNext) cordis.Value {
		if args[0].(*url.URL).Host != "intercepted.test" {
			return next.Next()
		}
		return plainResponse(200, "OK", []byte(`{"ok":true}`), nethttp.Header{"Content-Type": {"application/json"}})
	}); err != nil {
		t.Fatal(err)
	}
	got, err := h.Get("http://intercepted.test/", nil)
	if err != nil || got.(map[string]any)["ok"] != true {
		t.Fatal(got, err)
	}
}

func TestResponseTypeDecoders(t *testing.T) {
	_, h := mount(t, nil)
	server := echoServer(t)
	got, err := h.Get(server.URL+"/text", &RequestConfig{ResponseType: "arraybuffer"})
	if err != nil || string(got.([]byte)) != "hello" {
		t.Fatal(got, err)
	}
	headers, err := h.Head(server.URL+"/text", nil)
	if err != nil || headers.(nethttp.Header).Get("Content-Type") != "text/plain" {
		t.Fatal(headers, err)
	}
	got, err = h.Get(server.URL+"/text", &RequestConfig{ResponseType: Decoder(func(r *nethttp.Response) (any, error) {
		_ = r.Body.Close()
		return r.StatusCode, nil
	})})
	if err != nil || got != 200 {
		t.Fatal(got, err)
	}
	if _, err := h.Get(server.URL+"/text", &RequestConfig{ResponseType: "nope"}); err == nil || err.Error() != "Unknown responseType: nope" {
		t.Fatal(err)
	}
}

func TestWebSocketEcho(t *testing.T) {
	root, h := mount(t, nil)
	server := echoServer(t)
	socket, err := h.WS(context.Background(), server.URL+"/ws", nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := socket.Write(ctx, websocket.MessageText, []byte("ping")); err != nil {
		t.Fatal(err)
	}
	_, data, err := socket.Read(ctx)
	if err != nil || string(data) != "ping" {
		t.Fatal(string(data), err)
	}
	_ = socket.Close(websocket.StatusNormalClosure, "")
	_ = root
}
