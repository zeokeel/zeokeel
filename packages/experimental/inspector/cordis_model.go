// Port of DSH packages/experimental/inspector/src/shared/cordis/model.ts.
//
// Consumer-neutral Cordis runtime tree shared by non-CDP readers.

package inspector

import (
	"fmt"

	sessionformat "github.com/zeokeel/zeokeel/packages/session/session-format"
)

// CordisRuntimeTreeSchemaVersion is the current consumer-neutral tree version.
const CordisRuntimeTreeSchemaVersion = 0

// CordisTreeMaxDepth is the maximum nesting accepted from one realm snapshot.
const CordisTreeMaxDepth = 256

// CordisRuntimeSourceKind is the execution environment of one runtime.
type CordisRuntimeSourceKind = string

// CordisRuntimeSource is the consumer-visible identity of one Cordis realm.
type CordisRuntimeSource struct {
	// SourceID is the stable source identity.
	SourceID string
	// Kind is "host" or "client".
	Kind CordisRuntimeSourceKind
	// Label is the human-readable realm label.
	Label string
}

// Object renders the source in DSH field order.
func (s CordisRuntimeSource) Object() *sessionformat.Object {
	return sessionformat.NewObject("sourceId", s.SourceID, "kind", s.Kind, "label", s.Label)
}

// CordisRuntimeConnection is the availability of the realm behind a tree.
type CordisRuntimeConnection struct {
	// State is "connected" or "disconnected".
	State string
	// Reason explains a disconnection.
	Reason string
}

// Object renders the connection in DSH field order.
func (c CordisRuntimeConnection) Object() *sessionformat.Object {
	if c.State == "connected" {
		return sessionformat.NewObject("state", "connected")
	}
	return sessionformat.NewObject("state", "disconnected", "reason", c.Reason)
}

// CordisRuntimeContext is one Context in a consumer-neutral tree.
type CordisRuntimeContext struct {
	// Children are the nested Fibers and Contexts.
	Children []CordisRuntimeNode
}

// CordisRuntimeFiber is one Fiber and its owned Context.
type CordisRuntimeFiber struct {
	// UID is the Fiber registry uid.
	UID int64
	// Context is the single owned Context.
	Context CordisRuntimeContext
}

// CordisRuntimeNode is one semantic Cordis runtime node; exactly one field is
// meaningful (Kind selects it).
type CordisRuntimeNode struct {
	// Kind is "context" or "fiber".
	Kind string
	// Context is set for "context".
	Context *CordisRuntimeContext
	// Fiber is set for "fiber".
	Fiber *CordisRuntimeFiber
}

// Object renders the node in DSH field order.
func (n CordisRuntimeNode) Object() *sessionformat.Object {
	if n.Kind == "fiber" {
		return sessionformat.NewObject("kind", "fiber", "uid", n.Fiber.UID,
			"children", []sessionformat.Value{n.Fiber.Context.Object()})
	}
	if n.Context == nil {
		return sessionformat.NewObject("kind", "context", "children", []sessionformat.Value{})
	}
	return n.Context.Object()
}

// Object renders the context in DSH field order.
func (c CordisRuntimeContext) Object() *sessionformat.Object {
	return sessionformat.NewObject("kind", "context", "children", c.children())
}

func (c CordisRuntimeContext) children() []sessionformat.Value {
	items := make([]sessionformat.Value, len(c.Children))
	for index, child := range c.Children {
		items[index] = child.Object()
	}
	return items
}

// CordisRuntimeRealm is the latest retained topology of one Cordis realm.
type CordisRuntimeRealm struct {
	// Source identifies the realm.
	Source CordisRuntimeSource
	// Connection is the realm's availability.
	Connection CordisRuntimeConnection
	// Revision counts committed snapshots.
	Revision int64
	// Truncated reports a bounded snapshot.
	Truncated bool
	// Root is the realm's root Context.
	Root CordisRuntimeContext
}

// Object renders the realm in DSH field order.
func (r CordisRuntimeRealm) Object() *sessionformat.Object {
	return sessionformat.NewObject(
		"source", r.Source.Object(),
		"connection", r.Connection.Object(),
		"revision", r.Revision,
		"truncated", r.Truncated,
		"root", r.Root.Object(),
	)
}

// CordisRuntimeTree is the latest Host and Client topology without routing or
// CDP identifiers.
type CordisRuntimeTree struct {
	// Host is the Host realm, or nil while it is unavailable.
	Host *CordisRuntimeRealm
	// Clients are the connected Client realms in admission order.
	Clients []CordisRuntimeRealm
}

// Object renders the tree in DSH field order.
func (t CordisRuntimeTree) Object() *sessionformat.Object {
	var host sessionformat.Value
	if t.Host != nil {
		host = t.Host.Object()
	}
	clients := make([]sessionformat.Value, len(t.Clients))
	for index, client := range t.Clients {
		clients[index] = client.Object()
	}
	return sessionformat.NewObject(
		"schemaVersion", CordisRuntimeTreeSchemaVersion,
		"host", host,
		"clients", clients,
	)
}

// ParseCordisRuntimeTree decodes a consumer-neutral tree received across an
// Inspector transport.
func ParseCordisRuntimeTree(value sessionformat.Value) (CordisRuntimeTree, error) {
	record, err := ExactObject(value, []string{"schemaVersion", "host", "clients"}, "Cordis runtime tree")
	if err != nil {
		return CordisRuntimeTree{}, err
	}
	version, _ := record.Get("schemaVersion")
	clientsValue, _ := record.Get("clients")
	clients, clientsOK := clientsValue.([]any)
	if version != float64(CordisRuntimeTreeSchemaVersion) || !clientsOK {
		return CordisRuntimeTree{}, protocolError("invalid Cordis runtime tree")
	}
	tree := CordisRuntimeTree{}
	hostValue, _ := record.Get("host")
	if hostValue != nil {
		host, err := parseCordisRuntimeRealm(hostValue, "host")
		if err != nil {
			return CordisRuntimeTree{}, err
		}
		tree.Host = &host
	}
	tree.Clients = make([]CordisRuntimeRealm, len(clients))
	for index, client := range clients {
		realm, err := parseCordisRuntimeRealm(client, "client")
		if err != nil {
			return CordisRuntimeTree{}, err
		}
		tree.Clients[index] = realm
	}
	seen := map[string]struct{}{}
	realms := tree.Clients
	if tree.Host != nil {
		realms = append([]CordisRuntimeRealm{*tree.Host}, tree.Clients...)
	}
	for _, realm := range realms {
		if _, repeated := seen[realm.Source.SourceID]; repeated {
			return CordisRuntimeTree{}, protocolError("Cordis runtime tree repeats a sourceId")
		}
		seen[realm.Source.SourceID] = struct{}{}
	}
	return tree, nil
}

func parseCordisRuntimeRealm(value sessionformat.Value, kind CordisRuntimeSourceKind) (CordisRuntimeRealm, error) {
	record, err := ExactObject(value, []string{"source", "connection", "revision", "truncated", "root"}, "Cordis runtime realm")
	if err != nil {
		return CordisRuntimeRealm{}, err
	}
	source, err := ExactObject(record.At("source"), []string{"sourceId", "kind", "label"}, "Cordis runtime source")
	if err != nil {
		return CordisRuntimeRealm{}, err
	}
	sourceKind, _ := source.Get("kind")
	label, _ := source.Get("label")
	labelText, labelOK := label.(string)
	if sourceKind != kind || !labelOK {
		return CordisRuntimeRealm{}, protocolError(fmt.Sprintf("invalid %s Cordis runtime source", kind))
	}
	if length := UTF16Length(labelText); length == 0 || length > 256 {
		return CordisRuntimeRealm{}, protocolError(fmt.Sprintf("invalid %s Cordis runtime source", kind))
	}
	revision, err := naturalProtocol(record.At("revision"), "revision", false)
	if err != nil {
		return CordisRuntimeRealm{}, protocolError("invalid Cordis runtime realm header")
	}
	truncated, truncatedOK := record.At("truncated").(bool)
	if !truncatedOK {
		return CordisRuntimeRealm{}, protocolError("invalid Cordis runtime realm header")
	}
	sourceID, err := WireID[struct{ SourceID string }](source.At("sourceId"), "sourceId")
	if err != nil {
		return CordisRuntimeRealm{}, err
	}
	state := &cordisParseState{fiberUIDs: map[int64]struct{}{}}
	root, err := parseCordisNode(record.At("root"), state, 0)
	if err != nil {
		return CordisRuntimeRealm{}, err
	}
	if root.Kind != "context" {
		return CordisRuntimeRealm{}, protocolError("Cordis runtime root must be a Context")
	}
	connection, err := parseCordisConnection(record.At("connection"))
	if err != nil {
		return CordisRuntimeRealm{}, err
	}
	return CordisRuntimeRealm{
		Source:     CordisRuntimeSource{SourceID: sourceID, Kind: kind, Label: labelText},
		Connection: connection,
		Revision:   revision,
		Truncated:  truncated,
		Root:       *root.Context,
	}, nil
}

func parseCordisConnection(value sessionformat.Value) (CordisRuntimeConnection, error) {
	record, ok := plainObject(value)
	if !ok {
		return CordisRuntimeConnection{}, protocolError("Cordis runtime connection must be an object")
	}
	state, _ := record.Get("state")
	if state == "connected" {
		if err := ExactKeys(record, []string{"state"}, "connected Cordis runtime connection"); err != nil {
			return CordisRuntimeConnection{}, err
		}
		return CordisRuntimeConnection{State: "connected"}, nil
	}
	reason, _ := record.Get("reason")
	if state == "disconnected" {
		if reasonText, ok := reason.(string); ok {
			if err := ExactKeys(record, []string{"state", "reason"}, "disconnected Cordis runtime connection"); err != nil {
				return CordisRuntimeConnection{}, err
			}
			return CordisRuntimeConnection{State: "disconnected", Reason: reasonText}, nil
		}
	}
	return CordisRuntimeConnection{}, protocolError("invalid Cordis runtime connection")
}

type cordisParseState struct {
	fiberUIDs map[int64]struct{}
}

func parseCordisNode(value sessionformat.Value, state *cordisParseState, depth int) (CordisRuntimeNode, error) {
	if depth > CordisTreeMaxDepth {
		return CordisRuntimeNode{}, protocolError("Cordis runtime tree exceeds the depth limit")
	}
	record, ok := plainObject(value)
	if !ok {
		return CordisRuntimeNode{}, protocolError("Cordis runtime node must have a known kind")
	}
	kind, _ := record.Get("kind")
	kindText, kindOK := kind.(string)
	if !kindOK || (kindText != "context" && kindText != "fiber") {
		return CordisRuntimeNode{}, protocolError("Cordis runtime node must have a known kind")
	}
	keys := []string{"kind", "children"}
	if kindText == "fiber" {
		keys = []string{"kind", "uid", "children"}
	}
	if err := ExactKeys(record, keys, "Cordis runtime node"); err != nil {
		return CordisRuntimeNode{}, err
	}
	children, childrenOK := record.At("children").([]any)
	if !childrenOK {
		return CordisRuntimeNode{}, protocolError("Cordis runtime node children must be an array")
	}
	if kindText == "context" {
		context := &CordisRuntimeContext{Children: make([]CordisRuntimeNode, len(children))}
		for index, child := range children {
			parsed, err := parseCordisNode(child, state, depth+1)
			if err != nil {
				return CordisRuntimeNode{}, err
			}
			context.Children[index] = parsed
		}
		return CordisRuntimeNode{Kind: "context", Context: context}, nil
	}
	uid, err := naturalProtocol(record.At("uid"), "uid", false)
	if err != nil || len(children) != 1 {
		return CordisRuntimeNode{}, protocolError("invalid Cordis runtime Fiber")
	}
	if _, repeated := state.fiberUIDs[uid]; repeated {
		return CordisRuntimeNode{}, protocolError("Cordis runtime tree repeats a Fiber uid")
	}
	state.fiberUIDs[uid] = struct{}{}
	context, err := parseCordisNode(children[0], state, depth+1)
	if err != nil {
		return CordisRuntimeNode{}, err
	}
	if context.Kind != "context" {
		return CordisRuntimeNode{}, protocolError("Cordis runtime Fiber child must be a Context")
	}
	return CordisRuntimeNode{Kind: "fiber", Fiber: &CordisRuntimeFiber{UID: uid, Context: *context.Context}}, nil
}
