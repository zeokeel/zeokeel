// Port of DSH vendor/http/src/index.ts.
//
// The `http` client service. Requests resolve their URL against the
// configured base, run through the `http/fetch` async waterfall (whose
// built-in listeners answer `file:` and `data:` URLs) and end in a net/http
// round trip. Request timers belong to the calling fiber.

package http

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"mime"
	"mime/multipart"
	nethttp "net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
	cordis "github.com/zeokeel/zeokeel-kernel"

	fetchfile "github.com/zeokeel/zeokeel/third_party/fetch-file"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// ServiceName is the Cordis service name (`ctx.http`).
const ServiceName = "http"

// Key is the `http` service.
var Key = cordis.NewServiceKey[*Http](ServiceName)

// Event names, verbatim.
const (
	// EventFetch is the async waterfall around one request: args
	// (*url.URL, *RequestInit, *RequestConfig); a listener returns a
	// *net/http.Response, an error, or next.Next().
	EventFetch = "http/fetch"
	// EventWebSocket is the async waterfall around one WebSocket connection:
	// args (*url.URL, *WebSocketInit, *RequestConfig); a listener returns a
	// *WebSocket, an error, or next.Next().
	EventWebSocket = "http/websocket"
)

// ErrorCode is an HttpError code: `TIMEOUT` or `STATUS_ERROR`.
type ErrorCode = string

// HttpError is the service's error (`Http.Error`).
type HttpError struct {
	Message string
	// Code is "TIMEOUT", "STATUS_ERROR", or "" (fetch failure).
	Code ErrorCode
	// Response is the rejected response of a STATUS_ERROR.
	Response *nethttp.Response
	// Cause is the underlying fetch failure.
	Cause error
}

func (e *HttpError) Error() string { return e.Message }

// Unwrap exposes the cause.
func (e *HttpError) Unwrap() error { return e.Cause }

// NewHttpError builds an HttpError.
func NewHttpError(message string, code ErrorCode, response *nethttp.Response) *HttpError {
	return &HttpError{Message: message, Code: code, Response: response}
}

// IsError reports whether err is (or wraps) an HttpError (`Http.Error.is`).
func IsError(err error) bool {
	var target *HttpError
	return errors.As(err, &target)
}

// Intercept is the per-context request configuration (`Http.Intercept`).
type Intercept struct {
	BaseURL string            `json:"baseUrl,omitempty"`
	Headers map[string]string `json:"headers,omitempty"`
	// Timeout in milliseconds; 0 means none.
	Timeout    float64 `json:"timeout,omitempty"`
	ProxyAgent string  `json:"proxyAgent,omitempty"`
}

// Config is the service configuration (`Http.Config`).
type Config struct {
	Intercept
	KeepAlive *bool `json:"keepAlive,omitempty"`
}

// Decoder turns a response into a value (`Http.Decoder`).
type Decoder func(response *nethttp.Response) (any, error)

// RequestConfig is one request's configuration (`Http.RequestConfig`).
type RequestConfig struct {
	Config
	Method string
	// Params are appended to the query in key order; nil values are skipped.
	Params map[string]any
	// Data is the request body: string, url.Values, []byte, io.Reader,
	// *FormData sent as-is, anything else as JSON.
	Data     any
	Redirect string // "follow" (default), "error", "manual"
	Signal   context.Context
	// ResponseType is a registered decoder name or a Decoder.
	ResponseType   any
	ValidateStatus func(status int) bool
}

// RequestInit is the fetch init passed through `http/fetch`.
type RequestInit struct {
	Method     string
	Headers    nethttp.Header
	Body       io.Reader
	Keepalive  *bool
	Redirect   string
	Signal     context.Context
	Dispatcher nethttp.RoundTripper
}

// WebSocketInit is the init passed through `http/websocket`.
type WebSocketInit struct {
	Headers    nethttp.Header
	Dispatcher nethttp.RoundTripper
}

// ProxyFactory builds a dispatcher for a proxy URL.
type ProxyFactory func(proxy *url.URL) nethttp.RoundTripper

// FormData is a multipart form body.
type FormData struct {
	entries []formEntry
}

type formEntry struct {
	name, value, filename string
	data                  []byte
	file                  bool
}

// Append adds a text field.
func (f *FormData) Append(name, value string) {
	f.entries = append(f.entries, formEntry{name: name, value: value})
}

// AppendFile adds a file field.
func (f *FormData) AppendFile(name, filename string, data []byte) {
	f.entries = append(f.entries, formEntry{name: name, filename: filename, data: data, file: true})
}

func (f *FormData) encode() (string, io.Reader, error) {
	var buffer bytes.Buffer
	writer := multipart.NewWriter(&buffer)
	for _, entry := range f.entries {
		if !entry.file {
			if err := writer.WriteField(entry.name, entry.value); err != nil {
				return "", nil, err
			}
			continue
		}
		part, err := writer.CreateFormFile(entry.name, entry.filename)
		if err != nil {
			return "", nil, err
		}
		if _, err := part.Write(entry.data); err != nil {
			return "", nil, err
		}
	}
	if err := writer.Close(); err != nil {
		return "", nil, err
	}
	return writer.FormDataContentType(), &buffer, nil
}

// ConfigSchema is the plugin config schema (static `Http.Config`).
var ConfigSchema = schemastery.Object(
	schemastery.Field("timeout", schemastery.Natural().Role("ms").Description("等待请求的最长时间。")),
	schemastery.Field("keepAlive", schemastery.Boolean().Description("是否保持连接。")),
	schemastery.Field("proxyAgent", schemastery.String().Description("代理服务器地址。")),
)

// InstanceConfigSchema is the instance `Config` schema (with `baseUrl`).
var InstanceConfigSchema = schemastery.Object(
	schemastery.Field("baseUrl", schemastery.String().Description("基础 URL。")),
	schemastery.Field("timeout", schemastery.Natural().Role("ms").Description("等待请求的最长时间。")),
	schemastery.Field("keepAlive", schemastery.Boolean().Description("是否保持连接。")),
	schemastery.Field("proxyAgent", schemastery.String().Description("代理服务器地址。")),
)

// validateStatus is the helpers' default: a 3xx redirect is not an error.
func validateStatus(status int) bool { return status < 400 }

type serviceState struct {
	mu       sync.RWMutex
	decoders map[string]Decoder
	proxies  map[string]ProxyFactory
}

// Http is the `http` service. A value is bound to one Context: For rebinds
// it to a caller's Context (DSH's per-caller service view) and Extend
// derives one with merged configuration.
type Http struct {
	ctx    cordis.Context
	Config Config
	shared *serviceState
}

// NewHttp builds the service on ctx and registers the default decoders, the
// http/https proxy factory and the `file:` / `data:` fetch listeners.
func NewHttp(ctx cordis.Context, config Config) (*Http, error) {
	h := &Http{ctx: ctx, Config: config, shared: &serviceState{decoders: map[string]Decoder{}, proxies: map[string]ProxyFactory{}}}
	decoders := map[string]Decoder{
		"json":        decodeJSON,
		"text":        decodeText,
		"blob":        decodeBytes,
		"arraybuffer": decodeBytes,
		"formdata":    decodeFormData,
		"stream":      func(r *nethttp.Response) (any, error) { return r.Body, nil },
		"headers": func(r *nethttp.Response) (any, error) {
			_ = r.Body.Close()
			return r.Header, nil
		},
	}
	for _, name := range []string{"json", "text", "blob", "arraybuffer", "formdata", "stream", "headers"} {
		if _, err := h.Decoder(name, decoders[name]); err != nil {
			return nil, err
		}
	}
	if _, err := h.Proxy([]string{"http", "https"}, func(proxy *url.URL) nethttp.RoundTripper {
		transport := nethttp.DefaultTransport.(*nethttp.Transport).Clone()
		transport.Proxy = nethttp.ProxyURL(proxy)
		return transport
	}); err != nil {
		return nil, err
	}

	// file: URL
	if _, err := ctx.OnWaterfallAsync(EventFetch, func(_ context.Context, args []cordis.Value, next *cordis.AsyncWaterfallNext) cordis.Value {
		target := args[0].(*url.URL)
		init := args[1].(*RequestInit)
		if target.Scheme != "file" {
			return next.Next()
		}
		if init.Method != "GET" {
			return plainResponse(405, "Method Not Allowed", nil, nil)
		}
		download := true
		response, err := fetchfile.FetchFile(init.Signal, target.String(), fetchfile.Options{
			Download: &download,
			OnError:  func(reason error) { ctx.Logger().Error(reason.Error(), nil) },
		})
		if err != nil {
			return err
		}
		return response
	}); err != nil {
		return nil, err
	}

	// data: URL
	// https://developer.mozilla.org/en-US/docs/Web/URI/Reference/Schemes/data
	if _, err := ctx.OnWaterfallAsync(EventFetch, func(_ context.Context, args []cordis.Value, next *cordis.AsyncWaterfallNext) cordis.Value {
		target := args[0].(*url.URL)
		init := args[1].(*RequestInit)
		// data:[<media-type>][;base64],<data>
		capture := dataURLPattern.FindStringSubmatch(target.String())
		if capture == nil {
			return next.Next()
		}
		if init.Method != "GET" {
			return plainResponse(405, "Method Not Allowed", nil, nil)
		}
		mediaType, data := capture[1], capture[2]
		var body []byte
		if strings.HasSuffix(mediaType, ";base64") {
			mediaType = mediaType[:len(mediaType)-7]
			body = fromBase64(data)
		} else {
			decoded, err := url.PathUnescape(data)
			if err != nil {
				return err
			}
			body = []byte(decoded)
		}
		return plainResponse(200, "OK", body, nethttp.Header{"Content-Type": {mediaType}})
	}); err != nil {
		return nil, err
	}
	return h, nil
}

var dataURLPattern = regexp.MustCompile(`^data:([^,]*),(.*)$`)

// fromBase64 is cosmokit Binary.fromBase64 (atob-like, lenient padding).
func fromBase64(data string) []byte {
	data = strings.TrimRight(data, "=")
	decoded, err := base64.RawStdEncoding.DecodeString(data)
	if err != nil {
		decoded, _ = base64.RawURLEncoding.DecodeString(data)
	}
	return decoded
}

func plainResponse(status int, text string, body []byte, header nethttp.Header) *nethttp.Response {
	if header == nil {
		header = nethttp.Header{}
	}
	var reader io.ReadCloser = nethttp.NoBody
	length := int64(0)
	if body != nil {
		reader = io.NopCloser(bytes.NewReader(body))
		length = int64(len(body))
	}
	return &nethttp.Response{Status: text, StatusCode: status, Proto: "HTTP/1.1", ProtoMajor: 1, ProtoMinor: 1, Header: header, Body: reader, ContentLength: length}
}

// For returns the service bound to a caller's Context: intercepts and
// request effects resolve against that Context.
func (h *Http) For(ctx cordis.Context) *Http {
	return &Http{ctx: ctx, Config: h.Config, shared: h.shared}
}

// Decoder registers a named response decoder for the Context's lifetime.
func (h *Http) Decoder(name string, decoder Decoder) (*cordis.Disposer, error) {
	return h.ctx.EffectLabeled("ctx.http.decoder()", func() cordis.Effect {
		h.shared.mu.Lock()
		h.shared.decoders[name] = decoder
		h.shared.mu.Unlock()
		return cordis.Effect{func() {
			h.shared.mu.Lock()
			delete(h.shared.decoders, name)
			h.shared.mu.Unlock()
		}}
	})
}

// Proxy registers a proxy factory for URL schemes for the Context's lifetime.
func (h *Http) Proxy(names []string, factory ProxyFactory) (*cordis.Disposer, error) {
	return h.ctx.EffectLabeled("ctx.http.proxy()", func() cordis.Effect {
		h.shared.mu.Lock()
		for _, name := range names {
			h.shared.proxies[name] = factory
		}
		h.shared.mu.Unlock()
		return cordis.Effect{func() {
			h.shared.mu.Lock()
			for _, name := range names {
				delete(h.shared.proxies, name)
			}
			h.shared.mu.Unlock()
		}}
	})
}

// MergeConfig is `Http.mergeConfig`: source overrides target; headers merge.
func MergeConfig(target, source Config) Config {
	merged := target
	overlayConfig(&merged, source)
	headers := map[string]string{}
	maps.Copy(headers, target.Headers)
	maps.Copy(headers, source.Headers)
	merged.Headers = headers
	return merged
}

// overlayConfig is a `{...dst, ...src}` spread over the set fields of src.
func overlayConfig(dst *Config, src Config) {
	if src.BaseURL != "" {
		dst.BaseURL = src.BaseURL
	}
	if src.Headers != nil {
		dst.Headers = src.Headers
	}
	if src.Timeout != 0 {
		dst.Timeout = src.Timeout
	}
	if src.ProxyAgent != "" {
		dst.ProxyAgent = src.ProxyAgent
	}
	if src.KeepAlive != nil {
		dst.KeepAlive = src.KeepAlive
	}
}

func overlayRequest(dst *RequestConfig, src *RequestConfig) {
	if src == nil {
		return
	}
	overlayConfig(&dst.Config, src.Config)
	if src.Method != "" {
		dst.Method = src.Method
	}
	if src.Params != nil {
		dst.Params = src.Params
	}
	if src.Data != nil {
		dst.Data = src.Data
	}
	if src.Redirect != "" {
		dst.Redirect = src.Redirect
	}
	if src.Signal != nil {
		dst.Signal = src.Signal
	}
	if src.ResponseType != nil {
		dst.ResponseType = src.ResponseType
	}
	if src.ValidateStatus != nil {
		dst.ValidateStatus = src.ValidateStatus
	}
}

// Extend derives a service with merged configuration.
func (h *Http) Extend(config Config) *Http {
	return &Http{ctx: h.ctx, Config: MergeConfig(h.Config, config), shared: h.shared}
}

// resolveIntercept merges the Context's `http` intercepts.
func (h *Http) resolveIntercept() Config {
	var config Config
	merged := h.ctx.ResolveConfig(ServiceName, nil, nil)
	if merged != nil {
		_ = schemastery.Decode(merged, &config)
	}
	return config
}

// ResolveConfig is `{...this.config, ...intercept, ...init}`.
func (h *Http) ResolveConfig(init *RequestConfig) RequestConfig {
	resolved := RequestConfig{Config: h.Config}
	overlayConfig(&resolved.Config, h.resolveIntercept())
	overlayRequest(&resolved, init)
	return resolved
}

func urlString(raw any) string {
	switch value := raw.(type) {
	case *url.URL:
		return value.String()
	case url.URL:
		return value.String()
	case string:
		return value
	}
	return fmt.Sprint(raw)
}

// ResolveURL resolves raw (string or *url.URL) against config.BaseURL,
// rewrites http(s) to ws(s) for WebSockets and appends Params.
func (h *Http) ResolveURL(raw any, config RequestConfig, isWebSocket bool) (*url.URL, error) {
	text := urlString(raw)
	invalid := fmt.Errorf("Invalid URL: %s", text)
	var resolved *url.URL
	if config.BaseURL != "" {
		base, err := url.Parse(config.BaseURL)
		if err != nil || !base.IsAbs() {
			return nil, invalid
		}
		reference, err := url.Parse(text)
		if err != nil {
			return nil, invalid
		}
		resolved = base.ResolveReference(reference)
	} else {
		parsed, err := url.Parse(text)
		if err != nil || !parsed.IsAbs() {
			return nil, invalid
		}
		resolved = parsed
	}
	if isWebSocket && strings.HasPrefix(resolved.Scheme, "http") {
		resolved.Scheme = "ws" + resolved.Scheme[len("http"):]
	}
	for _, key := range slices.Sorted(maps.Keys(config.Params)) {
		value := config.Params[key]
		if value == nil {
			continue
		}
		pair := url.QueryEscape(key) + "=" + url.QueryEscape(fmt.Sprint(value))
		if resolved.RawQuery == "" {
			resolved.RawQuery = pair
		} else {
			resolved.RawQuery += "&" + pair
		}
	}
	return resolved, nil
}

// encodeRequest returns the implicit content type and the body.
// See https://developer.mozilla.org/en-US/docs/Web/API/Fetch_API/Using_Fetch
func encodeRequest(data any) (string, io.Reader, error) {
	switch value := data.(type) {
	case string:
		return "text/plain;charset=UTF-8", strings.NewReader(value), nil
	case url.Values:
		return "application/x-www-form-urlencoded;charset=UTF-8", strings.NewReader(value.Encode()), nil
	case []byte:
		return "", bytes.NewReader(value), nil
	case *FormData:
		return value.encode()
	case io.Reader:
		return "", value, nil
	case bool, int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64, float32, float64:
		return "text/plain;charset=UTF-8", strings.NewReader(fmt.Sprint(value)), nil
	}
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(data); err != nil {
		return "", nil, err
	}
	return "application/json", bytes.NewReader(bytes.TrimSuffix(buffer.Bytes(), []byte("\n"))), nil
}

func (h *Http) proxyDispatcher(proxyAgent string) (nethttp.RoundTripper, error) {
	proxy, err := url.Parse(proxyAgent)
	if err != nil || !proxy.IsAbs() {
		return nil, fmt.Errorf("Invalid URL: %s", proxyAgent)
	}
	h.shared.mu.RLock()
	factory := h.shared.proxies[proxy.Scheme]
	h.shared.mu.RUnlock()
	if factory == nil {
		return nil, fmt.Errorf("Cannot resolve proxy agent %s", proxy)
	}
	return factory(proxy), nil
}

// fetch methods normalized by the Fetch standard.
var normalizedMethods = []string{"DELETE", "GET", "HEAD", "OPTIONS", "POST", "PUT"}

func normalizeMethod(method string) string {
	upper := strings.ToUpper(method)
	if slices.Contains(normalizedMethods, upper) {
		return upper
	}
	return method
}

// cancelOnClose releases the request context once the body is closed.
type cancelOnClose struct {
	io.ReadCloser
	cancel func()
}

func (b *cancelOnClose) Close() error {
	err := b.ReadCloser.Close()
	b.cancel()
	return err
}

// Request performs a request (DSH `ctx.http(url, config)`).
func (h *Http) Request(raw any, config *RequestConfig) (*nethttp.Response, error) {
	response, _, err := h.invoke("", raw, config)
	return response, err
}

// RequestMethod performs a request with an explicit method
// (DSH `ctx.http(method, url, config)`).
func (h *Http) RequestMethod(method string, raw any, config *RequestConfig) (*nethttp.Response, error) {
	response, _, err := h.invoke(method, raw, config)
	return response, err
}

func (h *Http) invoke(method string, raw any, init *RequestConfig) (*nethttp.Response, RequestConfig, error) {
	config := h.ResolveConfig(init)
	target, err := h.ResolveURL(raw, config, false)
	if err != nil {
		return nil, config, err
	}
	if method == "" {
		method = config.Method
	}
	if method == "" {
		method = "GET"
	}
	parent := config.Signal
	if parent == nil {
		parent = context.Background()
	}
	if parent.Err() != nil {
		return nil, config, context.Cause(parent)
	}
	requestCtx, cancel := context.WithCancelCause(parent)
	released := false
	defer func() {
		if !released {
			cancel(context.Canceled)
		}
	}()

	dispose, err := h.ctx.Effect(func() cordis.Effect {
		var timer *time.Timer
		if config.Timeout > 0 {
			timer = time.AfterFunc(time.Duration(config.Timeout*float64(time.Millisecond)), func() {
				cancel(NewHttpError("request timeout", "TIMEOUT", nil))
			})
		}
		return cordis.Effect{func() {
			if timer != nil {
				timer.Stop()
			}
		}}
	})
	if err != nil {
		return nil, config, err
	}
	stop := context.AfterFunc(requestCtx, dispose.Dispose)
	defer func() {
		stop()
		dispose.Dispose()
	}()

	headers := nethttp.Header{}
	for name, value := range config.Headers {
		headers.Set(name, value)
	}
	requestInit := &RequestInit{
		Method:    method,
		Headers:   headers,
		Keepalive: config.KeepAlive,
		Redirect:  config.Redirect,
		Signal:    requestCtx,
	}
	if config.Data != nil {
		contentType, body, err := encodeRequest(config.Data)
		if err != nil {
			return nil, config, err
		}
		requestInit.Body = body
		if contentType != "" && headers.Get("Content-Type") == "" {
			headers.Set("Content-Type", contentType)
		}
	}
	if config.ProxyAgent != "" {
		dispatcher, err := h.proxyDispatcher(config.ProxyAgent)
		if err != nil {
			return nil, config, err
		}
		requestInit.Dispatcher = dispatcher
	}

	value := h.ctx.WaterfallAsync(requestCtx, EventFetch, []cordis.Value{target, requestInit, &config}, func(ctx context.Context, _ []cordis.Value) cordis.Value {
		h.ctx.LoggerNamed("http:request").Debug(fmt.Sprintf("%s %s", method, target), nil)
		response, err := h.fetch(target, requestInit)
		if err != nil {
			return err
		}
		return response
	})
	var response *nethttp.Response
	switch result := value.(type) {
	case *nethttp.Response:
		response = result
	case error:
		err = result
	default:
		err = fmt.Errorf("http/fetch resolved %T", value)
	}
	if err != nil {
		h.ctx.LoggerNamed("http:request").Debug(fmt.Sprintf("%s %s failed: %v", method, target, err), nil)
		if IsError(err) {
			return nil, config, err
		}
		return nil, config, &HttpError{Message: fmt.Sprintf("fetch %s failed", target), Cause: err}
	}
	h.ctx.LoggerNamed("http:response").Debug(fmt.Sprintf("%s %s %d %s", method, target, response.StatusCode, statusText(response)), nil)
	if response.Body == nil {
		response.Body = nethttp.NoBody
	}
	response.Body = &cancelOnClose{ReadCloser: response.Body, cancel: func() { cancel(context.Canceled) }}
	released = true
	return response, config, nil
}

// fetch is the terminal round trip.
func (h *Http) fetch(target *url.URL, init *RequestInit) (*nethttp.Response, error) {
	request, err := nethttp.NewRequestWithContext(init.Signal, normalizeMethod(init.Method), target.String(), init.Body)
	if err != nil {
		return nil, err
	}
	request.Header = init.Headers.Clone()
	transport := init.Dispatcher
	if transport == nil {
		transport = nethttp.DefaultTransport
	}
	client := &nethttp.Client{Transport: transport}
	switch init.Redirect {
	case "error":
		client.CheckRedirect = func(*nethttp.Request, []*nethttp.Request) error { return errors.New("unexpected redirect") }
	case "manual":
		client.CheckRedirect = func(*nethttp.Request, []*nethttp.Request) error { return nethttp.ErrUseLastResponse }
	}
	response, err := client.Do(request)
	if err != nil {
		if init.Signal.Err() != nil {
			return nil, context.Cause(init.Signal)
		}
		return nil, err
	}
	return response, nil
}

// statusText is the response's reason phrase (`response.statusText`).
func statusText(response *nethttp.Response) string {
	return strings.TrimPrefix(response.Status, strconv.Itoa(response.StatusCode)+" ")
}

// DefaultDecoder decodes by content type: JSON, text, else bytes.
func (h *Http) DefaultDecoder(response *nethttp.Response) (any, error) {
	contentType := response.Header.Get("Content-Type")
	switch {
	case strings.HasPrefix(contentType, "application/json"):
		return decodeJSON(response)
	case strings.HasPrefix(contentType, "text/"):
		return decodeText(response)
	}
	return decodeBytes(response)
}

func (h *Http) decode(response *nethttp.Response, config RequestConfig) (any, error) {
	validate := config.ValidateStatus
	if validate == nil {
		validate = func(int) bool { return true }
	}
	if !validate(response.StatusCode) {
		return nil, NewHttpError(statusText(response), "STATUS_ERROR", response)
	}
	if config.ResponseType == nil {
		return h.DefaultDecoder(response)
	}
	var decoder Decoder
	switch responseType := config.ResponseType.(type) {
	case Decoder:
		decoder = responseType
	case func(*nethttp.Response) (any, error):
		decoder = responseType
	case string:
		h.shared.mu.RLock()
		decoder = h.shared.decoders[responseType]
		h.shared.mu.RUnlock()
		if decoder == nil {
			return nil, fmt.Errorf("Unknown responseType: %s", responseType)
		}
	default:
		return nil, fmt.Errorf("Unknown responseType: %v", config.ResponseType)
	}
	return decoder(response)
}

func (h *Http) helper(method string, raw any, data any, defaults bool, config *RequestConfig) (any, error) {
	request := RequestConfig{Method: method, Data: data}
	if defaults {
		request.ValidateStatus = validateStatus
	}
	overlayRequest(&request, config)
	response, resolved, err := h.invoke("", raw, &request)
	if err != nil {
		return nil, err
	}
	return h.decode(response, resolved)
}

// Get requests with method `get` and decodes the response.
func (h *Http) Get(raw any, config *RequestConfig) (any, error) {
	return h.helper("get", raw, nil, true, config)
}

// Delete requests with method `delete` and decodes the response.
func (h *Http) Delete(raw any, config *RequestConfig) (any, error) {
	return h.helper("delete", raw, nil, true, config)
}

// Patch sends data with method `patch` and decodes the response.
func (h *Http) Patch(raw any, data any, config *RequestConfig) (any, error) {
	return h.helper("patch", raw, data, true, config)
}

// Post sends data with method `post` and decodes the response.
func (h *Http) Post(raw any, data any, config *RequestConfig) (any, error) {
	return h.helper("post", raw, data, true, config)
}

// Put sends data with method `put` and decodes the response.
func (h *Http) Put(raw any, data any, config *RequestConfig) (any, error) {
	return h.helper("put", raw, data, true, config)
}

// Head requests with method `HEAD` and returns the response headers.
func (h *Http) Head(raw any, config *RequestConfig) (any, error) {
	request := RequestConfig{Method: "HEAD", ResponseType: "headers"}
	overlayRequest(&request, config)
	response, resolved, err := h.invoke("", raw, &request)
	if err != nil {
		return nil, err
	}
	return h.decode(response, resolved)
}

// WebSocket is a connection opened by WS; Close also releases its effect.
type WebSocket struct {
	*websocket.Conn
	dispose *cordis.Disposer
}

// Close closes the connection and releases its Context effect.
func (s *WebSocket) Close(code websocket.StatusCode, reason string) error {
	err := s.Conn.Close(code, reason)
	if s.dispose != nil {
		s.dispose.Dispose()
	}
	return err
}

// WS opens a WebSocket through the `http/websocket` waterfall; the
// connection closes with 1000 "context disposed" when the Context unloads.
// signal bounds the handshake (DSH connects asynchronously).
func (h *Http) WS(signal context.Context, raw any, init *Config) (*WebSocket, error) {
	request := RequestConfig{}
	if init != nil {
		request.Config = *init
	}
	config := h.ResolveConfig(&request)
	target, err := h.ResolveURL(raw, config, true)
	if err != nil {
		return nil, err
	}
	headers := nethttp.Header{}
	for name, value := range config.Headers {
		headers.Set(name, value)
	}
	socketInit := &WebSocketInit{Headers: headers}
	if config.ProxyAgent != "" {
		dispatcher, err := h.proxyDispatcher(config.ProxyAgent)
		if err != nil {
			return nil, err
		}
		socketInit.Dispatcher = dispatcher
	}
	if signal == nil {
		signal = context.Background()
	}
	value := h.ctx.WaterfallAsync(signal, EventWebSocket, []cordis.Value{target, socketInit, &config}, func(ctx context.Context, _ []cordis.Value) cordis.Value {
		h.ctx.LoggerNamed("http:ws").Debug(fmt.Sprintf("connect %s", target), nil)
		options := &websocket.DialOptions{HTTPHeader: socketInit.Headers}
		if socketInit.Dispatcher != nil {
			options.HTTPClient = &nethttp.Client{Transport: socketInit.Dispatcher}
		}
		conn, _, err := websocket.Dial(ctx, target.String(), options)
		if err != nil {
			return err
		}
		return &WebSocket{Conn: conn}
	})
	var socket *WebSocket
	switch result := value.(type) {
	case *WebSocket:
		socket = result
	case error:
		return nil, result
	default:
		return nil, fmt.Errorf("http/websocket resolved %T", value)
	}
	dispose, err := h.ctx.EffectLabeled("new WebSocket()", func() cordis.Effect {
		return cordis.Effect{func() { go socket.Conn.Close(websocket.StatusNormalClosure, "context disposed") }}
	})
	if err != nil {
		_ = socket.Conn.CloseNow()
		return nil, err
	}
	socket.dispose = dispose
	return socket, nil
}

func decodeJSON(response *nethttp.Response) (any, error) {
	defer response.Body.Close()
	var value any
	if err := json.NewDecoder(response.Body).Decode(&value); err != nil {
		return nil, err
	}
	return value, nil
}

func decodeText(response *nethttp.Response) (any, error) {
	data, err := readAll(response)
	if err != nil {
		return nil, err
	}
	return string(data), nil
}

func decodeBytes(response *nethttp.Response) (any, error) {
	return readAll(response)
}

func readAll(response *nethttp.Response) ([]byte, error) {
	defer response.Body.Close()
	return io.ReadAll(response.Body)
}

// decodeFormData parses a multipart or urlencoded response into url.Values
// (file parts carry their content as the value).
func decodeFormData(response *nethttp.Response) (any, error) {
	defer response.Body.Close()
	mediaType, params, err := mime.ParseMediaType(response.Header.Get("Content-Type"))
	if err != nil {
		return nil, errors.New("Could not parse content as FormData.")
	}
	switch {
	case mediaType == "application/x-www-form-urlencoded":
		data, err := io.ReadAll(response.Body)
		if err != nil {
			return nil, err
		}
		return url.ParseQuery(string(data))
	case strings.HasPrefix(mediaType, "multipart/"):
		reader := multipart.NewReader(response.Body, params["boundary"])
		values := url.Values{}
		for {
			part, err := reader.NextPart()
			if err == io.EOF {
				return values, nil
			}
			if err != nil {
				return nil, err
			}
			data, err := io.ReadAll(part)
			if err != nil {
				return nil, err
			}
			values.Add(part.FormName(), string(data))
		}
	}
	return nil, errors.New("Could not parse content as FormData.")
}

// Plugin is the Loader row `@deepseek-ai/cordis-plugin-http` (service `http`).
type Plugin struct{}

// Name implements cordis.Plugin.
func (Plugin) Name() string { return ServiceName }

// ConfigSchema implements cordis.PluginConfigSchema.
func (Plugin) ConfigSchema() cordis.ConfigSchema { return ConfigSchema }

// Activate provides `ctx.http`.
func (Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	config, err := schemastery.Parse[Config](ConfigSchema, value)
	if err != nil {
		return err
	}
	service, err := NewHttp(ctx, config)
	if err != nil {
		return err
	}
	_, err = ctx.Provide(Key, service)
	return err
}
