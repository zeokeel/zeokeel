// Port of DSH packages/session/session-format/src/types.ts.

package sessionformat

import (
	"iter"
	"math"
)

// Header is one logical Session header (`SessionFormatHeader`): a JSON object
// with version, id, createdAt, optional cwd/parentSession, isSeeded, optional
// origin, delegationDepth, and optional agentPreset.
type Header = *Object

// Event is one decoded logical Session event (`SessionFormatEvent`): a JSON
// object with type, seq, time, data and optional envelope members.
type Event = *Object

// HeaderVersion returns a header's version (validated headers only).
func HeaderVersion(h Header) int { n, _ := AsNumber(h.At("version")); return int(n) }

// HeaderID returns a header's id.
func HeaderID(h Header) string { s, _ := h.At("id").(string); return s }

// EventType returns an event's type.
func EventType(e Event) string { s, _ := e.At("type").(string); return s }

// EventSeq returns an event's seq (NaN-safe: a non-number yields -1).
func EventSeq(e Event) int {
	n, ok := AsNumber(e.At("seq"))
	if !ok || math.IsNaN(n) {
		return -1
	}
	return int(n)
}

// EventTime returns an event's time.
func EventTime(e Event) float64 { n, _ := AsNumber(e.At("time")); return n }

// EventData returns an event's data member.
func EventData(e Event) Value { return e.At("data") }

// Artifact is one detached complete logical Session artifact.
type Artifact struct {
	Header Header
	// InheritedEventCount is the exact inherited prefix length, available only after a body read.
	InheritedEventCount int
	Events              []Event
}

// OptionalCount models `number | undefined` for inherited event counts.
type OptionalCount struct {
	Value int
	Known bool
}

// Count returns a known count.
func Count(n int) OptionalCount { return OptionalCount{Value: n, Known: true} }

// UnknownCount is the `undefined` count.
var UnknownCount = OptionalCount{}

// AsValue converts the count to a JSON value (Undefined when unknown).
func (c OptionalCount) AsValue() Value {
	if !c.Known {
		return Undefined
	}
	return float64(c.Value)
}

// Migration is one independently maintained adjacent streaming migration.
type Migration struct {
	Name        string
	FromVersion int
	ToVersion   int
	// MigrateHeader converts one header without reading event bodies.
	MigrateHeader func(header Header) (Header, error)
	// CreateStage creates the stateful body stage for one source artifact.
	CreateStage func(input MigrationStageInput) (MigrationStage, error)
	// ValidateTargetHeader refuses any header that the adjacent target writer cannot emit.
	ValidateTargetHeader func(header Header) error
}

// MigrationStageInput carries the headers and inherited cut supplied when one
// adjacent body stage is created.
type MigrationStageInput struct {
	// SourceHeader is the validated source metadata for this adjacent edge.
	SourceHeader Header
	// TargetHeader is the validated target metadata produced by this edge's header migration.
	TargetHeader Header
	// SourceInheritedEventCount is in source coordinates, or unknown until body decoding completes.
	SourceInheritedEventCount OptionalCount
	// SourceKind is "decoded" or "transformed".
	SourceKind string
}

// ChainOptions are the inputs that compile the unique complete migration chain.
type ChainOptions struct {
	CurrentVersion int
	Migrations     []*Migration
	// RestoreCurrentHeader restores and validates a detached current header without reading event bodies.
	RestoreCurrentHeader func(header Header) (Header, error)
}

// Chain is a pure adjacent planner and streaming migration compiler.
type Chain interface {
	CurrentVersion() int
	// CreateStream compiles the complete migration stage chain for one decoded source artifact.
	CreateStream(header Header, inheritedEventCount OptionalCount, context MigrationContext) (MigrationStream, error)
	// MigrateHeader converts only a supported header to the current logical representation.
	MigrateHeader(header Header) (Header, error)
}

// Recovery is the physical-row failure policy selected once for one restore.
type Recovery string

// Recovery policies.
const (
	RecoveryStrict      Recovery = "strict"
	RecoveryRecoverable Recovery = "recoverable"
)

// Codec is a pure physical JSON codec for one Session version's supported representations.
type Codec interface {
	Version() int
	// DecodeHeader decodes one physical header into body-independent logical metadata.
	DecodeHeader(value Value) (Header, error)
	// CreateDecoder creates one row-at-a-time decoder with an explicit failure policy.
	CreateDecoder(headerValue Value, recovery Recovery) (ArtifactDecoder, error)
}

// ArtifactDecoder is the stateful physical-row decoder used by streaming persistence restores.
type ArtifactDecoder interface {
	Header() Header
	// HeaderInheritedEventCount is the inherited cut known before body decoding; current formats may derive it at EOF.
	HeaderInheritedEventCount() OptionalCount
	// DecodeRow decodes one physical row and synchronously emits its events or compact run.
	DecodeRow(rowValue Value, context MigrationContext) error
	// Finish finishes row validation and returns the exact inherited cut.
	Finish(context MigrationContext) (int, error)
}

// CurrentEncoder is the stateless physical record encoder for the installed current format.
type CurrentEncoder interface {
	// EncodeHeader encodes the physical header record for one current artifact.
	EncodeHeader(header Header, inheritedEventCount int) (*Object, error)
	// EncodeEvent encodes one current logical event as one physical record.
	EncodeEvent(event Event) (*Object, error)
}

// EventRun is a codec-owned compact run that adjacent migrations may consume without expanding.
type EventRun interface {
	RunType() string
	FirstSeq() int
	EventCount() int
	// Expand expands the run for a migration that has no direct handler.
	Expand() iter.Seq[Event]
}

// MigrationContext is the synchronous output channel owned by a compiled migration stream.
type MigrationContext interface {
	// EmitEvent delivers one settled event to the next stage before returning.
	EmitEvent(event Event) error
	// EmitRun delivers one compact event run to the next stage before returning.
	EmitRun(run EventRun) error
}

// MigrationStage is a stateful adjacent migration stage used by streaming persistence restores.
type MigrationStage interface {
	// HeaderInheritedEventCount is the target inherited cut when it is unchanged and known before EOF.
	HeaderInheritedEventCount() OptionalCount
	// TransformEvent transforms one source event and synchronously emits every settled target item.
	TransformEvent(event Event, context MigrationContext) error
	// TransformRun transforms one compact source run without requiring an intermediate expansion array.
	TransformRun(run EventRun, context MigrationContext) error
	// Finish emits trailing target items and returns the exact target inherited cut.
	Finish(context MigrationContext) (int, error)
}

// MigrationStream is one composed migration chain that emits settled current events to its owner.
type MigrationStream interface {
	MigrationContext
	Header() Header
	// Finish settles all migration stages and returns the exact current inherited cut.
	Finish() (int, error)
}

// HeaderReadStatus classifies a header-only read.
type HeaderReadStatus string

// Header read statuses.
const (
	HeaderCurrent           HeaderReadStatus = "current"
	HeaderMigrationRequired HeaderReadStatus = "migration-required"
	HeaderUnsupported       HeaderReadStatus = "unsupported"
	HeaderMalformed         HeaderReadStatus = "malformed"
)

// HeaderReadResult is the header-only classification that never inspects event rows.
type HeaderReadResult struct {
	Status HeaderReadStatus
	// StoredVersion is absent (HasStoredVersion false) only for some malformed headers.
	StoredVersion    int
	HasStoredVersion bool
	TargetVersion    int
	// Header is the latest logical header (current / migration-required only).
	Header Header
	// Reason explains unsupported / malformed results.
	Reason string
}

// CatalogOptions are the inputs for a build-static physical codec and migration catalog.
type CatalogOptions struct {
	ChainOptions
	Codecs []Codec
	// RestoreCurrent restores and validates a complete current artifact.
	RestoreCurrent func(artifact *Artifact) (*Artifact, error)
	// CurrentEncoder encodes current records without materializing an artifact-sized row array.
	CurrentEncoder CurrentEncoder
	// RestoreTransformedCurrent validates an exclusively owned transformed artifact without copying it.
	RestoreTransformedCurrent func(artifact *Artifact) (*Artifact, error)
}

// Validation selects the restore validation policy.
type Validation string

// Validation policies.
const (
	// ValidationTransformed applies released current-format validation only after migration;
	// current input receives only codec validation.
	ValidationTransformed Validation = "transformed"
	// ValidationCurrent applies all installed current-format validation.
	ValidationCurrent Validation = "current"
)

// RestoreOptions are the policies applied by one physical-row restore.
type RestoreOptions struct {
	Recovery   Recovery
	Validation Validation
}

// Catalog is the build-static physical dispatch and adjacent migration catalog.
type Catalog interface {
	CurrentVersion() int
	// ReadHeader classifies and translates one header without reading event rows.
	ReadHeader(headerValue Value) HeaderReadResult
	// CreateRestore creates one single-pass physical-row restore into current logical events.
	CreateRestore(headerValue Value, options RestoreOptions) (Restore, error)
	// EncodeCurrentHeader encodes one current physical header record.
	EncodeCurrentHeader(header Header, inheritedEventCount int) (*Object, error)
	// EncodeCurrentEvent encodes one current physical event record.
	EncodeCurrentEvent(event Event) (*Object, error)
}

// Restore is one caller-owned physical-row restore whose final value is a current logical artifact.
type Restore interface {
	// Header is the current logical header available before body decoding.
	Header() Header
	// DecodeRow decodes one physical row in file order.
	DecodeRow(rowValue Value) error
	// Finish finishes every decoder and migration stage and returns the current artifact.
	Finish() (*Artifact, error)
}

// EventsValue converts an event slice into a JSON array value.
func EventsValue(events []Event) []Value {
	out := make([]Value, len(events))
	for i, e := range events {
		out[i] = e
	}
	return out
}
