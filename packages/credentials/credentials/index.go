// Port of DSH packages/credentials/credentials/src/index.ts.
//
// Service definition for the credential-reference capability seam
// (`ctx.credentials`). Settings and composition files carry references to
// secrets — environment-variable names — while providers own the actual values
// and their storage.

package credentials

import (
	"fmt"
	"os"
	"regexp"
	"strings"

	cordis "github.com/zeokeel/zeokeel-kernel"
)

// ServiceName is the Cordis service key of the seam.
const ServiceName = "credentials"

// Key resolves the mounted credential provider.
var Key = cordis.NewServiceKey[CredentialProvider](ServiceName)

var (
	refPattern        = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	keySegmentPattern = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)
)

// TypeError mirrors the JavaScript TypeError DSH throws for a malformed brand.
type TypeError struct{ Message string }

func (e *TypeError) Error() string { return e.Message }

// NewCredentialRef brands a raw string as a CredentialRef (DSH credentialRef).
func NewCredentialRef(value string) (CredentialRef, error) {
	if !IsCredentialRefName(value) {
		return "", &TypeError{fmt.Sprintf("credential ref %q must match %s", value, "/"+refPattern.String()+"/")}
	}
	return CredentialRef(value), nil
}

// IsCredentialRefName reports whether a raw string could name a reference.
func IsCredentialRefName(value string) bool { return refPattern.MatchString(value) }

// IsCredentialKeySegment reports whether a raw string could be a
// CredentialKey segment.
func IsCredentialKeySegment(value string) bool { return keySegmentPattern.MatchString(value) }

// NewCredentialKey brands a scope and an id as a CredentialKey (DSH
// credentialKey). Both segments must be lowercase hyphenated identifiers.
func NewCredentialKey(scope, id string) (CredentialKey, error) {
	for _, segment := range []string{scope, id} {
		if !keySegmentPattern.MatchString(segment) {
			return "", &TypeError{fmt.Sprintf("credential key segment %q must match %s", segment, "/"+keySegmentPattern.String()+"/")}
		}
	}
	return CredentialKey(scope + "/" + id), nil
}

// MustCredentialKey is NewCredentialKey for compile-time constants; it panics
// on a malformed segment.
func MustCredentialKey(scope, id string) CredentialKey {
	key, err := NewCredentialKey(scope, id)
	if err != nil {
		panic(err)
	}
	return key
}

// ParseCredentialKey brands a stored `<scope>/<id>` string as a CredentialKey.
func ParseCredentialKey(value string) (CredentialKey, error) {
	segments := strings.Split(value, "/")
	if len(segments) != 2 {
		return "", &TypeError{fmt.Sprintf("credential key %q must be \"<scope>/<id>\"", value)}
	}
	return NewCredentialKey(segments[0], segments[1])
}

// CredentialKeyScope returns the owning plugin's name for one key.
func CredentialKeyScope(key CredentialKey) string {
	text := string(key)
	return text[:max(strings.IndexByte(text, '/'), 0)]
}

// CredentialKeyID returns the owning plugin's own addressing unit for one key.
func CredentialKeyID(key CredentialKey) string {
	text := string(key)
	return text[strings.IndexByte(text, '/')+1:]
}

// ResolvedCredential is one resolved credential value and the source layer
// that supplied it.
type ResolvedCredential struct {
	// Value is the non-empty secret value.
	Value string `json:"value"`
	// Source is the provider-defined source layer id (the local provider uses
	// `env`, `file`, `project-env`, and `user-env`).
	Source string `json:"source"`
}

// CredentialRecordInfo holds presence and writability facts for one record.
type CredentialRecordInfo struct {
	Configured bool `json:"configured"`
	// Kind is the discriminant of the stored record; empty while none is stored.
	Kind     string `json:"kind,omitempty"`
	Writable bool   `json:"writable"`
}

// CredentialRecordEntry is one stored record's address and tag.
type CredentialRecordEntry struct {
	Key  CredentialKey `json:"key"`
	Kind string        `json:"kind"`
}

// RecordMutation receives the current record (nil while none is stored) and
// returns its replacement, or nil to leave the entry untouched.
type RecordMutation func(current *CredentialRecord) (*CredentialRecord, error)

// CredentialProvider is the abstract credential service over two key spaces
// (DSH abstract class CredentialProvider). DSH's async methods are synchronous
// here; failures are returned errors.
type CredentialProvider interface {
	// Resolve resolves one reference to its current value; nil while
	// unconfigured. Consumers re-resolve at each operation.
	Resolve(ref CredentialRef) (*ResolvedCredential, error)
	// Describe describes one reference without exposing the full value.
	Describe(ref CredentialRef) (CredentialInfo, error)
	// Set durably stores one non-empty value in the provider-managed source.
	Set(ref CredentialRef, value string) error
	// Unset removes one reference from the provider-managed source; removing
	// an absent reference is a no-op.
	Unset(ref CredentialRef) error
	// ReadRecord reads one stored record as its owner wrote it; nil while none
	// is stored.
	ReadRecord(key CredentialKey) (*CredentialRecord, error)
	// DescribeRecord describes one record without exposing its value.
	DescribeRecord(key CredentialKey) (CredentialRecordInfo, error)
	// ListRecords enumerates every stored record's address and tag.
	ListRecords() ([]CredentialRecordEntry, error)
	// ModifyRecord is the serialized read-modify-write over one record — the
	// only write path. mutate returning nil leaves the entry untouched; the
	// result is the record after the write, or the current one when mutate
	// declined.
	ModifyRecord(key CredentialKey, mutate RecordMutation) (*CredentialRecord, error)
	// DeleteRecord removes one record; removing an absent record is a no-op.
	DeleteRecord(key CredentialKey) error
}

// ResolveCredentialRef reads one reference's current value through the
// mounted credentials service, or through the launch environment when the
// composition mounts no service. A mounted service is authoritative, including
// when it holds no value. Empty values are absent; ok is false while
// unconfigured.
func ResolveCredentialRef(ctx cordis.Context, ref CredentialRef) (string, bool, error) {
	if provider, mounted := ctx.Get(Key); mounted && provider != nil {
		resolved, err := provider.Resolve(ref)
		if err != nil || resolved == nil {
			return "", false, err
		}
		return resolved.Value, true, nil
	}
	ambient, ok := launchEnvironment(string(ref))
	if !ok || ambient == "" {
		return "", false, nil
	}
	return ambient, true, nil
}

// CredentialRefConfigured reports whether a reference is configured without
// reading its value, through the same source ResolveCredentialRef reads.
func CredentialRefConfigured(ctx cordis.Context, ref CredentialRef) (bool, error) {
	if provider, mounted := ctx.Get(Key); mounted && provider != nil {
		info, err := provider.Describe(ref)
		return info.Configured, err
	}
	ambient, ok := launchEnvironment(string(ref))
	return ok && ambient != "", nil
}

// launchEnvironment is the process layer of DSH's launch environment
// (dsh-launch-environment is not ported; see PARITY.md). Tests replace it.
var launchEnvironment = os.LookupEnv

// Notifier is the contained fan-out providers call after a committed change
// (DSH CredentialProvider.notifyUpdated / notifyRecordUpdated). Embed it in a
// provider and set Ctx to the provider's plugin context.
type Notifier struct {
	Ctx cordis.Context
}

// NotifyUpdated emits `credentials/reference-updated`. Listener failures are
// contained and logged without changing the committed operation's outcome.
func (n Notifier) NotifyUpdated(ref CredentialRef) {
	n.fanOut(EventReferenceUpdated, string(ref), ref)
}

// NotifyRecordUpdated emits `credentials/record-updated` on the same terms.
func (n Notifier) NotifyRecordUpdated(key CredentialKey) {
	n.fanOut(EventRecordUpdated, string(key), key)
}

func (n Notifier) fanOut(event, subject string, value cordis.Value) {
	defer func() {
		if recovered := recover(); recovered != nil {
			n.warnListenerFailure(event, subject, recovered)
		}
	}()
	n.Ctx.Emit(event, value)
}

func (n Notifier) warnListenerFailure(event, subject string, failure any) {
	logger := n.Ctx.Logger()
	logger.Warn(fmt.Sprintf("credentials: a %s listener for %q failed", event, subject), nil)
	logger.Warn(fmt.Sprint(failure), nil)
}
