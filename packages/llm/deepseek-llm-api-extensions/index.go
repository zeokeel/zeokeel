// Port of DSH packages/llm/deepseek-llm-api-extensions/src/index.ts.
//
// Plugins contribute top-level fields and `x-deepseek-harness-` headers to
// official DeepSeek requests. The adapter prepares and accepts the body
// fields together.

package deepseekllmapiextensions

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"strings"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"

	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
)

// ServiceName is the DSH service name.
const ServiceName = "deepseekLlmApiExtensions"

// Key is the service key of the registry.
var Key = cordis.NewServiceKey[*DeepSeekLlmApiExtensionRegistry](ServiceName)

// AcceptanceFailedMessage is the AggregateError message for several
// acceptance failures.
const AcceptanceFailedMessage = "DeepSeek LLM API extension acceptance failed"

var (
	// headerName: lowercase `x-deepseek-harness-` name of hyphen-separated
	// ASCII letters and digits.
	headerName     = regexp.MustCompile(`^x-deepseek-harness-[0-9a-z]+(?:-[0-9a-z]+)*$`)
	adapterHeaders = map[string]bool{
		"x-deepseek-harness-user-id":    true,
		"x-deepseek-harness-session-id": true,
		"x-deepseek-harness-compact":    true,
	}
	// headerValue: non-empty printable ASCII; spaces and tabs only between
	// visible characters, which HTTP keeps verbatim.
	headerValue = regexp.MustCompile(`^[\x21-\x7e](?:[\t\x20-\x7e]*[\x21-\x7e])?$`)
)

// AggregateError carries several acceptance failures (JS AggregateError).
type AggregateError struct {
	Message string
	Errors  []error
}

func (e *AggregateError) Error() string { return e.Message }

// Unwrap exposes the member failures.
func (e *AggregateError) Unwrap() []error { return e.Errors }

// ErrorName reports the JS error name.
func (*AggregateError) ErrorName() string { return "AggregateError" }

type namedEntry[T any] struct {
	name     string
	provider T
}

// DeepSeekLlmApiExtensionRegistry is the registry of independently owned
// top-level fields and request headers for official DeepSeek requests.
type DeepSeekLlmApiExtensionRegistry struct {
	ctx cordis.Context

	mu              sync.Mutex
	providers       []namedEntry[DeepSeekLlmApiExtensionProvider]
	warnedFields    map[string]bool
	headerProviders []namedEntry[DeepSeekLlmApiHeaderProvider]
	warnedHeaders   map[string]bool
}

// NewDeepSeekLlmApiExtensionRegistry constructs the service for ctx.
func NewDeepSeekLlmApiExtensionRegistry(ctx cordis.Context) *DeepSeekLlmApiExtensionRegistry {
	return &DeepSeekLlmApiExtensionRegistry{ctx: ctx, warnedFields: map[string]bool{}, warnedHeaders: map[string]bool{}}
}

// Name implements the service's name.
func (*DeepSeekLlmApiExtensionRegistry) Name() string { return ServiceName }

func indexOf[T any](entries []namedEntry[T], name string) int {
	for i, entry := range entries {
		if entry.name == name {
			return i
		}
	}
	return -1
}

// ownedEffect runs body as one effect of ctx's fiber whose cleanup is
// release; a body error leaves nothing registered.
func ownedEffect(ctx cordis.Context, label string, body func() error, release func()) (func(), error) {
	var failure error
	disposer, err := ctx.EffectLabeled(label, func() cordis.Effect {
		if failure = body(); failure != nil {
			return nil
		}
		return cordis.Effect{cordis.CleanupOf(release)}
	})
	if err != nil {
		return nil, err
	}
	if failure != nil {
		disposer.Dispose()
		return nil, failure
	}
	return disposer.Dispose, nil
}

// Register registers the sole provider of one top-level request field,
// owned by the caller's ctx (released with its fiber or the returned
// disposer).
func (r *DeepSeekLlmApiExtensionRegistry) Register(ctx cordis.Context, field string, provider DeepSeekLlmApiExtensionProvider) (func(), error) {
	if field == "" || strings.TrimSpace(field) != field {
		return nil, errors.New("deepseek-llm-api-extensions: field must be a non-blank trimmed string")
	}
	quoted := quote(field)
	return ownedEffect(ctx, "deepseekLlmApiExtensions.register("+quoted+")", func() error {
		r.mu.Lock()
		defer r.mu.Unlock()
		if indexOf(r.providers, field) >= 0 {
			return fmt.Errorf("deepseek-llm-api-extensions: field %s is already registered", quoted)
		}
		r.providers = append(r.providers, namedEntry[DeepSeekLlmApiExtensionProvider]{field, provider})
		return nil
	}, func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		if i := indexOf(r.providers, field); i >= 0 {
			r.providers = append(r.providers[:i:i], r.providers[i+1:]...)
		}
	})
}

type preparedItem struct {
	value  DeepSeekLlmApiJson
	accept func() error
	ok     bool
}

// Prepare prepares every currently registered field from one immutable base
// request. A provider whose preparation fails, or whose value cannot be
// cloned, is omitted from this request; the first such failure per field is
// logged. Only cancellation fails, with the signal's cause. Field values are
// detached copies.
func (r *DeepSeekLlmApiExtensionRegistry) Prepare(request DeepSeekLlmApiExtensionRequest) (*PreparedDeepSeekLlmApiExtensions, error) {
	signal := request.Signal
	if signal == nil {
		signal = context.Background()
		request.Signal = signal
	}
	if signal.Err() != nil {
		return nil, context.Cause(signal)
	}
	r.mu.Lock()
	entries := append([]namedEntry[DeepSeekLlmApiExtensionProvider](nil), r.providers...)
	r.mu.Unlock()
	items := make([]preparedItem, len(entries))
	var wait sync.WaitGroup
	for i, entry := range entries {
		wait.Go(func() {
			result, err := safePrepare(entry.provider, request)
			if err == nil && result != nil {
				var value DeepSeekLlmApiJson
				if value, err = cloneJSON(result.Value); err == nil {
					items[i] = preparedItem{value: value, accept: result.Accept, ok: true}
					return
				}
			}
			if err != nil && signal.Err() == nil {
				r.warnField(entry.name, err)
			}
		})
	}
	done := make(chan struct{})
	go func() { wait.Wait(); close(done) }()
	select {
	case <-done:
	case <-signal.Done():
	}
	if signal.Err() != nil {
		return nil, context.Cause(signal)
	}
	prepared := &PreparedDeepSeekLlmApiExtensions{Fields: map[string]DeepSeekLlmApiJson{}, FieldNames: []string{}}
	callbacks := []func() error{}
	for i, item := range items {
		if !item.ok {
			continue
		}
		prepared.Fields[entries[i].name] = item.value
		prepared.FieldNames = append(prepared.FieldNames, entries[i].name)
		if item.accept != nil {
			callbacks = append(callbacks, item.accept)
		}
	}
	var once sync.Once
	var acceptance error
	prepared.accept = func() error {
		once.Do(func() { acceptance = acceptAll(callbacks) })
		return acceptance
	}
	return prepared, nil
}

func (r *DeepSeekLlmApiExtensionRegistry) warnField(field string, failure error) {
	r.mu.Lock()
	warned := r.warnedFields[field]
	r.warnedFields[field] = true
	r.mu.Unlock()
	if !warned {
		r.ctx.Logger().Warn(fmt.Sprintf("deepseek-llm-api-extensions: omitting field %s from this request because its preparation failed: %v", quote(field), failure),
			map[string]any{"error": failure})
	}
}

// PanicError is a provider panic contained as a failure.
type PanicError struct{ Value any }

func (e *PanicError) Error() string { return fmt.Sprint(e.Value) }

func safePrepare(provider DeepSeekLlmApiExtensionProvider, request DeepSeekLlmApiExtensionRequest) (result *PreparedDeepSeekLlmApiExtension, err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			result, err = nil, asError(recovered)
		}
	}()
	return provider.Prepare(request)
}

func asError(recovered any) error {
	if err, ok := recovered.(error); ok {
		return err
	}
	return &PanicError{recovered}
}

// acceptAll settles every acceptance callback before reporting failures.
func acceptAll(callbacks []func() error) error {
	failures := make([]error, len(callbacks))
	var wait sync.WaitGroup
	for i, callback := range callbacks {
		wait.Go(func() {
			defer func() {
				if recovered := recover(); recovered != nil {
					failures[i] = asError(recovered)
				}
			}()
			failures[i] = callback()
		})
	}
	wait.Wait()
	failed := []error{}
	for _, failure := range failures {
		if failure != nil {
			failed = append(failed, failure)
		}
	}
	switch len(failed) {
	case 0:
		return nil
	case 1:
		return failed[0]
	}
	return &AggregateError{Message: AcceptanceFailedMessage, Errors: failed}
}

// cloneJSON returns a detached deep copy of a JSON value (structuredClone) that
// keeps JavaScript own-key order at every level: a prepared field reaches
// DeepSeek as request bytes, so no nesting level may lose the order a provider
// gave it. The copy is an ordered session-format value (`*Object`, `[]Value`,
// `float64`, `string`, `bool`, `nil`), the same DOM that
// `packages/session/session-format` writes with `JSON.stringify` semantics.
//
// A json.RawMessage or any other json.Marshaler at the top of the value is
// cloned as compact bytes in its own order, never round-tripped through a Go
// map; such a value nested deeper is re-parsed instead, so the whole tree is
// one ordered value again. A Go map has no key order of its own, so it is
// materialized as an ordered object. Numbers follow JSON.stringify: `-0` is
// `0` and a non-finite number is `null`.
func cloneJSON(value DeepSeekLlmApiJson) (DeepSeekLlmApiJson, error) {
	switch typed := value.(type) {
	case json.RawMessage:
		return compactRaw(typed)
	case nil, bool, string, float64, float32, int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64, json.Number, []any, map[string]any, *sf.Object:
		return cloneJSONValue(value, 0)
	}
	if marshaler, ok := value.(json.Marshaler); ok {
		encoded, err := marshaler.MarshalJSON()
		if err != nil {
			return nil, err
		}
		return compactRaw(encoded)
	}
	return cloneJSONValue(value, 0)
}

// cloneJSONValue is cloneJSON's recursion over the value's depth.
func cloneJSONValue(value DeepSeekLlmApiJson, depth int) (DeepSeekLlmApiJson, error) {
	if depth > cloneJSONMaxDepth {
		return nil, ErrDeepJSONValue
	}
	if ordered, ok := value.(*sf.Object); ok {
		if ordered == nil {
			return nil, nil
		}
		out := sf.NewObject()
		var failure error
		ordered.Range(func(key string, item sf.Value) bool {
			cloned, err := cloneJSONValue(item, depth+1)
			if err != nil {
				failure = err
				return false
			}
			out.Set(key, cloned)
			return true
		})
		if failure != nil {
			return nil, failure
		}
		return out, nil
	}
	switch typed := value.(type) {
	case nil, bool, string:
		return typed, nil
	case float64, float32, int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64:
		number, ok := toFloat(typed)
		if !ok {
			return nil, fmt.Errorf("deepseek-llm-api-extensions: %v is not a JSON number", typed)
		}
		return jsonNumber(number), nil
	case json.Number:
		number, err := typed.Float64()
		if err != nil {
			return nil, err
		}
		return jsonNumber(number), nil
	case []any:
		out := make([]any, len(typed))
		for i, item := range typed {
			cloned, err := cloneJSONValue(item, depth+1)
			if err != nil {
				return nil, err
			}
			out[i] = cloned
		}
		return out, nil
	case map[string]any:
		// SortedKeys places the members in JavaScript own-key order (array-index
		// keys ascending first, then the remaining keys by UTF-16 code unit), the
		// order session-format uses wherever a key set has to be ordered; Object.Set
		// keeps it.
		keys := make([]string, 0, len(typed))
		for key := range typed {
			keys = append(keys, key)
		}
		out := sf.NewObject()
		for _, key := range sf.SortedKeys(keys) {
			cloned, err := cloneJSONValue(typed[key], depth+1)
			if err != nil {
				return nil, err
			}
			out.Set(key, cloned)
		}
		return out, nil
	case json.RawMessage:
		// Nested raw bytes: re-parse so the member order is carried by the ordered
		// value instead of bytes inside it.
		return orderedFromJSON(typed)
	}
	// A json.Marshaler, a struct, or any other JSON-serializable value is
	// detached through its own encoder and re-parsed, which keeps its member
	// order (the same bytes the request would carry for that value alone).
	var encoded bytes.Buffer
	encoder := json.NewEncoder(&encoded)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		return nil, err
	}
	return orderedFromJSON(encoded.Bytes())
}

// orderedFromJSON parses encoded JSON into an ordered value (JSON.parse keeps
// JavaScript own-key order).
func orderedFromJSON(encoded []byte) (DeepSeekLlmApiJson, error) {
	compact, err := compactRaw(encoded)
	if err != nil {
		return nil, err
	}
	return sf.ParseJSON(compact)
}

// cloneJSONMaxDepth bounds the clone recursion (JSON.stringify's own bound).
const cloneJSONMaxDepth = 10000

// ErrDeepJSONValue refuses a value nested past the depth bound.
var ErrDeepJSONValue = sf.ErrDeepJSON

// jsonNumber normalizes one JS number the way JSON.stringify renders it: `-0`
// is `0` and a non-finite number is `null`.
func jsonNumber(number float64) DeepSeekLlmApiJson {
	if math.IsInf(number, 0) || math.IsNaN(number) {
		return nil
	}
	if number == 0 {
		return float64(0)
	}
	return number
}

// toFloat reads a Go number as a JS number.
func toFloat(value any) (float64, bool) {
	switch number := value.(type) {
	case float64:
		return number, true
	case float32:
		return float64(number), true
	case int:
		return float64(number), true
	case int8:
		return float64(number), true
	case int16:
		return float64(number), true
	case int32:
		return float64(number), true
	case int64:
		return float64(number), true
	case uint:
		return float64(number), true
	case uint8:
		return float64(number), true
	case uint16:
		return float64(number), true
	case uint32:
		return float64(number), true
	case uint64:
		return float64(number), true
	}
	return 0, false
}

// compactRaw validates and detaches one encoded JSON value, keeping its
// member order and leaving HTML characters unescaped (JSON.stringify).
func compactRaw(raw []byte) (json.RawMessage, error) {
	var out bytes.Buffer
	if err := json.Compact(&out, raw); err != nil {
		return nil, err
	}
	return json.RawMessage(out.Bytes()), nil
}

// RegisterHeader registers the sole provider of one request header, owned by
// the caller's ctx. The adapter reserves its user-id, session-id, and compact
// headers.
func (r *DeepSeekLlmApiExtensionRegistry) RegisterHeader(ctx cordis.Context, name string, provider DeepSeekLlmApiHeaderProvider) (func(), error) {
	quoted := quote(name)
	if !headerName.MatchString(name) {
		return nil, fmt.Errorf("deepseek-llm-api-extensions: header %s must be a lowercase x-deepseek-harness- name of hyphen-separated ASCII letters and digits", quoted)
	}
	if adapterHeaders[name] {
		return nil, fmt.Errorf("deepseek-llm-api-extensions: header %s is reserved by the adapter", quoted)
	}
	return ownedEffect(ctx, "deepseekLlmApiExtensions.registerHeader("+quoted+")", func() error {
		r.mu.Lock()
		defer r.mu.Unlock()
		if indexOf(r.headerProviders, name) >= 0 {
			return fmt.Errorf("deepseek-llm-api-extensions: header %s is already registered", quoted)
		}
		r.headerProviders = append(r.headerProviders, namedEntry[DeepSeekLlmApiHeaderProvider]{name, provider})
		return nil
	}, func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		if i := indexOf(r.headerProviders, name); i >= 0 {
			r.headerProviders = append(r.headerProviders[:i:i], r.headerProviders[i+1:]...)
		}
	})
}

// Headers computes every currently registered header for one model request.
// A provider that reports no value contributes nothing; one that fails, or
// returns a value other than non-empty printable ASCII without leading or
// trailing whitespace, is omitted, logging the first omission per header.
func (r *DeepSeekLlmApiExtensionRegistry) Headers(request DeepSeekLlmApiHeaderRequest) map[string]string {
	r.mu.Lock()
	entries := append([]namedEntry[DeepSeekLlmApiHeaderProvider](nil), r.headerProviders...)
	r.mu.Unlock()
	headers := map[string]string{}
	for _, entry := range entries {
		value, ok, err := safeHeader(entry.provider, request)
		if err != nil {
			r.warnHeader(entry.name, fmt.Sprintf("its provider failed: %v", err), map[string]any{"error": err})
			continue
		}
		if !ok {
			continue
		}
		if !headerValue.MatchString(value) {
			r.warnHeader(entry.name, "its value cannot be sent verbatim as an HTTP field value", nil)
			continue
		}
		headers[entry.name] = value
	}
	return headers
}

func safeHeader(provider DeepSeekLlmApiHeaderProvider, request DeepSeekLlmApiHeaderRequest) (value string, ok bool, err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			value, ok, err = "", false, asError(recovered)
		}
	}()
	return provider.Value(request)
}

func (r *DeepSeekLlmApiExtensionRegistry) warnHeader(name, reason string, fields map[string]any) {
	r.mu.Lock()
	warned := r.warnedHeaders[name]
	r.warnedHeaders[name] = true
	r.mu.Unlock()
	if !warned {
		r.ctx.Logger().Warn(fmt.Sprintf("deepseek-llm-api-extensions: omitting header %s from this request because %s", quote(name), reason), fields)
	}
}

// quote is JSON.stringify for a string (no HTML escaping).
func quote(value string) string {
	var out strings.Builder
	encoder := json.NewEncoder(&out)
	encoder.SetEscapeHTML(false)
	_ = encoder.Encode(value)
	return strings.TrimSuffix(out.String(), "\n")
}

// Plugin mounts the `deepseekLlmApiExtensions` service (DSH default export
// DeepSeekLlmApiExtensionRegistry).
type Plugin struct{}

// Name implements cordis.Plugin.
func (Plugin) Name() string { return PackageName }

// Activate implements cordis.Plugin.
func (Plugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	_, err := ctx.Provide(Key, NewDeepSeekLlmApiExtensionRegistry(ctx))
	return err
}
