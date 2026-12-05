// Go-only registration API standing in for DSH's Typert remote declarations:
// the `@Remote` / `@RemoteScope` decorators and TypertRemoteService binding
// (packages/typert/protocol/src/index.ts) and the generated strict
// InvocationDescriptor (typert.host.js). Go has no decorators or build-time
// generator, so a feature package declares its Remote methods here with
// typed Go handlers (see Unary and Stream); Register turns each into a
// protocol.InvocationDescriptor in the kernel root's `ctx.typert.local`
// (packages/typert/registry), and lookups, scoped Contexts and resource kinds
// register into the same registry (see PARITY.md).

package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"regexp"
	"strings"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/typert/protocol"
	"github.com/zeokeel/zeokeel/packages/typert/registry"
)

// Remote method modes (InvocationDescriptor.mode).
const (
	ModeUnary  = ""
	ModeStream = "stream"
)

// Decoder is a strict boundary codec for one wire value: it parses the raw
// JSON into the Host value (DSH `codec.create().parse(value)`).
type Decoder func(raw json.RawMessage) (any, error)

// Param is one ordered business parameter (InvocationParameterDescriptor).
type Param struct {
	// Name is the source-level parameter name.
	Name string
	// Wire is the key in the wire `args` object. Empty means Name for JSON
	// parameters and the declared lookup wire (e.g. `agentId`) for lookups.
	Wire string
	// Lookup is the lookup key when the parameter is a registered Host
	// object (source "lookup"); empty for JSON parameters.
	Lookup string
	// Optional is DSH `acceptsUndefined`: a missing wire field decodes to an
	// absent (nil) argument. Lookup ids are never omissible.
	Optional bool
	// Decode is the strict codec; nil keeps the raw JSON (json.RawMessage)
	// after the JSON-safety check.
	Decode Decoder
}

// Method is one Remote method (DSH: an `@Remote`/`@RemoteScope`-marked
// Service method plus its strict InvocationDescriptor).
type Method struct {
	// Service is the Cordis service key owning the method. When set, the
	// receiver Context must currently provide it (`gateway/service-unavailable`).
	Service string
	// Namespace is the wire namespace (defaults to Service).
	Namespace string
	// Method is the exported method name.
	Method string
	// Mode is ModeUnary or ModeStream.
	Mode string
	// Scope is the `@RemoteScope` Context key; empty for `@Remote` (direct).
	Scope string
	// Params are the ordered business parameters.
	Params []Param
	// Cancellation records the trailing `signal` parameter; the handler reads
	// Invocation.Signal either way.
	Cancellation bool
	// Uplink is the uplink item codec of a stream method (`RemoteStream<Out,
	// In>`); nil checks JSON safety only.
	Uplink Decoder
	// Resources are the method's per-kind resource readers, called with the
	// positional arguments (wire values for lookups) and the cancellation
	// signal when declared.
	Resources map[string]ResourceReader
	// Call implements a unary method; args are positional (nil = absent).
	Call func(invocation *Invocation, args []any) (any, error)
	// Open implements a stream method: yield each item; yield returns an
	// error once the stream is cancelled or closed.
	Open func(invocation *Invocation, args []any, yield func(item any) error) error
}

// Endpoint is the canonical `<namespace>/<method>`.
func (m Method) Endpoint() string { return m.Namespace + "/" + m.Method }

// LookupDefinition is a stable lookup wire declaration (DSH TypertLookupMap
// merge + TypertLookupDefinition), retained after its provider unloads.
type LookupDefinition = protocol.LookupDefinition

// ContextDefinition is a stable scoped-Context wire declaration (DSH
// TypertContextMap merge).
type ContextDefinition = registry.ContextDefinition

// LookupProvider resolves one lookup key's wire identity to a Host object.
type LookupProvider struct {
	Key string
	// Resource is the access-control resource kind the identity names; empty
	// for none.
	Resource string
	// Resolve returns the Host object, or nil when the identity is unknown.
	Resolve func(ctx context.Context, identity any) (any, error)
}

// ContextProvider resolves one Context key's wire identity to a scoped
// Context (DSH Host Context adapter).
type ContextProvider struct {
	Key      string
	Resource string
	// Resolve returns the scoped Context; ok false when the identity is
	// unknown.
	Resolve func(ctx context.Context, identity any) (scoped cordis.Context, ok bool, err error)
}

// ResourceDeclaration is the default resolution of one resource kind (DSH
// `typert.resources`): Resolve wins over Field.
type ResourceDeclaration = protocol.ResourceEntry

var wirePattern = regexp.MustCompile(`^[A-Za-z_$][A-Za-z0-9_$]*$`)

// DeclareLookup declares one lookup's stable wire field (process-wide, like a
// type declaration). Redeclaring the same definition is a no-op.
func DeclareLookup(definition LookupDefinition) error { return registry.DeclareLookup(definition) }

// DeclareContext declares one scoped Context's stable wire field.
func DeclareContext(definition ContextDefinition) error {
	return registry.DeclareContext(definition)
}

func lookupDefinition(key string) (LookupDefinition, bool) { return registry.LookupDeclaration(key) }

func contextDefinition(key string) (ContextDefinition, bool) {
	return registry.ContextDeclaration(key)
}

// unknownTypeSymbol fills the canonical type symbols a hand-written Go
// declaration does not name.
const unknownTypeSymbol = "unknown"

// remoteTable is the Gateway's view of one kernel root's `ctx.typert`.
type remoteTable struct {
	typert *registry.TypertRegistry
}

func tableFor(ctx cordis.Context) *remoteTable { return &remoteTable{registry.Of(ctx)} }

// method returns the live Go method of endpoint and whether the endpoint was
// ever registered. A live descriptor without a Go handler is not
// dispatchable here and reads as withdrawn.
func (t *remoteTable) method(endpoint string) (*Method, bool) {
	local := t.typert.Local()
	if descriptor := local.Get(endpoint); descriptor != nil {
		if method, ok := descriptor.Handler.(*Method); ok {
			return method, true
		}
		return nil, true
	}
	return nil, local.HasSeen(endpoint)
}

func (t *remoteTable) lookup(key string) *protocol.LookupProvider {
	provider, ok := t.typert.Lookups().Get(key)
	if !ok {
		return nil
	}
	return &provider
}

func (t *remoteTable) context(key string) *protocol.HostContextAdapter {
	adapter, ok := t.typert.Contexts().GetHost(key)
	if !ok {
		return nil
	}
	return &adapter
}

func (t *remoteTable) resourceDeclarations() []protocol.ResourceEntry {
	return t.typert.Resources().Entries()
}

// effect registers body as an effect owned by ctx; its cleanup runs on unload
// or when the returned func is called.
func effect(ctx cordis.Context, label string, body func() (func(), error)) (func(), error) {
	var bodyErr error
	disposer, err := ctx.EffectLabeled(label, func() cordis.Effect {
		cleanup, err := body()
		if err != nil {
			bodyErr = err
			return nil
		}
		return cordis.Effect{cordis.CleanupOf(cleanup)}
	})
	if err == nil {
		err = bodyErr
	}
	if err != nil {
		if disposer != nil {
			disposer.Dispose()
		}
		return nil, err
	}
	return disposer.Dispose, nil
}

// Register registers Remote methods owned by ctx (DSH: the Service carrying
// `@Remote` markers plus its generated strict descriptors entering
// `ctx.typert.local`). Unloading ctx withdraws them; a withdrawn endpoint
// stays claimed and fails `gateway/definition-unavailable`.
func Register(ctx cordis.Context, methods ...Method) (func(), error) {
	descriptors := make([]*protocol.InvocationDescriptor, 0, len(methods))
	for _, method := range methods {
		normalized, err := normalizeMethod(method)
		if err != nil {
			return nil, err
		}
		descriptors = append(descriptors, normalized.descriptor(ctx.PluginName()))
	}
	return registry.Of(ctx).RegisterLocal(ctx, descriptors...)
}

// descriptor projects m onto the protocol descriptor whose Handler is m.
func (m *Method) descriptor(owner string) *protocol.InvocationDescriptor {
	endpoint := m.Endpoint()
	service := m.Service
	if service == "" {
		service = m.Namespace
	}
	descriptor := &protocol.InvocationDescriptor{
		ID: owner + "#" + endpoint, Service: service, Namespace: m.Namespace, Method: m.Method,
		Mode:       m.Mode,
		Invocation: protocol.InvocationReceiver{Kind: protocol.ReceiverDirect},
		Result:     protocol.Codec{Mode: protocol.CodecSrcJSON},
		Handler:    m,
	}
	if m.Scope != "" {
		descriptor.Invocation = protocol.InvocationReceiver{
			Kind: protocol.ReceiverContext, Context: m.Scope, Wire: m.contextWire(),
			Codec: protocol.Codec{Mode: protocol.CodecSrcJSON},
		}
	}
	for _, param := range m.Params {
		parameter := protocol.InvocationParameterDescriptor{
			Name: param.Name, Wire: param.Wire, Source: protocol.SourceJSON,
			Codec: decoderCodec(param.Decode, endpoint+" "+param.Wire), AcceptsUndefined: param.Optional,
		}
		if param.Lookup != "" {
			parameter.Source, parameter.Lookup = protocol.SourceLookup, param.Lookup
		}
		descriptor.Parameters = append(descriptor.Parameters, parameter)
	}
	if m.Uplink != nil {
		descriptor.Uplink = &protocol.InvocationUplink{Codec: decoderCodec(m.Uplink, endpoint+" uplink")}
	}
	if m.Cancellation {
		descriptor.Cancellation = &protocol.InvocationCancellation{Parameter: "signal"}
	}
	return descriptor
}

// decoderCodec wraps a Go Decoder as a strict codec (nil: src-json).
func decoderCodec(decode Decoder, symbol string) protocol.Codec {
	if decode == nil {
		return protocol.Codec{Mode: protocol.CodecSrcJSON}
	}
	return protocol.Codec{
		Mode: protocol.CodecStrict, TypeSymbol: "go:" + symbol,
		Create: func() protocol.Schema {
			return protocol.SchemaFunc(func(value any) (any, error) {
				raw, err := json.Marshal(value)
				if err != nil {
					return nil, err
				}
				return decode(raw)
			})
		},
	}
}

func normalizeMethod(method Method) (*Method, error) {
	if method.Namespace == "" {
		method.Namespace = method.Service
	}
	id := method.Endpoint()
	if method.Namespace == "" || method.Method == "" || strings.Contains(method.Namespace, "/") || strings.Contains(method.Method, "/") {
		return nil, fmt.Errorf("typert: invalid Remote endpoint %q", id)
	}
	switch method.Mode {
	case ModeUnary:
		if method.Call == nil {
			return nil, fmt.Errorf("typert: unary invocation %q has no Call", id)
		}
	case ModeStream:
		if method.Open == nil {
			return nil, fmt.Errorf("typert: stream invocation %q has no Open", id)
		}
	default:
		return nil, fmt.Errorf("typert: invocation %q has unknown mode %q", id, method.Mode)
	}
	wires := map[string]bool{}
	params := make([]Param, len(method.Params))
	for i, param := range method.Params {
		if param.Lookup != "" {
			definition, ok := lookupDefinition(param.Lookup)
			if !ok {
				return nil, fmt.Errorf("typert: invocation %q lookup parameter %q names undeclared lookup %q", id, param.Name, param.Lookup)
			}
			if param.Wire == "" {
				param.Wire = definition.Wire
			} else if param.Wire != definition.Wire {
				return nil, fmt.Errorf("typert: invocation %q lookup parameter %q must use wire field %q", id, param.Name, definition.Wire)
			}
			param.Optional = false
		} else if param.Wire == "" {
			param.Wire = param.Name
		}
		if !wirePattern.MatchString(param.Wire) {
			return nil, fmt.Errorf("typert: invalid parameter wire field %q", param.Wire)
		}
		if wires[param.Wire] {
			return nil, fmt.Errorf("typert: invocation %q repeats wire field %q", id, param.Wire)
		}
		wires[param.Wire] = true
		params[i] = param
	}
	method.Params = params
	if method.Scope != "" {
		definition, ok := contextDefinition(method.Scope)
		if !ok {
			return nil, fmt.Errorf("typert: invocation %q names undeclared Context %q", id, method.Scope)
		}
		if wires[definition.Wire] {
			return nil, fmt.Errorf("typert: invocation %q repeats wire field %q", id, definition.Wire)
		}
	}
	return &method, nil
}

// contextWire is the wire field carrying a scoped method's Context identity.
func (m *Method) contextWire() string {
	if m.Scope == "" {
		return ""
	}
	definition, _ := contextDefinition(m.Scope)
	return definition.Wire
}

// RegisterLookup registers one lookup provider owned by ctx (DSH
// `ctx.typert.lookups.register`). The key must be declared.
func RegisterLookup(ctx cordis.Context, provider LookupProvider) (func(), error) {
	definition, ok := lookupDefinition(provider.Key)
	if !ok {
		return nil, fmt.Errorf("typert: lookup %q is not declared", provider.Key)
	}
	return registry.Of(ctx).Lookups().Register(ctx, provider.Key, protocol.LookupProvider{
		Parameter: definition.Parameter, Wire: definition.Wire, Resource: provider.Resource,
		HostTypeSymbol: orUnknown(definition.HostTypeSymbol), WireTypeSymbol: orUnknown(definition.WireTypeSymbol),
		Resolve: provider.Resolve,
	})
}

// ConfigureLookup overrides the resolver of one declared lookup while ctx is
// live (DSH `ctx.typert.lookups.configure`). The provider registered by the
// owning package stays — only its Resolve is replaced — so the lookup's wire
// declaration, resource kind and lifecycle are unchanged; the registered
// resolver comes back when ctx unloads or the returned disposer runs. A
// resolver without a provider still resolves nothing, and a key may hold only
// one configured resolver at a time.
func ConfigureLookup(
	ctx cordis.Context, key string, resolve func(ctx context.Context, identity any) (any, error),
) (func(), error) {
	if _, ok := lookupDefinition(key); !ok {
		return nil, fmt.Errorf("typert: lookup %q is not declared", key)
	}
	return registry.Of(ctx).Lookups().Configure(ctx, key, protocol.LookupResolver(resolve))
}

// RegisterContext registers one scoped-Context provider owned by ctx (DSH
// `ctx.typert.contexts.registerHost`). The key must be declared.
func RegisterContext(ctx cordis.Context, provider ContextProvider) (func(), error) {
	definition, ok := contextDefinition(provider.Key)
	if !ok {
		return nil, fmt.Errorf("typert: Context %q is not declared", provider.Key)
	}
	return registry.Of(ctx).Contexts().RegisterHost(ctx, provider.Key, protocol.HostContextAdapter{
		Wire: definition.Wire, WireTypeSymbol: orUnknown(definition.WireTypeSymbol),
		Resource: provider.Resource, Resolve: provider.Resolve,
	})
}

// RegisterResource registers the default resolution of one resource kind
// owned by ctx (DSH `ctx.typert.resources.register`).
func RegisterResource(ctx cordis.Context, declaration ResourceDeclaration) (func(), error) {
	return registry.Of(ctx).Resources().Register(ctx, declaration.Kind, protocol.ResourceDeclaration{
		Field: declaration.Field, Resolve: declaration.Resolve,
	})
}

func orUnknown(symbol string) string {
	if symbol == "" {
		return unknownTypeSymbol
	}
	return symbol
}

// --- typed handlers ---

// Void is the result type of a method returning nothing; the envelope then
// carries no `value`.
type Void struct{}

// Option adjusts a Method built by Unary or Stream.
type Option func(*Method)

// WithService names the Cordis service owning the method; it must be live at
// call time.
func WithService(service string) Option { return func(m *Method) { m.Service = service } }

// WithScope makes the method `@RemoteScope(key)`: its receiver is the scoped
// Context resolved from the declared Context wire field.
func WithScope(key string) Option { return func(m *Method) { m.Scope = key } }

// WithResources declares the method's per-kind resource readers.
func WithResources(readers map[string]ResourceReader) Option {
	return func(m *Method) { m.Resources = readers }
}

// WithCancellation records the trailing `signal` parameter.
func WithCancellation() Option { return func(m *Method) { m.Cancellation = true } }

// WithUplink declares the uplink item type U of a stream method; each item is
// decoded into U before Uplink().Next returns it.
func WithUplink[U any]() Option {
	return func(m *Method) { m.Uplink = typedDecoder(reflect.TypeFor[U]()) }
}

// Unary builds a unary Remote method from a typed handler. A is a struct
// whose fields tagged `remote:"name[,lookup[=key]][,optional][,wire=w]"` are
// the ordered parameters (wire defaults to name, or the lookup's declared
// wire, e.g. `agent` → `agentId`); JSON fields decode with encoding/json and
// lookup fields receive the resolved Host object. Return Void for no result,
// a Bytes anywhere in R for binary attachments.
func Unary[A any, R any](namespace, method string, handler func(invocation *Invocation, args A) (R, error), options ...Option) Method {
	binding, bindErr := bindArgs[A]()
	m := Method{Namespace: namespace, Method: method, Mode: ModeUnary, Params: binding.params}
	m.Call = func(invocation *Invocation, args []any) (any, error) {
		if bindErr != nil {
			return nil, bindErr
		}
		a, err := buildArgs[A](binding, args, invocation.endpoint)
		if err != nil {
			return nil, err
		}
		result, err := handler(invocation, a)
		if err != nil {
			return nil, err
		}
		if _, void := any(result).(Void); void {
			return nil, nil
		}
		return result, nil
	}
	for _, option := range options {
		option(&m)
	}
	return m
}

// Stream builds a stream Remote method from a typed handler that yields T
// items. yield blocks until the carrier takes the item and returns an error
// once the stream is cancelled or closed; the handler should then return.
func Stream[A any, T any](namespace, method string, handler func(invocation *Invocation, args A, yield func(T) error) error, options ...Option) Method {
	binding, bindErr := bindArgs[A]()
	m := Method{Namespace: namespace, Method: method, Mode: ModeStream, Params: binding.params}
	m.Open = func(invocation *Invocation, args []any, yield func(any) error) error {
		if bindErr != nil {
			return bindErr
		}
		a, err := buildArgs[A](binding, args, invocation.endpoint)
		if err != nil {
			return err
		}
		return handler(invocation, a, func(item T) error { return yield(item) })
	}
	for _, option := range options {
		option(&m)
	}
	return m
}

type argsBinding struct {
	typ    reflect.Type
	fields []int
	params []Param
}

func bindArgs[A any]() (argsBinding, error) {
	typ := reflect.TypeFor[A]()
	binding := argsBinding{typ: typ}
	if typ.Kind() != reflect.Struct {
		return binding, fmt.Errorf("typert: Remote arguments %s must be a struct", typ)
	}
	for i := 0; i < typ.NumField(); i++ {
		field := typ.Field(i)
		tag, ok := field.Tag.Lookup("remote")
		if !ok || !field.IsExported() {
			continue
		}
		parts := strings.Split(tag, ",")
		param := Param{Name: parts[0]}
		if param.Name == "" {
			param.Name = field.Name
		}
		isLookup := false
		for _, option := range parts[1:] {
			switch {
			case option == "optional":
				param.Optional = true
			case option == "lookup":
				isLookup, param.Lookup = true, param.Name
			case strings.HasPrefix(option, "lookup="):
				isLookup, param.Lookup = true, strings.TrimPrefix(option, "lookup=")
			case strings.HasPrefix(option, "wire="):
				param.Wire = strings.TrimPrefix(option, "wire=")
			}
		}
		if !isLookup {
			param.Decode = typedDecoder(field.Type)
		}
		binding.fields = append(binding.fields, i)
		binding.params = append(binding.params, param)
	}
	return binding, nil
}

func buildArgs[A any](b argsBinding, args []any, endpoint string) (A, error) {
	var zero A
	value := reflect.New(b.typ).Elem()
	for i, index := range b.fields {
		if i >= len(args) || args[i] == nil {
			continue
		}
		target := value.Field(index)
		item := reflect.ValueOf(args[i])
		if !item.Type().AssignableTo(target.Type()) {
			if !item.Type().ConvertibleTo(target.Type()) {
				return zero, newGatewayError(CodeProviderMismatch, endpoint,
					fmt.Sprintf("parameter %q resolved %s, not %s", b.params[i].Name, item.Type(), target.Type()), nil, b.params[i].Wire)
			}
			item = item.Convert(target.Type())
		}
		target.Set(item)
	}
	result, ok := value.Interface().(A)
	if !ok {
		return zero, errors.New("typert: argument binding mismatch")
	}
	return result, nil
}

// typedDecoder decodes a wire value into a fresh value of typ.
func typedDecoder(typ reflect.Type) Decoder {
	if typ == reflect.TypeFor[json.RawMessage]() {
		return nil
	}
	return func(raw json.RawMessage) (any, error) {
		target := reflect.New(typ)
		if err := json.Unmarshal(raw, target.Interface()); err != nil {
			return nil, err
		}
		return target.Elem().Interface(), nil
	}
}

var _ protocol.RemoteInvocation = (*Invocation)(nil)
