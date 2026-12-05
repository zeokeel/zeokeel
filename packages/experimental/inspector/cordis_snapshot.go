// Port of DSH packages/experimental/inspector/src/shared/cordis/snapshot.ts and
// src/shared/cordis/object-reference.ts.
//
// CDP-independent snapshot model for a Cordis Context and Fiber tree, plus the
// realm-local object references a snapshot uses to name live objects.

package inspector

import (
	"fmt"

	sessionformat "github.com/zeokeel/zeokeel/packages/session/session-format"
)

// CordisTreeSchemaVersion is the current serialized Cordis tree model version.
const CordisTreeSchemaVersion = 0

// CordisTreeNode is one semantic entity node in preorder. Kind selects which
// fields are meaningful.
type CordisTreeNode struct {
	// Kind is "context" or "fiber".
	Kind string
	// ObjectHandle names the live object retained by the snapshot.
	ObjectHandle string
	// UID is the Fiber registry uid ("fiber" nodes only).
	UID int64
	// Children are the nested nodes.
	Children []CordisTreeNode
}

// Object renders the node in DSH field order.
func (n CordisTreeNode) Object() *sessionformat.Object {
	children := make([]sessionformat.Value, len(n.Children))
	for index, child := range n.Children {
		children[index] = child.Object()
	}
	if n.Kind == "fiber" {
		return sessionformat.NewObject("kind", "fiber", "objectHandle", n.ObjectHandle,
			"uid", n.UID, "children", children)
	}
	return sessionformat.NewObject("kind", "context", "objectHandle", n.ObjectHandle, "children", children)
}

// CordisTreeSnapshot is the immutable, serializable state of one realm's
// reachable Cordis tree.
type CordisTreeSnapshot struct {
	// Revision counts committed snapshots in the realm.
	Revision int64
	// ObjectRegistryID names the realm object table.
	ObjectRegistryID string
	// Root is the realm's root Context.
	Root CordisTreeNode
	// Truncated reports that node or byte limits cut the tree.
	Truncated bool
}

// Object renders the snapshot in DSH field order.
func (s CordisTreeSnapshot) Object() *sessionformat.Object {
	return sessionformat.NewObject(
		"schemaVersion", CordisTreeSchemaVersion,
		"revision", s.Revision,
		"objectRegistryId", s.ObjectRegistryID,
		"root", s.Root.Object(),
		"truncated", s.Truncated,
	)
}

// ParseCordisTreeSnapshot decodes and validates one complete tree replacement.
func ParseCordisTreeSnapshot(value sessionformat.Value, maxNodes int) (CordisTreeSnapshot, error) {
	record, err := ExactObject(value, []string{"schemaVersion", "revision", "objectRegistryId", "root", "truncated"},
		"Cordis tree")
	if err != nil {
		return CordisTreeSnapshot{}, err
	}
	version, _ := record.Get("schemaVersion")
	revision, revisionErr := naturalProtocol(record.At("revision"), "revision", false)
	truncated, truncatedOK := record.At("truncated").(bool)
	if version != float64(CordisTreeSchemaVersion) || revisionErr != nil || !truncatedOK {
		return CordisTreeSnapshot{}, protocolError("invalid Cordis tree header")
	}
	registryID, err := WireID[struct{ RegistryID string }](record.At("objectRegistryId"), "objectRegistryId")
	if err != nil {
		return CordisTreeSnapshot{}, err
	}
	state := &snapshotParseState{handles: map[string]struct{}{}, fiberUIDs: map[int64]struct{}{}}
	root, err := parseSnapshotNode(record.At("root"), state, maxNodes, 0)
	if err != nil {
		return CordisTreeSnapshot{}, err
	}
	if root.Kind != "context" {
		return CordisTreeSnapshot{}, protocolError("Cordis tree root must be a Context")
	}
	return CordisTreeSnapshot{
		Revision: revision, ObjectRegistryID: registryID, Root: root, Truncated: truncated,
	}, nil
}

type snapshotParseState struct {
	count     int
	handles   map[string]struct{}
	fiberUIDs map[int64]struct{}
}

func parseSnapshotNode(value sessionformat.Value, state *snapshotParseState, maxNodes int, depth int) (CordisTreeNode, error) {
	if depth > CordisTreeMaxDepth {
		return CordisTreeNode{}, protocolError("Cordis tree exceeds the depth limit")
	}
	state.count++
	if state.count > maxNodes {
		return CordisTreeNode{}, protocolError(fmt.Sprintf("Cordis tree exceeds %d nodes", maxNodes))
	}
	record, ok := plainObject(value)
	if !ok {
		return CordisTreeNode{}, protocolError("Cordis tree node must have a known kind")
	}
	kind, _ := record.Get("kind")
	kindText, kindOK := kind.(string)
	if !kindOK || (kindText != "context" && kindText != "fiber") {
		return CordisTreeNode{}, protocolError("Cordis tree node must have a known kind")
	}
	handle, err := WireID[struct{ Handle string }](record.At("objectHandle"), "objectHandle")
	if err != nil {
		return CordisTreeNode{}, err
	}
	if _, repeated := state.handles[handle]; repeated {
		return CordisTreeNode{}, protocolError("Cordis tree repeats an object handle")
	}
	state.handles[handle] = struct{}{}
	children, childrenOK := record.At("children").([]any)
	if !childrenOK {
		return CordisTreeNode{}, protocolError("Cordis tree node children must be an array")
	}
	if kindText == "context" {
		if err := ExactKeys(record, []string{"kind", "objectHandle", "children"}, "Context tree node"); err != nil {
			return CordisTreeNode{}, err
		}
		node := CordisTreeNode{Kind: "context", ObjectHandle: handle, Children: make([]CordisTreeNode, len(children))}
		for index, child := range children {
			parsed, err := parseSnapshotNode(child, state, maxNodes, depth+1)
			if err != nil {
				return CordisTreeNode{}, err
			}
			node.Children[index] = parsed
		}
		return node, nil
	}
	if err := ExactKeys(record, []string{"kind", "objectHandle", "uid", "children"}, "Fiber tree node"); err != nil {
		return CordisTreeNode{}, err
	}
	uid, uidErr := naturalProtocol(record.At("uid"), "uid", false)
	if uidErr != nil {
		return CordisTreeNode{}, protocolError("Cordis Fiber uid must be a positive safe integer")
	}
	if _, repeated := state.fiberUIDs[uid]; repeated {
		return CordisTreeNode{}, protocolError("Cordis tree repeats a Fiber uid")
	}
	state.fiberUIDs[uid] = struct{}{}
	if len(children) != 1 {
		return CordisTreeNode{}, protocolError("Cordis Fiber must own exactly one Context")
	}
	context, err := parseSnapshotNode(children[0], state, maxNodes, depth+1)
	if err != nil {
		return CordisTreeNode{}, err
	}
	if context.Kind != "context" {
		return CordisTreeNode{}, protocolError("Cordis Fiber child must be a Context")
	}
	return CordisTreeNode{Kind: "fiber", ObjectHandle: handle, UID: uid, Children: []CordisTreeNode{context}}, nil
}

// ObjectReference is the wire-safe identity of one live object; the source
// generation supplies the realm identity.
type ObjectReference struct {
	// RegistryID names the realm object table.
	RegistryID string
	// Handle names the object inside that table.
	Handle string
}

// Object renders the reference in DSH field order.
func (r ObjectReference) Object() *sessionformat.Object {
	return sessionformat.NewObject("registryId", r.RegistryID, "handle", r.Handle)
}

// ParseObjectReference decodes one source-local live-object reference.
func ParseObjectReference(value sessionformat.Value) (ObjectReference, error) {
	record, err := ExactObject(value, []string{"registryId", "handle"}, "object reference")
	if err != nil {
		return ObjectReference{}, err
	}
	registryID, err := WireID[struct{ RegistryID string }](record.At("registryId"), "registryId")
	if err != nil {
		return ObjectReference{}, err
	}
	handle, err := WireID[struct{ Handle string }](record.At("handle"), "handle")
	if err != nil {
		return ObjectReference{}, err
	}
	return ObjectReference{RegistryID: registryID, Handle: handle}, nil
}
