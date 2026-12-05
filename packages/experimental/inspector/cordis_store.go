// Port of DSH packages/experimental/inspector/src/worker/inspection/cordis-store.ts
// and src/shared/cordis/projector.ts.
//
// Worker-owned repository of CDP-independent Cordis tree snapshots, plus the
// pure projection from routed snapshots to the consumer-neutral tree.

package inspector

import (
	"sync"
)

// CordisStoreOptions are the independent bounds for live tree size and retained
// disconnected snapshots.
type CordisStoreOptions struct {
	// MaxNodes bounds one parsed snapshot.
	MaxNodes int
	// MaxDisconnectedTrees bounds frozen snapshots.
	MaxDisconnectedTrees int
}

// CordisTreeSourceConnection reports whether a retained snapshot still has a
// live source generation.
type CordisTreeSourceConnection struct {
	// State is "connected" or "disconnected".
	State string
	// Reason explains a disconnection.
	Reason string
}

// CordisTreeSourceSnapshot is one source generation and its latest routed
// snapshot.
type CordisTreeSourceSnapshot struct {
	// Source is the routed source generation.
	Source SourceDescriptor
	// Snapshot is the parsed tree.
	Snapshot CordisTreeSnapshot
	// Connection is the generation's availability.
	Connection CordisTreeSourceConnection
}

// CordisStoreEventType enumerates store mutations.
type CordisStoreEventType string

// Store mutation kinds.
const (
	// CordisStoreSnapshotChanged reports an accepted replacement.
	CordisStoreSnapshotChanged CordisStoreEventType = "snapshot-changed"
	// CordisStoreSourceDisconnected reports a frozen generation.
	CordisStoreSourceDisconnected CordisStoreEventType = "source-disconnected"
)

// CordisStoreEvent is one store mutation consumed by presentation adapters.
type CordisStoreEvent struct {
	// Type is the mutation kind.
	Type CordisStoreEventType
	// Source is the affected generation.
	Source SourceDescriptor
}

type storedTree struct {
	source        SourceDescriptor
	snapshot      CordisTreeSnapshot
	connection    CordisTreeSourceConnection
	nodesByObject map[string]CordisTreeNode
}

// CordisInspectionTree is the routed Host and Client snapshot set retained by
// the Worker.
type CordisInspectionTree struct {
	// Host is the retained Host snapshot, or nil.
	Host *CordisTreeSourceSnapshot
	// Clients are the retained Client snapshots in admission order.
	Clients []CordisTreeSourceSnapshot
}

// CordisTreeObjectRoute is one object-backed tree node with its owning source
// generation.
type CordisTreeObjectRoute struct {
	// Source is the owning source generation.
	Source SourceDescriptor
	// Snapshot is the retained tree the node belongs to.
	Snapshot CordisTreeSnapshot
	// Connection is the generation's availability.
	Connection CordisTreeSourceConnection
	// Node is the matching semantic node.
	Node CordisTreeNode
}

// CordisTreeStore is the validated latest-value store consumed independently by
// CDP and query adapters.
type CordisTreeStore struct {
	mutex        sync.Mutex
	options      CordisStoreOptions
	trees        map[string]*storedTree
	order        []string
	disconnected []string
	listeners    []func(CordisStoreEvent)
}

// NewCordisTreeStore creates an empty store.
func NewCordisTreeStore(options CordisStoreOptions) *CordisTreeStore {
	return &CordisTreeStore{options: options, trees: map[string]*storedTree{}}
}

// Topics implements RecordConsumer.
func (s *CordisTreeStore) Topics() []string { return []string{CordisTreeTopic} }

// Replace replaces all retained state for one source generation.
func (s *CordisTreeStore) Replace(source SourceDescriptor, records []IngestedRecord) {
	next, ok := s.latest(source, records)
	s.mutex.Lock()
	changed := false
	if !ok {
		changed = s.removeLocked(source.SourceID)
	} else {
		changed = s.installLocked(source, next)
	}
	s.mutex.Unlock()
	if changed {
		s.emit(CordisStoreEvent{Type: CordisStoreSnapshotChanged, Source: source})
	}
}

// Append applies later state replacements, ignoring unrelated observation
// topics.
func (s *CordisTreeStore) Append(source SourceDescriptor, records []IngestedRecord) {
	next, ok := s.latest(source, records)
	if !ok {
		return
	}
	s.mutex.Lock()
	changed := s.installLocked(source, next)
	s.mutex.Unlock()
	if changed {
		s.emit(CordisStoreEvent{Type: CordisStoreSnapshotChanged, Source: source})
	}
}

// Close freezes a closed source generation's last tree.
func (s *CordisTreeStore) Close(source SourceDescriptor, reason string) {
	s.mutex.Lock()
	current := s.trees[source.SourceID]
	if current == nil || current.source.Generation != source.Generation || current.connection.State == "disconnected" {
		s.mutex.Unlock()
		return
	}
	current.connection = CordisTreeSourceConnection{State: "disconnected", Reason: reason}
	s.disconnected = append([]string{source.SourceID}, removeString(s.disconnected, source.SourceID)...)
	for len(s.disconnected) > s.options.MaxDisconnectedTrees {
		oldest := s.disconnected[len(s.disconnected)-1]
		s.disconnected = s.disconnected[:len(s.disconnected)-1]
		s.removeLocked(oldest)
	}
	s.mutex.Unlock()
	s.emit(CordisStoreEvent{Type: CordisStoreSourceDisconnected, Source: source})
}

// SnapshotList reads all current realm snapshots in source admission order.
func (s *CordisTreeStore) SnapshotList() []CordisTreeSourceSnapshot {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	snapshots := make([]CordisTreeSourceSnapshot, 0, len(s.order))
	for _, sourceID := range s.order {
		if tree, ok := s.trees[sourceID]; ok {
			snapshots = append(snapshots, CordisTreeSourceSnapshot{
				Source: tree.source, Snapshot: tree.snapshot, Connection: tree.connection,
			})
		}
	}
	return snapshots
}

// Tree composes the common realm model into Host and Client slots.
func (s *CordisTreeStore) Tree() CordisInspectionTree {
	snapshots := s.SnapshotList()
	tree := CordisInspectionTree{}
	for index := range snapshots {
		snapshot := snapshots[index]
		if snapshot.Source.Kind == SourceKindHost {
			tree.Host = &snapshot
			continue
		}
		tree.Clients = append(tree.Clients, snapshot)
	}
	return tree
}

// ResolveObject resolves a source-local object reference to its semantic tree
// node while the source remains connected.
func (s *CordisTreeStore) ResolveObject(source SourceDescriptor, reference InspectorObjectReference) *CordisTreeObjectRoute {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	tree := s.trees[source.SourceID]
	if tree == nil || tree.source.Generation != source.Generation || tree.connection.State == "disconnected" {
		return nil
	}
	node, ok := tree.nodesByObject[objectKeyOf(reference)]
	if !ok {
		return nil
	}
	return routeTree(tree, node)
}

// ResolveObjectIdentity resolves a source-local object without requiring the
// source's presentation fields.
func (s *CordisTreeStore) ResolveObjectIdentity(
	sourceID string,
	generation string,
	reference InspectorObjectReference,
) *CordisTreeObjectRoute {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	tree := s.trees[sourceID]
	if tree == nil || tree.source.Generation != generation || tree.connection.State == "disconnected" {
		return nil
	}
	node, ok := tree.nodesByObject[objectKeyOf(reference)]
	if !ok {
		return nil
	}
	return routeTree(tree, node)
}

// ResolveObjectInKind resolves a live reference when only its source realm kind
// is known.
func (s *CordisTreeStore) ResolveObjectInKind(kind string, reference InspectorObjectReference) *CordisTreeObjectRoute {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	for _, sourceID := range s.order {
		tree := s.trees[sourceID]
		if tree == nil || tree.source.Kind != kind || tree.connection.State == "disconnected" {
			continue
		}
		node, ok := tree.nodesByObject[objectKeyOf(reference)]
		if ok {
			return routeTree(tree, node)
		}
	}
	return nil
}

func routeTree(tree *storedTree, node CordisTreeNode) *CordisTreeObjectRoute {
	return &CordisTreeObjectRoute{
		Source: tree.source, Snapshot: tree.snapshot, Connection: tree.connection, Node: node,
	}
}

func objectKeyOf(reference InspectorObjectReference) string {
	return reference.RegistryID + "\x00" + reference.Handle
}

// ReadTree reads a detached semantic tree without object-routing or CDP
// identifiers.
func (s *CordisTreeStore) ReadTree() CordisRuntimeTree {
	snapshots := s.SnapshotList()
	tree := CordisRuntimeTree{}
	for _, snapshot := range snapshots {
		realm := projectCordisRealm(snapshot)
		if snapshot.Source.Kind == SourceKindHost {
			tree.Host = &realm
			continue
		}
		tree.Clients = append(tree.Clients, realm)
	}
	return tree
}

// Subscribe subscribes to accepted tree replacements and source availability
// changes.
func (s *CordisTreeStore) Subscribe(listener func(CordisStoreEvent)) func() {
	s.mutex.Lock()
	s.listeners = append(s.listeners, listener)
	index := len(s.listeners) - 1
	s.mutex.Unlock()
	return func() {
		s.mutex.Lock()
		defer s.mutex.Unlock()
		if index < len(s.listeners) {
			s.listeners = append(s.listeners[:index], s.listeners[index+1:]...)
		}
	}
}

// Dispose releases retained listeners.
func (s *CordisTreeStore) Dispose() {
	s.mutex.Lock()
	s.listeners = nil
	s.trees = map[string]*storedTree{}
	s.order = nil
	s.mutex.Unlock()
}

func (s *CordisTreeStore) latest(source SourceDescriptor, records []IngestedRecord) (CordisTreeSnapshot, bool) {
	var snapshot *CordisTreeSnapshot
	for _, record := range records {
		if record.Topic != CordisTreeTopic {
			continue
		}
		candidate, err := ParseCordisTreeSnapshot(record.Payload, s.options.MaxNodes)
		if err != nil {
			continue
		}
		if snapshot == nil || candidate.Revision > snapshot.Revision {
			snapshot = &candidate
		}
	}
	if snapshot == nil {
		return CordisTreeSnapshot{}, false
	}
	s.mutex.Lock()
	current := s.trees[source.SourceID]
	s.mutex.Unlock()
	if current != nil && current.source.Generation == source.Generation && current.snapshot.Revision >= snapshot.Revision {
		return current.snapshot, true
	}
	return *snapshot, true
}

func (s *CordisTreeStore) installLocked(source SourceDescriptor, snapshot CordisTreeSnapshot) bool {
	current := s.trees[source.SourceID]
	if current != nil && current.source.Generation == source.Generation &&
		current.snapshot.Revision == snapshot.Revision && current.connection.State == "connected" {
		return false
	}
	s.disconnected = removeString(s.disconnected, source.SourceID)
	if current == nil {
		s.order = append(s.order, source.SourceID)
	}
	index := map[string]CordisTreeNode{}
	var indexNode func(node CordisTreeNode)
	indexNode = func(node CordisTreeNode) {
		index[objectKeyOf(InspectorObjectReference{
			RegistryID: snapshot.ObjectRegistryID, Handle: node.ObjectHandle,
		})] = node
		for _, child := range node.Children {
			indexNode(child)
		}
	}
	indexNode(snapshot.Root)
	s.trees[source.SourceID] = &storedTree{
		source: source, snapshot: snapshot,
		connection:    CordisTreeSourceConnection{State: "connected"},
		nodesByObject: index,
	}
	return true
}

func (s *CordisTreeStore) removeLocked(sourceID string) bool {
	s.disconnected = removeString(s.disconnected, sourceID)
	if _, ok := s.trees[sourceID]; !ok {
		return false
	}
	delete(s.trees, sourceID)
	s.order = removeString(s.order, sourceID)
	return true
}

func (s *CordisTreeStore) emit(event CordisStoreEvent) {
	s.mutex.Lock()
	listeners := append([]func(CordisStoreEvent){}, s.listeners...)
	s.mutex.Unlock()
	for _, listener := range listeners {
		func() {
			defer func() { _ = recover() }()
			listener(event)
		}()
	}
}

// projectCordisRealm strips transport and live-object routing fields from one
// retained snapshot.
func projectCordisRealm(snapshot CordisTreeSourceSnapshot) CordisRuntimeRealm {
	connection := CordisRuntimeConnection{State: "connected"}
	if snapshot.Connection.State == "disconnected" {
		connection = CordisRuntimeConnection{State: "disconnected", Reason: snapshot.Connection.Reason}
	}
	return CordisRuntimeRealm{
		Source: CordisRuntimeSource{
			SourceID: snapshot.Source.SourceID,
			Kind:     snapshot.Source.Kind,
			Label:    snapshot.Source.Label,
		},
		Connection: connection,
		Revision:   snapshot.Snapshot.Revision,
		Truncated:  snapshot.Snapshot.Truncated,
		Root:       projectCordisContext(snapshot.Snapshot.Root),
	}
}

func projectCordisContext(node CordisTreeNode) CordisRuntimeContext {
	context := CordisRuntimeContext{Children: make([]CordisRuntimeNode, len(node.Children))}
	for index, child := range node.Children {
		context.Children[index] = projectCordisNode(child)
	}
	return context
}

func projectCordisNode(node CordisTreeNode) CordisRuntimeNode {
	if node.Kind == "fiber" {
		owned := CordisRuntimeContext{}
		if len(node.Children) > 0 {
			owned = projectCordisContext(node.Children[0])
		}
		return CordisRuntimeNode{Kind: "fiber", Fiber: &CordisRuntimeFiber{UID: node.UID, Context: owned}}
	}
	context := projectCordisContext(node)
	return CordisRuntimeNode{Kind: "context", Context: &context}
}

func removeString(values []string, target string) []string {
	result := make([]string, 0, len(values))
	for _, value := range values {
		if value != target {
			result = append(result, value)
		}
	}
	return result
}
