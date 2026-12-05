// Port of DSH packages/experimental/liveshare-protocol/src/tunnel-protocol.ts.
//
// The IPC frames between the owner host plugin and its one tunnel worker, plus
// the Relay wire frames.
//
// Wire parity notes:
//   - Numbers that DSH checks with Number.isSafeInteger are checked here with
//     SafeInteger.
//   - Frames and IPC values are marshalled with the member order DSH's object
//     literals use, because a socket frame's bytes are the protocol.
//   - `undefined` and `null` are distinct on this wire: every optional field is
//     a pointer plus a `Has…` flag where an explicit null is meaningful (a
//     request `body: null` is present, an absent body is not).

package liveshareprotocol

import (
	"encoding/json"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// ProtocolVersion is the Relay wire version; Host/worker IPC ships together and
// is not negotiated by this number (DSH LIVESHARE_PROTOCOL_VERSION).
const ProtocolVersion = 1

// Capabilities are the optional behaviors this build offers the Relay, beyond
// the frames themselves (DSH LIVESHARE_CAPABILITIES). A peer that declares none
// is a build older than this one.
var Capabilities = []string{
	"session-mode",
	"fork",
	"acl-subjects",
	"expiry",
	"owner-credential",
	"scoped-rpc-response",
	"unsupported-frame-refusal",
	"share-access-state",
	"actor-credential",
	"direct-connection",
}

// OwnerPlatforms are the operating systems an owner may report at registration
// (DSH LIVESHARE_OWNER_PLATFORMS). A fixed vocabulary rather than free text.
var OwnerPlatforms = []string{"macos", "windows", "linux"}

// Share access modes and session tiers, as the protocol vocabulary spells them.
const (
	AccessModeOpen     = "open"
	AccessModeSelected = "selected"
	SessionModeView    = "view"
	SessionModeWrite   = "write"
	ConnectionRelay    = "relay"
	ConnectionDirect   = "direct"
)

// SharePermissions is the permission facts a share publishes. The owner asks
// for them in TunnelShareSpec; the Relay commits them in
// ShareAccessStateFrame, and the committed frame is the authority.
type SharePermissions struct {
	AccessMode        string
	AllowedSubjectIDs []string
	// SessionMode is the tier; nil reads as `view`.
	SessionMode *string
	// AllowsFork is its own switch; nil means no forking.
	AllowsFork *bool
	// ExpiresAt is an ISO time after which the Relay denies viewers; nil means
	// the share never expires.
	ExpiresAt *string
}

// ShareConnection is how a viewer reaches the owner; nil reads as
// `{mode: 'relay'}`, today's only shape.
type ShareConnection struct {
	Mode string `json:"mode"`
}

// TunnelShareSpec is one share the owner host asks its gateway worker to carry
// to the Relay.
type TunnelShareSpec struct {
	SharePermissions
	Connection *ShareConnection
	ShareID    string
	SessionID  string
	// SessionTitle is display-only; the host refreshes it with the worker's
	// title reconciliation when the Session is renamed.
	SessionTitle string
	Relay        string
	GatewayToken string
	// OwnerProviderID and OwnerTenantID are the owner's deployment identity.
	OwnerProviderID  *string
	OwnerTenantID    *string
	OwnerDisplayName string
	// DshVersion is display-only: the owner's version on the Relay picker.
	DshVersion *string
	// Platform is display-only; nil means this owner reports no platform.
	Platform *string
	// OwnerInstanceID groups shares of the same owner instance on the Relay.
	OwnerInstanceID *string
	// OwnerCredential proves which logged-in subject publishes this share.
	OwnerCredential *string
}

// ShareRpcActor is the authenticated viewer identity the Relay asserts for one
// forwarded request.
type ShareRpcActor struct {
	ProviderID string
	// TenantID is the normalized, non-empty tenant the Relay's adapters store.
	TenantID    string
	SubjectID   string
	DisplayName *string
	Credential  *string
}

// ShareRpcFrame is one opaque viewer request the Relay routes to the owner
// gateway.
type ShareRpcFrame struct {
	ID   int64
	Body any
	// Actor is the viewer identity the Relay authenticated; it travels outside
	// the opaque body so the owner learns who is asking.
	Actor ShareRpcActor
}

// ShareRpcResFrame is the owner gateway's opaque answer to one routed viewer
// request.
type ShareRpcResFrame struct {
	ID     int64
	Status int
	Body   any
	// HasBody distinguishes an absent body from an explicit null.
	HasBody bool
}

// ShareRpcCancelFrame cancels one in-flight viewer request after its viewer
// went away.
type ShareRpcCancelFrame struct{ ID int64 }

// ShareAccessStateFrame is the committed Relay authority for one share, scoped
// to the socket carrying it. It carries no RPC id: it is a lifecycle frame.
type ShareAccessStateFrame struct {
	// Version is the monotonic durable Relay store revision.
	Version           int64
	AccessMode        string
	AllowedSubjectIDs []string
	SessionMode       string
	AllowsFork        *bool
	ExpiresAt         *string
}

// Frame is every frame exchanged between the Relay and one owner gateway.
type Frame interface {
	// FrameType is the wire `type` member.
	FrameType() string
	json.Marshaler
}

// FrameType implements Frame.
func (*ShareRpcFrame) FrameType() string { return "share-rpc" }

// FrameType implements Frame.
func (*ShareRpcResFrame) FrameType() string { return "share-rpc-res" }

// FrameType implements Frame.
func (*ShareRpcCancelFrame) FrameType() string { return "share-rpc-cancel" }

// FrameType implements Frame.
func (*ShareAccessStateFrame) FrameType() string { return "share-access-state" }

// RelayFrame is every frame the Relay can send.
type RelayFrame interface{ Frame }

// FrameSocket is the part of a socket SendFrame needs, satisfied by a
// WebSocket.
type FrameSocket interface {
	// ReadyState is the socket state; 1 is WebSocket.OPEN.
	ReadyState() int
	// Send writes one text frame.
	Send(data string) error
}

// socketOpen is `WebSocket.OPEN`, restated so this package carries no socket
// dependency.
const socketOpen = 1

// SendFrame sends one frame when the socket is open (DSH sendFrame).
func SendFrame(socket FrameSocket, frame Frame) error {
	if socket == nil || socket.ReadyState() != socketOpen {
		return nil
	}
	data, err := json.Marshal(frame)
	if err != nil {
		return err
	}
	return socket.Send(string(data))
}

// RawText decodes one WebSocket data frame: the message bytes are UTF-8 text
// (DSH rawText, which also accepts Buffer[] and ArrayBuffer; Go callers join
// chunks themselves).
func RawText(data []byte) string { return string(data) }

// ViewerRequestFields are the routing fields an opaque viewer request carries,
// for logging only (DSH viewerRequestFields).
type ViewerRequestFields struct {
	Op       string
	StreamID string
}

// ViewerRequestFieldsOf reads the two fields both hops need to correlate one
// read; every other field stays opaque.
func ViewerRequestFieldsOf(body any) ViewerRequestFields {
	record, ok := asRecord(body)
	if !ok {
		return ViewerRequestFields{Op: "unknown", StreamID: "-"}
	}
	fields := ViewerRequestFields{Op: "unknown", StreamID: "-"}
	if op, ok := record["op"].(string); ok {
		fields.Op = op
	}
	if id, ok := record["id"].(float64); ok {
		fields.StreamID = formatNumber(id)
	}
	return fields
}

// ParseGatewayFrame parses one gateway-to-Relay frame; unknown or malformed
// frames are dropped.
func ParseGatewayFrame(text string) (Frame, bool) {
	envelope, ok := decodeFrameEnvelope(text)
	if !ok {
		return nil, false
	}
	if kind, _ := envelope["type"].(string); kind == "share-rpc-res" {
		status, ok := safeInteger(envelope["status"])
		if !ok || status < 100 || status > 599 {
			return nil, false
		}
		frame := &ShareRpcResFrame{ID: mustInt(envelope["id"]), Status: int(status)}
		if body, present := envelope["body"]; present {
			frame.Body, frame.HasBody = body, true
		}
		return frame, true
	}
	return nil, false
}

// ParseRelayFrame parses one Relay-to-gateway frame; unknown or malformed frames
// are dropped.
func ParseRelayFrame(text string) (RelayFrame, bool) {
	var value any
	if err := json.Unmarshal([]byte(text), &value); err != nil {
		// Invalid wire JSON carries neither a lifecycle state nor an RPC.
		return nil, false
	}
	return parseRelayValue(value)
}

// parseRelayValue parses one already-decoded Relay-to-gateway value.
func parseRelayValue(value any) (RelayFrame, bool) {
	if state, ok := ParseShareAccessState(value); ok {
		return state, true
	}
	envelope, ok := frameEnvelope(value)
	if !ok {
		return nil, false
	}
	kind, _ := envelope["type"].(string)
	switch kind {
	case "share-rpc":
		body, present := envelope["body"]
		if !present {
			return nil, false
		}
		// A frame without the Relay's asserted actor is refused, so an owner
		// never sees a request whose caller it cannot attribute.
		actor, ok := asShareRpcActor(envelope["actor"])
		if !ok {
			return nil, false
		}
		return &ShareRpcFrame{ID: mustInt(envelope["id"]), Body: body, Actor: actor}, true
	case "share-rpc-cancel":
		return &ShareRpcCancelFrame{ID: mustInt(envelope["id"])}, true
	}
	return nil, false
}

// UnsupportedFrameRefusal is the refusal this build answers with when it reads a
// frame it cannot serve (DSH unsupportedFrameRefusal). ok is false when the
// frame is not one to answer.
func UnsupportedFrameRefusal(text string) (*ShareRpcResFrame, bool) {
	var value any
	if err := json.Unmarshal([]byte(text), &value); err != nil {
		// Text that is not JSON states no frame to answer.
		return nil, false
	}
	// A frame this build serves is not one to refuse.
	if _, served := parseRelayValue(value); served {
		return nil, false
	}
	envelope, ok := frameEnvelope(value)
	if !ok {
		return nil, false
	}
	kind, _ := envelope["type"].(string)
	if kind == "share-rpc" {
		// The Relay's own request frame carrying fields this build refuses.
		return &ShareRpcResFrame{ID: mustInt(envelope["id"]), Status: 400,
			Body: map[string]any{"error": "invalid-request"}, HasBody: true}, true
	}
	if kind == "share-rpc-res" || kind == "share-rpc-cancel" {
		return nil, false
	}
	if kind == "" {
		return nil, false
	}
	// A frame type this build does not know: the peer is newer, and saying so
	// is what lets the Relay report a version mismatch instead of holding the
	// read.
	return &ShareRpcResFrame{ID: mustInt(envelope["id"]), Status: 501,
		Body: map[string]any{"error": "unsupported-frame"}, HasBody: true}, true
}

// RejectedCommandShareID names the share one rejected IPC command was about, so
// its host learns the command was refused (DSH rejectedCommandShareId).
func RejectedCommandShareID(value any) (string, bool) {
	record, ok := asRecord(value)
	if !ok {
		return "", false
	}
	if shareID, ok := record["shareId"].(string); ok && shareID != "" {
		return shareID, true
	}
	share, ok := asRecord(record["share"])
	if !ok {
		return "", false
	}
	shareID, ok := share["shareId"].(string)
	if !ok || shareID == "" {
		return "", false
	}
	return shareID, true
}

// TunnelWorkerCommand is one host-to-worker IPC command (DSH
// TunnelWorkerCommand's union, with Type naming the member).
type TunnelWorkerCommand struct {
	// Type is "add-share", "remove-share", "share-rpc-response" or "shutdown".
	Type              string
	RegistrationToken string
	Share             *TunnelShareSpec
	Token             string
	ID                int64
	ShareID           string
	Status            int
	Body              any
	HasBody           bool
}

// ParseTunnelWorkerCommand parses one host-to-worker IPC command; unknown or
// malformed commands are dropped. The worker and its host run in separate
// processes, so every field the worker reads is checked here rather than
// asserted.
func ParseTunnelWorkerCommand(value any) (TunnelWorkerCommand, bool) {
	record, ok := asRecord(value)
	if !ok {
		return TunnelWorkerCommand{}, false
	}
	kind, _ := record["type"].(string)
	switch kind {
	case "shutdown":
		return TunnelWorkerCommand{Type: "shutdown"}, true
	case "remove-share":
		shareID, ok := nonEmpty(record["shareId"])
		if !ok {
			return TunnelWorkerCommand{}, false
		}
		return TunnelWorkerCommand{Type: "remove-share", ShareID: shareID}, true
	case "add-share":
		token, ok := asRegistrationToken(record["registrationToken"])
		if !ok {
			return TunnelWorkerCommand{}, false
		}
		spec, ok := asTunnelShareSpec(record["share"])
		if !ok {
			return TunnelWorkerCommand{}, false
		}
		return TunnelWorkerCommand{Type: "add-share", RegistrationToken: token, Share: spec}, true
	case "share-rpc-response":
		identity, ok := asTunnelRequestIdentity(record)
		if !ok {
			return TunnelWorkerCommand{}, false
		}
		status, ok := safeInteger(record["status"])
		if !ok || status < 100 || status > 599 {
			return TunnelWorkerCommand{}, false
		}
		command := TunnelWorkerCommand{Type: "share-rpc-response", RegistrationToken: identity.registrationToken,
			Token: identity.token, ID: identity.id, ShareID: identity.shareID, Status: int(status)}
		if body, present := record["body"]; present {
			command.Body, command.HasBody = body, true
		}
		return command, true
	}
	return TunnelWorkerCommand{}, false
}

// TunnelWorkerEvent is one worker-to-host IPC event (DSH TunnelWorkerEvent's
// union, with Type naming the member).
type TunnelWorkerEvent struct {
	// Type is "ready", "share-connected", "share-closed", "share-access-state",
	// "share-error", "share-rpc-cancel" or "share-rpc-request".
	Type              string
	RegistrationToken string
	ShareID           string
	Token             string
	ID                int64
	Message           string
	ReconnectStopped  bool
	Body              any
	Actor             ShareRpcActor
	State             *ShareAccessStateFrame
}

// ParseTunnelWorkerEvent parses one worker-to-host IPC event; unknown or
// malformed events are dropped.
func ParseTunnelWorkerEvent(value any) (TunnelWorkerEvent, bool) {
	record, ok := asRecord(value)
	if !ok {
		return TunnelWorkerEvent{}, false
	}
	kind, _ := record["type"].(string)
	switch kind {
	case "ready":
		return TunnelWorkerEvent{Type: "ready"}, true
	case "share-connected", "share-closed":
		identity, ok := asTunnelRegistrationIdentity(record)
		if !ok {
			return TunnelWorkerEvent{}, false
		}
		return TunnelWorkerEvent{Type: kind, RegistrationToken: identity.registrationToken, ShareID: identity.shareID}, true
	case "share-access-state":
		state, ok := ParseShareAccessState(record)
		if !ok {
			return TunnelWorkerEvent{}, false
		}
		identity, ok := asTunnelRegistrationIdentity(record)
		if !ok {
			return TunnelWorkerEvent{}, false
		}
		return TunnelWorkerEvent{Type: kind, RegistrationToken: identity.registrationToken, ShareID: identity.shareID, State: state}, true
	case "share-error":
		identity, ok := asTunnelRegistrationIdentity(record)
		if !ok {
			return TunnelWorkerEvent{}, false
		}
		message, ok := record["message"].(string)
		if !ok {
			return TunnelWorkerEvent{}, false
		}
		stopped := false
		if raw, present := record["reconnectStopped"]; present {
			value, isBool := raw.(bool)
			if !isBool || !value {
				return TunnelWorkerEvent{}, false
			}
			stopped = true
		}
		return TunnelWorkerEvent{Type: kind, RegistrationToken: identity.registrationToken, ShareID: identity.shareID,
			Message: message, ReconnectStopped: stopped}, true
	case "share-rpc-cancel":
		identity, ok := asTunnelRequestIdentity(record)
		if !ok {
			return TunnelWorkerEvent{}, false
		}
		return TunnelWorkerEvent{Type: kind, RegistrationToken: identity.registrationToken, Token: identity.token,
			ID: identity.id, ShareID: identity.shareID}, true
	case "share-rpc-request":
		identity, ok := asTunnelRequestIdentity(record)
		if !ok {
			return TunnelWorkerEvent{}, false
		}
		body, present := record["body"]
		if !present {
			return TunnelWorkerEvent{}, false
		}
		actor, ok := asShareRpcActor(record["actor"])
		if !ok {
			return TunnelWorkerEvent{}, false
		}
		return TunnelWorkerEvent{Type: kind, RegistrationToken: identity.registrationToken, Token: identity.token,
			ID: identity.id, ShareID: identity.shareID, Body: body, Actor: actor}, true
	}
	return TunnelWorkerEvent{}, false
}

// ParseShareAccessState validates a committed Relay authority snapshot at wire,
// IPC, or authenticated HTTP ingress (DSH parseShareAccessState).
func ParseShareAccessState(value any) (*ShareAccessStateFrame, bool) {
	record, ok := asRecord(value)
	if !ok {
		return nil, false
	}
	if kind, _ := record["type"].(string); kind != "share-access-state" {
		return nil, false
	}
	version, ok := safeInteger(record["version"])
	if !ok || version < 0 {
		return nil, false
	}
	accessMode, _ := record["accessMode"].(string)
	if accessMode != AccessModeOpen && accessMode != AccessModeSelected {
		return nil, false
	}
	subjects, ok := subjectIDs(record["allowedSubjectIds"])
	if !ok {
		return nil, false
	}
	sessionMode, _ := record["sessionMode"].(string)
	if sessionMode != SessionModeView && sessionMode != SessionModeWrite {
		return nil, false
	}
	frame := &ShareAccessStateFrame{Version: int64(version), AccessMode: accessMode,
		AllowedSubjectIDs: subjects, SessionMode: sessionMode}
	if raw, present := record["allowsFork"]; present {
		value, isBool := raw.(bool)
		if !isBool {
			return nil, false
		}
		frame.AllowsFork = &value
	}
	if raw, present := record["expiresAt"]; present {
		text, isString := raw.(string)
		if !isString || !isParseableDate(text) {
			return nil, false
		}
		frame.ExpiresAt = &text
	}
	return frame, true
}

// --- marshalling (DSH object-literal member order) ---

type objectWriter struct {
	out   strings.Builder
	first bool
}

func newObject(kind string) *objectWriter {
	writer := &objectWriter{first: true}
	writer.out.WriteByte('{')
	writer.member("type", mustJSON(kind))
	return writer
}

func (w *objectWriter) member(key string, value []byte) {
	if !w.first {
		w.out.WriteByte(',')
	}
	w.first = false
	w.out.Write(mustJSON(key))
	w.out.WriteByte(':')
	w.out.Write(value)
}

func (w *objectWriter) optional(key string, value []byte, present bool) {
	if present {
		w.member(key, value)
	}
}

func (w *objectWriter) optionalString(key string, value *string) {
	if value != nil {
		w.member(key, mustJSON(*value))
	}
}

func (w *objectWriter) optionalBool(key string, value *bool) {
	if value != nil {
		w.member(key, mustJSON(*value))
	}
}

func (w *objectWriter) finish() []byte {
	w.out.WriteByte('}')
	return []byte(w.out.String())
}

func mustJSON(value any) []byte {
	encoded, err := json.Marshal(value)
	if err != nil {
		return []byte("null")
	}
	return encoded
}

// MarshalJSON implements json.Marshaler with DSH's member order:
// `{ type, id, body, actor }`.
func (f *ShareRpcFrame) MarshalJSON() ([]byte, error) {
	w := newObject(f.FrameType())
	w.member("id", mustJSON(f.ID))
	w.member("body", mustJSON(f.Body))
	w.member("actor", marshalActor(f.Actor))
	return w.finish(), nil
}

// MarshalJSON writes `{ type, id, status, body? }`.
func (f *ShareRpcResFrame) MarshalJSON() ([]byte, error) {
	w := newObject(f.FrameType())
	w.member("id", mustJSON(f.ID))
	w.member("status", mustJSON(f.Status))
	w.optional("body", mustJSON(f.Body), f.HasBody)
	return w.finish(), nil
}

// MarshalJSON writes `{ type, id }`.
func (f *ShareRpcCancelFrame) MarshalJSON() ([]byte, error) {
	w := newObject(f.FrameType())
	w.member("id", mustJSON(f.ID))
	return w.finish(), nil
}

// MarshalJSON writes
// `{ type, version, accessMode, allowedSubjectIds, sessionMode, allowsFork?, expiresAt? }`.
func (f *ShareAccessStateFrame) MarshalJSON() ([]byte, error) {
	w := newObject(f.FrameType())
	w.member("version", mustJSON(f.Version))
	w.member("accessMode", mustJSON(f.AccessMode))
	w.member("allowedSubjectIds", mustJSON(nonNilStrings(f.AllowedSubjectIDs)))
	w.member("sessionMode", mustJSON(f.SessionMode))
	w.optionalBool("allowsFork", f.AllowsFork)
	w.optionalString("expiresAt", f.ExpiresAt)
	return w.finish(), nil
}

// marshalActor writes the asserted actor in DSH's order.
func marshalActor(actor ShareRpcActor) []byte {
	w := &objectWriter{first: true}
	w.out.WriteByte('{')
	w.member("providerId", mustJSON(actor.ProviderID))
	w.member("tenantId", mustJSON(actor.TenantID))
	w.member("subjectId", mustJSON(actor.SubjectID))
	w.optionalString("displayName", actor.DisplayName)
	w.optionalString("credential", actor.Credential)
	return w.finish()
}

// MarshalShareSpec writes one share spec in the order the owner host builds it
// (host/tunnel-supervision.ts `shareSpec` + `ownerIdentityRow`), with the two
// switches the host always states.
func MarshalShareSpec(spec *TunnelShareSpec) []byte {
	return marshalShareSpec(spec, true)
}

// marshalShareSpec writes one share spec. alwaysSwitches states whether the
// host's own builder (which always sets both switches) produced it; a spec the
// IPC parser normalized keeps an absent switch absent, as DSH's spread does.
func marshalShareSpec(spec *TunnelShareSpec, alwaysSwitches bool) []byte {
	w := &objectWriter{first: true}
	w.out.WriteByte('{')
	w.member("shareId", mustJSON(spec.ShareID))
	w.member("sessionId", mustJSON(spec.SessionID))
	w.member("sessionTitle", mustJSON(spec.SessionTitle))
	w.member("accessMode", mustJSON(spec.AccessMode))
	w.member("relay", mustJSON(spec.Relay))
	w.member("gatewayToken", mustJSON(spec.GatewayToken))
	w.optionalString("ownerCredential", spec.OwnerCredential)
	w.optionalString("ownerProviderId", spec.OwnerProviderID)
	w.optionalString("ownerTenantId", spec.OwnerTenantID)
	w.member("ownerDisplayName", mustJSON(spec.OwnerDisplayName))
	w.optionalString("dshVersion", spec.DshVersion)
	w.optionalString("platform", spec.Platform)
	w.optionalString("ownerInstanceId", spec.OwnerInstanceID)
	w.member("allowedSubjectIds", mustJSON(nonNilStrings(spec.AllowedSubjectIDs)))
	w.optionalString("expiresAt", spec.ExpiresAt)
	if alwaysSwitches {
		w.member("allowsFork", mustJSON(spec.AllowsFork != nil && *spec.AllowsFork))
		w.member("sessionMode", mustJSON(sessionModeOf(spec)))
	} else {
		w.optionalBool("allowsFork", spec.AllowsFork)
		w.optionalString("sessionMode", spec.SessionMode)
	}
	w.member("connection", mustJSON(connectionOf(spec)))
	return w.finish()
}

func sessionModeOf(spec *TunnelShareSpec) string {
	if spec.SessionMode == nil {
		return SessionModeView
	}
	return *spec.SessionMode
}

func connectionOf(spec *TunnelShareSpec) ShareConnection {
	if spec.Connection == nil {
		return ShareConnection{Mode: ConnectionRelay}
	}
	return *spec.Connection
}

// MarshalJSON implements json.Marshaler for one host-to-worker command.
func (c TunnelWorkerCommand) MarshalJSON() ([]byte, error) {
	w := newObject(c.Type)
	switch c.Type {
	case "add-share":
		w.member("registrationToken", mustJSON(c.RegistrationToken))
		w.member("share", marshalShareSpec(c.Share, false))
	case "remove-share":
		w.member("shareId", mustJSON(c.ShareID))
	case "share-rpc-response":
		w.member("registrationToken", mustJSON(c.RegistrationToken))
		w.member("token", mustJSON(c.Token))
		w.member("id", mustJSON(c.ID))
		w.member("shareId", mustJSON(c.ShareID))
		w.member("status", mustJSON(c.Status))
		w.optional("body", mustJSON(c.Body), c.HasBody)
	}
	return w.finish(), nil
}

// MarshalJSON implements json.Marshaler for one worker-to-host event.
func (e TunnelWorkerEvent) MarshalJSON() ([]byte, error) {
	switch e.Type {
	case "share-access-state":
		// The committed snapshot's own fields come first, then the IPC identity.
		w := newObject(e.Type)
		w.member("version", mustJSON(e.State.Version))
		w.member("accessMode", mustJSON(e.State.AccessMode))
		w.member("allowedSubjectIds", mustJSON(nonNilStrings(e.State.AllowedSubjectIDs)))
		w.member("sessionMode", mustJSON(e.State.SessionMode))
		w.optionalBool("allowsFork", e.State.AllowsFork)
		w.optionalString("expiresAt", e.State.ExpiresAt)
		w.member("registrationToken", mustJSON(e.RegistrationToken))
		w.member("shareId", mustJSON(e.ShareID))
		return w.finish(), nil
	}
	w := newObject(e.Type)
	switch e.Type {
	case "share-connected", "share-closed":
		w.member("registrationToken", mustJSON(e.RegistrationToken))
		w.member("shareId", mustJSON(e.ShareID))
	case "share-error":
		w.member("registrationToken", mustJSON(e.RegistrationToken))
		w.member("shareId", mustJSON(e.ShareID))
		w.member("message", mustJSON(e.Message))
		w.optional("reconnectStopped", mustJSON(true), e.ReconnectStopped)
	case "share-rpc-cancel":
		w.member("registrationToken", mustJSON(e.RegistrationToken))
		w.member("token", mustJSON(e.Token))
		w.member("id", mustJSON(e.ID))
		w.member("shareId", mustJSON(e.ShareID))
	case "share-rpc-request":
		w.member("registrationToken", mustJSON(e.RegistrationToken))
		w.member("token", mustJSON(e.Token))
		w.member("id", mustJSON(e.ID))
		w.member("shareId", mustJSON(e.ShareID))
		w.member("body", mustJSON(e.Body))
		w.member("actor", marshalActor(e.Actor))
	}
	return w.finish(), nil
}

// --- validation helpers ---

var (
	registrationTokenPattern = regexp.MustCompile(`(?i)^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)
	// datePatterns are the ISO-8601 spellings Date.parse reads in this
	// protocol; the legacy Date.parse grammar is not reproduced (PARITY).
	datePatterns = []string{time.RFC3339Nano, time.RFC3339, "2006-01-02T15:04:05.999999999", "2006-01-02T15:04:05",
		"2006-01-02 15:04:05", "2006-01-02"}
)

func asRegistrationToken(value any) (string, bool) {
	text, ok := value.(string)
	if !ok || !registrationTokenPattern.MatchString(text) {
		return "", false
	}
	return text, true
}

type tunnelIdentity struct {
	registrationToken string
	shareID           string
}

func asTunnelRegistrationIdentity(record map[string]any) (tunnelIdentity, bool) {
	token, ok := asRegistrationToken(record["registrationToken"])
	if !ok {
		return tunnelIdentity{}, false
	}
	shareID, ok := nonEmpty(record["shareId"])
	if !ok {
		return tunnelIdentity{}, false
	}
	return tunnelIdentity{registrationToken: token, shareID: shareID}, true
}

type tunnelRequestIdentity struct {
	tunnelIdentity
	token string
	id    int64
}

func asTunnelRequestIdentity(record map[string]any) (tunnelRequestIdentity, bool) {
	identity, ok := asTunnelRegistrationIdentity(record)
	if !ok {
		return tunnelRequestIdentity{}, false
	}
	token, ok := nonEmpty(record["token"])
	if !ok {
		return tunnelRequestIdentity{}, false
	}
	id, ok := safeInteger(record["id"])
	if !ok || id <= 0 {
		return tunnelRequestIdentity{}, false
	}
	return tunnelRequestIdentity{tunnelIdentity: identity, token: token, id: int64(id)}, true
}

func asTunnelShareSpec(value any) (*TunnelShareSpec, bool) {
	record, ok := asRecord(value)
	if !ok {
		return nil, false
	}
	shareID, ok := nonEmpty(record["shareId"])
	if !ok {
		return nil, false
	}
	sessionID, ok := record["sessionId"].(string)
	if !ok {
		return nil, false
	}
	title, ok := record["sessionTitle"].(string)
	if !ok {
		return nil, false
	}
	accessMode, _ := record["accessMode"].(string)
	if accessMode != AccessModeOpen && accessMode != AccessModeSelected {
		return nil, false
	}
	relay, ok := record["relay"].(string)
	if !ok {
		return nil, false
	}
	gatewayToken, ok := record["gatewayToken"].(string)
	if !ok {
		return nil, false
	}
	ownerDisplayName, ok := record["ownerDisplayName"].(string)
	if !ok {
		return nil, false
	}
	spec := &TunnelShareSpec{ShareID: shareID, SessionID: sessionID, SessionTitle: title,
		AccessMode: accessMode, Relay: relay, GatewayToken: gatewayToken, OwnerDisplayName: ownerDisplayName}
	optionalStrings := []struct {
		key    string
		target **string
	}{
		{"ownerProviderId", &spec.OwnerProviderID},
		{"ownerTenantId", &spec.OwnerTenantID},
		{"dshVersion", &spec.DshVersion},
		{"ownerInstanceId", &spec.OwnerInstanceID},
		{"ownerCredential", &spec.OwnerCredential},
		{"expiresAt", &spec.ExpiresAt},
	}
	for _, field := range optionalStrings {
		raw, present := record[field.key]
		if !present {
			continue
		}
		text, ok := raw.(string)
		if !ok {
			return nil, false
		}
		if field.key == "expiresAt" && !isParseableDate(text) {
			return nil, false
		}
		value := text
		*field.target = &value
	}
	if raw, present := record["platform"]; present {
		text, ok := raw.(string)
		if !ok || !isOwnerPlatform(text) {
			return nil, false
		}
		spec.Platform = &text
	}
	if raw, present := record["allowsFork"]; present {
		value, ok := raw.(bool)
		if !ok {
			return nil, false
		}
		spec.AllowsFork = &value
	}
	if raw, present := record["sessionMode"]; present {
		text, ok := raw.(string)
		if !ok || (text != SessionModeView && text != SessionModeWrite) {
			return nil, false
		}
		spec.SessionMode = &text
	}
	connection := ShareConnection{Mode: ConnectionRelay}
	if raw, present := record["connection"]; present {
		connectionRecord, ok := asRecord(raw)
		if !ok {
			return nil, false
		}
		mode, _ := connectionRecord["mode"].(string)
		if mode != ConnectionRelay && mode != ConnectionDirect {
			return nil, false
		}
		connection.Mode = mode
	}
	spec.Connection = &connection
	subjects, ok := subjectIDs(record["allowedSubjectIds"])
	if !ok {
		return nil, false
	}
	spec.AllowedSubjectIDs = subjects
	return spec, true
}

func asShareRpcActor(value any) (ShareRpcActor, bool) {
	record, ok := asRecord(value)
	if !ok {
		return ShareRpcActor{}, false
	}
	providerID, ok := nonEmpty(record["providerId"])
	if !ok {
		return ShareRpcActor{}, false
	}
	tenantID, ok := nonEmpty(record["tenantId"])
	if !ok {
		return ShareRpcActor{}, false
	}
	subjectID, ok := nonEmpty(record["subjectId"])
	if !ok {
		return ShareRpcActor{}, false
	}
	actor := ShareRpcActor{ProviderID: providerID, TenantID: tenantID, SubjectID: subjectID}
	if raw, present := record["displayName"]; present {
		text, ok := nonEmpty(raw)
		if !ok {
			return ShareRpcActor{}, false
		}
		actor.DisplayName = &text
	}
	if raw, present := record["credential"]; present {
		text, ok := raw.(string)
		if !ok {
			return ShareRpcActor{}, false
		}
		actor.Credential = &text
	}
	return actor, true
}

func isOwnerPlatform(value string) bool {
	for _, platform := range OwnerPlatforms {
		if platform == value {
			return true
		}
	}
	return false
}

func subjectIDs(value any) ([]string, bool) {
	list, ok := value.([]any)
	if !ok {
		return nil, false
	}
	out := make([]string, 0, len(list))
	for _, entry := range list {
		text, ok := nonEmpty(entry)
		if !ok {
			return nil, false
		}
		out = append(out, text)
	}
	return out, true
}

func nonEmpty(value any) (string, bool) {
	text, ok := value.(string)
	if !ok || text == "" {
		return "", false
	}
	return text, true
}

func asRecord(value any) (map[string]any, bool) {
	record, ok := value.(map[string]any)
	return record, ok
}

// frameEnvelope reads the envelope every accepted frame carries from an
// already-decoded value (DSH frameEnvelope).
func frameEnvelope(value any) (map[string]any, bool) {
	record, ok := asRecord(value)
	if !ok {
		return nil, false
	}
	id, ok := safeInteger(record["id"])
	if !ok || id <= 0 {
		return nil, false
	}
	return record, true
}

// decodeFrameEnvelope decodes one raw frame's envelope: the JSON object and the
// request id every accepted frame carries.
func decodeFrameEnvelope(text string) (map[string]any, bool) {
	var value any
	if err := json.Unmarshal([]byte(text), &value); err != nil {
		return nil, false
	}
	return frameEnvelope(value)
}

// SafeInteger reports whether one decoded JSON number is a safe integer, the
// predicate Number.isSafeInteger applies to a frame id or status. It also
// answers for int values a Go caller constructs.
func SafeInteger(value any) (int64, bool) {
	switch number := value.(type) {
	case float64:
		if math.IsNaN(number) || math.IsInf(number, 0) || number != math.Trunc(number) {
			return 0, false
		}
		if math.Abs(number) > 1<<53-1 {
			return 0, false
		}
		return int64(number), true
	case int:
		return int64(number), true
	case int64:
		return number, true
	}
	return 0, false
}

func safeInteger(value any) (int64, bool) { return SafeInteger(value) }

func mustInt(value any) int64 {
	number, _ := safeInteger(value)
	return number
}

// isParseableDate reports whether one string is a time Date.parse would read as
// a finite instant.
func isParseableDate(text string) bool {
	for _, pattern := range datePatterns {
		if _, err := time.Parse(pattern, text); err == nil {
			return true
		}
	}
	return false
}

// formatNumber writes one JS number the way String(id) does for the ids the
// protocol carries (integers print without a fractional part).
func formatNumber(value float64) string {
	if value == math.Trunc(value) && math.Abs(value) < 1e21 {
		return strconv.FormatInt(int64(value), 10)
	}
	return strconv.FormatFloat(value, 'g', -1, 64)
}

// nonNilStrings keeps an empty JSON array rather than a JSON null.
func nonNilStrings(values []string) []string {
	if values == nil {
		return []string{}
	}
	return values
}
