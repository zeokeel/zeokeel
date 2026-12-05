// Port of DSH packages/typert/protocol/src/types.ts: the Typert protocol
// types consumed by the registry and the Gateway. Type-level machinery that
// only drives TypeScript inference (declaration-merge maps, Client facades)
// has no Go counterpart; see PARITY.md.

package protocol

import (
	"context"

	cordis "github.com/zeokeel/zeokeel-kernel"
)

// PeerID is the opaque identity of one Peer.
type PeerID string

// Principal is one caller identity; the authorization layer reads only this.
// Each driver declares its own Kind; DSH ships `owner` and, through the
// LiveShare bundle, `share-viewer`.
//
// DSH extends this record through the merge-declared `PrincipalMap`; Go has no
// declaration merging, so the two fields the only extended driver declares
// (`share-viewer`'s share and Relay-asserted actor) are carried here and stay
// absent for every other kind.
type Principal struct {
	Kind string `json:"kind"`
	// ShareID is the share a `share-viewer` reader's calls arrive through.
	ShareID string `json:"shareId,omitempty"`
	// ShareActor is the Relay-asserted reader identity of that viewer.
	ShareActor *SharePrincipalActor `json:"actor,omitempty"`
}

// SharePrincipalActor is the Relay-asserted identity of one share reader.
type SharePrincipalActor struct {
	ProviderID  string  `json:"providerId"`
	TenantID    string  `json:"tenantId"`
	SubjectID   string  `json:"subjectId"`
	DisplayName *string `json:"displayName,omitempty"`
}

// PrincipalOwner is the local user who owns this Host.
const PrincipalOwner = "owner"

// OwnerPrincipal is `{ kind: 'owner' }`.
func OwnerPrincipal() Principal { return Principal{Kind: PrincipalOwner} }

// PeerScope is one Peer's session on this Host. Its creator owns it: Ctx is
// the Cordis scope that owns connection-lifetime registrations and is
// disposed with the Peer, and Principal is the caller identity fixed when
// the Peer was created.
type PeerScope interface {
	ID() PeerID
	// Ctx holds connection-lifetime registrations; disposed with the Peer.
	Ctx() cordis.Context
	// Principal is fixed at creation by in-process Host code.
	Principal() Principal
	// Signal is cancelled once the Peer is disposed (DSH's aborted AbortSignal).
	Signal() context.Context
	// Interactions is "answer" or "none".
	Interactions() string
	// Dispose tears down every registration made through Ctx; racing calls
	// share one completion.
	Dispose() error
}

// RemoteUplinkWindow is the carrier capacity for buffered uplink frames of
// one logical stream.
type RemoteUplinkWindow struct {
	// MaxBytes is the maximum complete encoded frame bytes waiting for the
	// Host consumer.
	MaxBytes int `json:"maxBytes"`
	// FrameOverheadBytes is the UTF-8 envelope bytes added to a compact JSON
	// item with a present value field.
	FrameOverheadBytes int `json:"frameOverheadBytes"`
}

// RemoteInvocation is the context of one Remote call as the receiving method
// reads it (DSH `this.ctx.invocation`); the Gateway's Invocation implements
// it.
type RemoteInvocation interface {
	// RemotePeer is the Peer the call speaks for.
	RemotePeer() PeerScope
}

// Schema is the minimal runtime-schema capability of a strict codec
// (TypertSchema): parse and validate one boundary value.
type Schema interface {
	Parse(value any) (any, error)
}

// SchemaFunc adapts a function to Schema.
type SchemaFunc func(value any) (any, error)

// Parse implements Schema.
func (f SchemaFunc) Parse(value any) (any, error) { return f(value) }

// Codec modes.
const (
	CodecStrict  = "strict"
	CodecSrcJSON = "src-json"
)

// Codec is the boundary codec of one parameter, result, uplink or Context
// identity (TypertCodec / TypertRemoteCodecSpec).
type Codec struct {
	// Mode is CodecStrict or CodecSrcJSON.
	Mode string
	// TypeSymbol is the canonical type symbol of a strict codec.
	TypeSymbol string
	// Create materialises the parser.
	Create func() Schema
	// Decode decodes a unary result whose fields need type-specific handling.
	Decode func(value any) (any, error)
	// Encode projects typed binary fields into result attachments.
	Encode func(value any, writeBytes func(bytes []byte, path []any) any) (any, error)
	// Description is the source-owned value documentation.
	Description string
	// JSONSchema is the lossless tool-schema projection, when available.
	JSONSchema map[string]any
	// JSONSchemaError explains a missing projection.
	JSONSchemaError string
}

// Parameter sources.
const (
	SourceJSON   = "json"
	SourceLookup = "lookup"
)

// InvocationParameterDescriptor is one ordered business parameter.
type InvocationParameterDescriptor struct {
	// Name is the source-level parameter name.
	Name string
	// Description is the source parameter documentation.
	Description string
	// Wire is the required key in the wire `args` object.
	Wire string
	// Source is SourceJSON or SourceLookup.
	Source string
	// Lookup is the lookup key when Source is SourceLookup.
	Lookup string
	// Codec is the boundary codec of the wire representation.
	Codec Codec
	// AcceptsUndefined lets a missing wire field decode to an absent value.
	AcceptsUndefined bool
}

// InvocationSourceLocation is the source position kept for diagnostics.
type InvocationSourceLocation struct {
	File   string
	Line   int
	Column int
}

// Receiver kinds.
const (
	ReceiverDirect  = "direct"
	ReceiverContext = "context"
)

// InvocationReceiver selects the receiver: a direct Service method or a
// scoped Context resolved from a wire identity.
type InvocationReceiver struct {
	Kind string
	// Context, Wire and Codec describe a ReceiverContext identity.
	Context string
	Wire    string
	Codec   Codec
}

// InvocationScope is the consuming-Context projection of one direct lookup
// parameter.
type InvocationScope struct {
	Context string
	Wire    string
}

// InvocationUplink carries the codec of Client-to-Host stream items.
type InvocationUplink struct {
	Codec Codec
}

// InvocationCancellation records the reserved trailing `signal` parameter.
type InvocationCancellation struct {
	Parameter string
}

// ModeStream is InvocationDescriptor.Mode of stream methods ("" = unary).
const ModeStream = "stream"

// InvocationDescriptor is the carrier-independent description of one
// exported method invocation.
type InvocationDescriptor struct {
	// ID is the globally stable identity (`<package>#<endpoint>`).
	ID string
	// Service is the Cordis service key owning the method.
	Service string
	// Namespace is the wire namespace.
	Namespace string
	// Method is the public method name.
	Method string
	// Implementation is the Service member invoked when Method is an alias.
	Implementation string
	// Mode is "" (unary) or ModeStream.
	Mode string
	// Invocation selects the receiver.
	Invocation InvocationReceiver
	// Scope is the optional consuming-Context projection.
	Scope *InvocationScope
	// Parameters are the ordered business parameters.
	Parameters []InvocationParameterDescriptor
	// Uplink is the uplink item codec of a stream method.
	Uplink *InvocationUplink
	// Cancellation records the trailing `signal` parameter.
	Cancellation *InvocationCancellation
	// Result is the codec of the unary result or each stream item.
	Result Codec
	// Description is the source-owned method documentation.
	Description string
	// SourceLocation is the declaration used only for diagnostics.
	SourceLocation *InvocationSourceLocation

	// Handler is Go-only: the bound implementation the Gateway dispatches
	// (DSH dispatches `service[implementation ?? method]`).
	Handler any
}

// Endpoint is `<namespace>/<method>`.
func (d *InvocationDescriptor) Endpoint() string { return d.Namespace + "/" + d.Method }

// RemoteContribution is a generated Host contract selected by a Client
// assembly (TypertRemoteContribution).
type RemoteContribution struct {
	Package     string
	Descriptors []*InvocationDescriptor
}

// ResourceReader reads the resource identities one call or event touches
// from its positional arguments: a string, a []string/[]any, or nil for none
// (TypertResourceReader).
type ResourceReader func(args ...any) (any, error)

// LookupDefinition is a stable lookup wire declaration retained after its
// provider unloads (TypertLookupDefinition).
type LookupDefinition struct {
	// Key is the lookup key.
	Key string
	// Parameter is the source parameter name the lookup is known by.
	Parameter string
	// Wire is the wire field replacing the Host object parameter.
	Wire string
	// HostTypeSymbol and WireTypeSymbol are the canonical type symbols.
	HostTypeSymbol string
	WireTypeSymbol string
}

// LookupResolver resolves one validated wire identity to a Host object; nil
// means unavailable.
type LookupResolver func(ctx context.Context, id any) (any, error)

// LookupProvider is the runtime provider of one declared Host object lookup.
type LookupProvider struct {
	Parameter      string
	Wire           string
	Resource       string
	HostTypeSymbol string
	WireTypeSymbol string
	Resolve        LookupResolver
}

// HostContextResolver resolves a validated wire identity to a live Host
// Context; ok false when unavailable.
type HostContextResolver func(ctx context.Context, id any) (scoped cordis.Context, ok bool, err error)

// HostContextAdapter is the Host wire-to-Context resolver plus its
// declaration (TypertHostContextAdapter).
type HostContextAdapter struct {
	Wire           string
	WireTypeSymbol string
	Resource       string
	Resolve        HostContextResolver
}

// ResourceParameter is one declared parameter as a resource resolver sees it.
type ResourceParameter struct {
	Name string
	Wire string
}

// ResourceResolveInput is the validated wire values and ordered parameters of
// one call (TypertResourceResolveInput).
type ResourceResolveInput struct {
	Args       map[string]any
	Parameters []ResourceParameter
}

// ResourceDeclaration is the default identity extraction of one resource
// kind: exactly one of Field and Resolve. Resolve returns one identity, nil
// when absent; an error or a list rejects the call.
type ResourceDeclaration struct {
	Field   string
	Resolve func(input ResourceResolveInput) (any, error)
}

// ResourceEntry is one registered resource kind with its declaration.
type ResourceEntry struct {
	Kind    string
	Field   string
	Resolve func(input ResourceResolveInput) (any, error)
}

// RegistryChange is the notification emitted after a registry changes; Kind
// is local, remote, lookup, host-context, client-context or resource.
type RegistryChange struct {
	Kind string
	Key  string
}

// RegistryListener observes one Typert runtime registry.
type RegistryListener func(change RegistryChange)

// Disposer withdraws one registration (TypertDisposer).
type Disposer = func()
