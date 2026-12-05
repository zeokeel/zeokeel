// Port of DSH packages/experimental/inspector/src/worker/cdp/domains/dom/
// {model,session}.ts.
//
// Read-only DOM projection over Cordis tree snapshots: a connection-neutral
// semantic document, its incremental mutations, and the per-DevTools-session
// NodeId / search / RemoteObject mapping.

package inspector

import (
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"sync"

	sessionformat "github.com/zeokeel/zeokeel/packages/session/session-format"
)

// CordisDomNode is one backend-owned node independent of any DevTools
// connection.
type CordisDomNode struct {
	// BackendNodeID is the durable backend identity.
	BackendNodeID int64
	// Key is the projection key used for backend-id reuse.
	Key string
	// Name is the element name.
	Name string
	// Attributes are ordered name/value pairs.
	Attributes [][2]string
	// Description renders the element.
	Description string
	// Object is the object-backed route, when the node is an entity.
	Object *CordisTreeObjectRoute
	// Children are the nested nodes.
	Children []CordisDomNode
}

// CordisDomDocument is an immutable document revision.
type CordisDomDocument struct {
	// Revision counts projected documents.
	Revision int64
	// Root is the document node.
	Root CordisDomNode
	// ByBackendID indexes every visible node.
	ByBackendID map[int64]CordisDomNode
	// ParentByBackendID maps a node to its parent.
	ParentByBackendID map[int64]int64
}

// CordisDomMutation is one structural or attribute mutation.
type CordisDomMutation struct {
	// Type is the mutation kind.
	Type string
	// ParentBackendNodeID is set for child mutations.
	ParentBackendNodeID int64
	// PreviousBackendNodeID is the insertion anchor (0 for first child).
	PreviousBackendNodeID int64
	// Node is the inserted, removed or replacement node.
	Node *CordisDomNode
	// Children are the replacement children.
	Children []CordisDomNode
	// BackendNodeID is set for attribute mutations.
	BackendNodeID int64
	// Name is the attribute name.
	Name string
	// Value is the attribute value.
	Value string
}

// CordisDomChange is a visible incremental mutation or an in-place source
// availability change.
type CordisDomChange struct {
	// Type is "tree-mutated" or "source-disconnected".
	Type string
	// Mutations are the incremental changes.
	Mutations []CordisDomMutation
	// Source is the disconnected generation.
	Source SourceDescriptor
}

// CordisDomBackend assigns durable backend ids and projects the latest source
// snapshots.
type CordisDomBackend struct {
	mutex     sync.RWMutex
	trees     *CordisTreeStore
	clientSrc string
	hasClient bool

	backendIDByKey map[string]int64
	listeners      []func(CordisDomChange)
	documentValue  CordisDomDocument
	nextBackendID  int64
	nextRevision   int64
	unsubscribe    func()
	nodeByObject   map[string]CordisDomNode
}

// NewCordisDomBackend creates a projection over the shared store.
func NewCordisDomBackend(trees *CordisTreeStore, clientSourceID string, hasClient bool) *CordisDomBackend {
	backend := &CordisDomBackend{
		trees: trees, clientSrc: clientSourceID, hasClient: hasClient,
		backendIDByKey: map[string]int64{}, nextBackendID: 1, nextRevision: 1,
		nodeByObject: map[string]CordisDomNode{},
	}
	backend.documentValue = backend.build()
	backend.unsubscribe = trees.Subscribe(func(event CordisStoreEvent) {
		backend.mutex.Lock()
		previous := backend.documentValue
		backend.documentValue = backend.build()
		document := backend.documentValue
		disconnected := event.Type == CordisStoreSourceDisconnected && backend.includesSource(event.Source)
		backend.mutex.Unlock()
		if disconnected {
			backend.emit(CordisDomChange{Type: "source-disconnected", Source: event.Source})
		}
		mutations := diffCordisDomDocument(previous, document)
		if len(mutations) > 0 {
			backend.emit(CordisDomChange{Type: "tree-mutated", Mutations: mutations})
		}
	})
	return backend
}

// ForClient creates an independent projection over the same retained snapshots.
func (b *CordisDomBackend) ForClient(sourceID string) *CordisDomBackend {
	return NewCordisDomBackend(b.trees, sourceID, true)
}

// Document reads the latest connection-neutral semantic document.
func (b *CordisDomBackend) Document() CordisDomDocument {
	b.mutex.RLock()
	defer b.mutex.RUnlock()
	return b.documentValue
}

// Subscribe observes full document replacements and source availability
// changes.
func (b *CordisDomBackend) Subscribe(listener func(CordisDomChange)) func() {
	b.mutex.Lock()
	b.listeners = append(b.listeners, listener)
	index := len(b.listeners) - 1
	b.mutex.Unlock()
	return func() {
		b.mutex.Lock()
		defer b.mutex.Unlock()
		if index < len(b.listeners) {
			b.listeners = append(b.listeners[:index], b.listeners[index+1:]...)
		}
	}
}

// Close releases only this backend's store subscription and listeners.
func (b *CordisDomBackend) Close() {
	b.mutex.Lock()
	unsubscribe := b.unsubscribe
	b.unsubscribe = nil
	b.listeners = nil
	b.mutex.Unlock()
	if unsubscribe != nil {
		unsubscribe()
	}
}

// NodeForObject resolves one source-local object reference to its current
// projected node.
func (b *CordisDomBackend) NodeForObject(source SourceDescriptor, reference InspectorObjectReference) *CordisDomNode {
	b.mutex.RLock()
	node, ok := b.nodeByObject[domObjectKey(source, reference)]
	b.mutex.RUnlock()
	if !ok {
		return nil
	}
	return &node
}

// NodeForObjectKind resolves a reference when a Runtime route identifies only
// Host or Client ownership.
func (b *CordisDomBackend) NodeForObjectKind(kind string, reference InspectorObjectReference) *CordisDomNode {
	if kind == SourceKindClient && b.hasClient {
		tree := b.trees.Tree()
		for index := range tree.Clients {
			clientTree := tree.Clients[index]
			if clientTree.Source.SourceID != b.clientSrc {
				continue
			}
			return b.NodeForObject(clientTree.Source, reference)
		}
		return nil
	}
	route := b.trees.ResolveObjectInKind(kind, reference)
	if route == nil {
		return nil
	}
	return b.NodeForObject(route.Source, reference)
}

// NodeForRealm resolves one realm-neutral Runtime reference to its current
// projected node.
func (b *CordisDomBackend) NodeForRealm(realm InspectorRealmDescriptor, reference InspectorObjectReference) *CordisDomNode {
	if realm.Kind == SourceKindHost {
		return b.NodeForObjectKind(SourceKindHost, reference)
	}
	route := b.trees.ResolveObjectIdentity(realm.SourceID, realm.Generation, reference)
	if route == nil {
		return nil
	}
	return b.NodeForObject(route.Source, reference)
}

func (b *CordisDomBackend) includesSource(source SourceDescriptor) bool {
	if !b.hasClient {
		return true
	}
	return source.Kind == SourceKindHost || source.SourceID == b.clientSrc
}

func (b *CordisDomBackend) build() CordisDomDocument {
	byBackendID := map[int64]CordisDomNode{}
	parentByBackendID := map[int64]int64{}
	b.nodeByObject = map[string]CordisDomNode{}
	tree := b.trees.Tree()
	root := b.node("document", "#document", nil, "#document", nil)
	host := b.node("host", "host", nil, "<host>", nil)
	if tree.Host != nil {
		host.Children = append(host.Children, *b.entity(*tree.Host, tree.Host.Snapshot.Root))
	}
	clients := b.node("clients", "clients", nil, "<clients>", nil)
	for index := range tree.Clients {
		clientTree := tree.Clients[index]
		if !b.includesSource(clientTree.Source) {
			continue
		}
		var attributes [][2]string
		if clientTree.Connection.State == "disconnected" {
			attributes = [][2]string{{"disconnected", ""}}
		}
		client := b.node("client:"+clientTree.Source.SourceID, "client", attributes,
			elementDescription("client", attributes), nil)
		client.Children = append(client.Children, *b.entity(clientTree, clientTree.Snapshot.Root))
		clients.Children = append(clients.Children, *client)
	}
	root.Children = append(root.Children, *host, *clients)
	retainedKeys := map[string]struct{}{}
	var freeze func(node *CordisDomNode, parentID int64) CordisDomNode
	freeze = func(node *CordisDomNode, parentID int64) CordisDomNode {
		value := *node
		value.Children = make([]CordisDomNode, len(node.Children))
		for index := range node.Children {
			value.Children[index] = freeze(&node.Children[index], value.BackendNodeID)
		}
		retainedKeys[value.Key] = struct{}{}
		byBackendID[value.BackendNodeID] = value
		if parentID != 0 {
			parentByBackendID[value.BackendNodeID] = parentID
		}
		if value.Object != nil && value.Object.Connection.State == "connected" {
			b.nodeByObject[domObjectKey(value.Object.Source, InspectorObjectReference{
				RegistryID: value.Object.Snapshot.ObjectRegistryID,
				Handle:     value.Object.Node.ObjectHandle,
			})] = value
		}
		return value
	}
	frozenRoot := freeze(root, 0)
	for key := range b.backendIDByKey {
		if _, retained := retainedKeys[key]; !retained {
			delete(b.backendIDByKey, key)
		}
	}
	document := CordisDomDocument{
		Revision: b.nextRevision, Root: frozenRoot,
		ByBackendID: byBackendID, ParentByBackendID: parentByBackendID,
	}
	b.nextRevision++
	return document
}

func (b *CordisDomBackend) entity(tree CordisTreeSourceSnapshot, node CordisTreeNode) *CordisDomNode {
	source, snapshot := tree.Source, tree.Snapshot
	key := "entity:" + domObjectKey(source, InspectorObjectReference{
		RegistryID: snapshot.ObjectRegistryID, Handle: node.ObjectHandle,
	})
	var attributes [][2]string
	if node.Kind == "fiber" {
		attributes = [][2]string{{"uid", strconv.FormatInt(node.UID, 10)}}
	}
	route := tree
	projected := b.node(key, node.Kind, attributes, elementDescription(node.Kind, attributes), &route)
	projected.Object.Node = node
	for index := range node.Children {
		projected.Children = append(projected.Children, *b.entity(tree, node.Children[index]))
	}
	return projected
}

func (b *CordisDomBackend) node(
	key string,
	name string,
	attributes [][2]string,
	description string,
	route *CordisTreeSourceSnapshot,
) *CordisDomNode {
	backendID, ok := b.backendIDByKey[key]
	if !ok {
		backendID = b.nextBackendID
		b.nextBackendID++
		b.backendIDByKey[key] = backendID
	}
	node := &CordisDomNode{
		BackendNodeID: backendID, Key: key, Name: name, Attributes: attributes, Description: description,
	}
	if route != nil {
		node.Object = &CordisTreeObjectRoute{Source: route.Source, Snapshot: route.Snapshot, Connection: route.Connection}
	}
	return node
}

func (b *CordisDomBackend) emit(change CordisDomChange) {
	b.mutex.RLock()
	listeners := append([]func(CordisDomChange){}, b.listeners...)
	b.mutex.RUnlock()
	for _, listener := range listeners {
		func() {
			defer func() { _ = recover() }()
			listener(change)
		}()
	}
}

func elementDescription(name string, attributes [][2]string) string {
	rendered := make([]string, len(attributes))
	for index, attribute := range attributes {
		if attribute[1] == "" {
			rendered[index] = attribute[0]
			continue
		}
		rendered[index] = attribute[0] + "=" + quoteJSONString(attribute[1])
	}
	joined := strings.Join(rendered, " ")
	if joined == "" {
		return "<" + name + ">"
	}
	return "<" + name + " " + joined + ">"
}

func domObjectKey(source SourceDescriptor, reference InspectorObjectReference) string {
	return source.SourceID + "\x00" + source.Generation + "\x00" + reference.RegistryID + "\x00" + reference.Handle
}

func diffCordisDomDocument(previous CordisDomDocument, current CordisDomDocument) []CordisDomMutation {
	mutations := []CordisDomMutation{}
	if diffCordisDomNode(previous.Root, current.Root, &mutations) {
		return mutations
	}
	return []CordisDomMutation{{Type: "document-updated"}}
}

func diffCordisDomNode(previous CordisDomNode, current CordisDomNode, mutations *[]CordisDomMutation) bool {
	if previous.BackendNodeID != current.BackendNodeID || previous.Name != current.Name {
		return false
	}
	previousAttributes := map[string]string{}
	for _, attribute := range previous.Attributes {
		previousAttributes[attribute[0]] = attribute[1]
	}
	currentAttributes := map[string]string{}
	for _, attribute := range current.Attributes {
		currentAttributes[attribute[0]] = attribute[1]
	}
	for _, attribute := range current.Attributes {
		if value, ok := previousAttributes[attribute[0]]; ok && value == attribute[1] {
			continue
		}
		*mutations = append(*mutations, CordisDomMutation{
			Type: "attribute-modified", BackendNodeID: current.BackendNodeID,
			Name: attribute[0], Value: attribute[1],
		})
	}
	for _, attribute := range previous.Attributes {
		if _, ok := currentAttributes[attribute[0]]; !ok {
			*mutations = append(*mutations, CordisDomMutation{
				Type: "attribute-removed", BackendNodeID: current.BackendNodeID, Name: attribute[0],
			})
		}
	}
	previousIDs := make([]int64, len(previous.Children))
	for index, child := range previous.Children {
		previousIDs[index] = child.BackendNodeID
	}
	currentIDs := make([]int64, len(current.Children))
	for index, child := range current.Children {
		currentIDs[index] = child.BackendNodeID
	}
	previousSet := map[int64]struct{}{}
	for _, id := range previousIDs {
		previousSet[id] = struct{}{}
	}
	currentSet := map[int64]struct{}{}
	for _, id := range currentIDs {
		currentSet[id] = struct{}{}
	}
	retainedBefore := make([]int64, 0, len(previousIDs))
	for _, id := range previousIDs {
		if _, ok := currentSet[id]; ok {
			retainedBefore = append(retainedBefore, id)
		}
	}
	retainedAfter := make([]int64, 0, len(currentIDs))
	for _, id := range currentIDs {
		if _, ok := previousSet[id]; ok {
			retainedAfter = append(retainedAfter, id)
		}
	}
	if !sameIDs(retainedBefore, retainedAfter) {
		children := make([]CordisDomNode, len(current.Children))
		copy(children, current.Children)
		*mutations = append(*mutations, CordisDomMutation{
			Type: "children-replaced", ParentBackendNodeID: current.BackendNodeID, Children: children,
		})
		return true
	}
	for index := range previous.Children {
		child := previous.Children[index]
		if _, ok := currentSet[child.BackendNodeID]; ok {
			continue
		}
		removed := child
		*mutations = append(*mutations, CordisDomMutation{
			Type: "child-removed", ParentBackendNodeID: current.BackendNodeID, Node: &removed,
		})
	}
	for index := range current.Children {
		child := current.Children[index]
		if _, ok := previousSet[child.BackendNodeID]; ok {
			continue
		}
		previousID := int64(0)
		if index != 0 {
			previousID = current.Children[index-1].BackendNodeID
		}
		inserted := child
		*mutations = append(*mutations, CordisDomMutation{
			Type: "child-inserted", ParentBackendNodeID: current.BackendNodeID,
			PreviousBackendNodeID: previousID, Node: &inserted,
		})
	}
	previousByID := map[int64]CordisDomNode{}
	for _, child := range previous.Children {
		previousByID[child.BackendNodeID] = child
	}
	for _, child := range current.Children {
		prior, ok := previousByID[child.BackendNodeID]
		if ok && !diffCordisDomNode(prior, child, mutations) {
			return false
		}
	}
	return true
}

func sameIDs(left []int64, right []int64) bool {
	if len(left) != len(right) {
		return false
	}
	for index := range left {
		if left[index] != right[index] {
			return false
		}
	}
	return true
}

// cordisDomReadOnlyMethods reject mutating DOM commands.
var cordisDomReadOnlyMethods = map[string]struct{}{
	"DOM.setAttributeValue": {}, "DOM.setAttributesAsText": {}, "DOM.setNodeName": {},
	"DOM.setNodeValue": {}, "DOM.setOuterHTML": {}, "DOM.removeNode": {},
	"DOM.moveTo": {}, "DOM.copyTo": {},
}

// CordisDomDefaultDocumentDepth is the child depth `DOM.getDocument` serves when
// the caller omits `depth`.
const CordisDomDefaultDocumentDepth = 3

type boundDomObject struct {
	backendNodeID int64
	sourceID      string
	generation    string
}

// CordisDomSession owns connection-local NodeId, search and RemoteObject
// mappings.
type CordisDomSession struct {
	mutex     sync.Mutex
	transport CdpTransport
	backend   *CordisDomBackend
	runtime   *RuntimeDomainSession

	nodeIDByBackend   map[int64]int64
	backendByNodeID   map[int64]int64
	nodesSent         map[int64]struct{}
	childrenSent      map[int64]struct{}
	backendByObjectID map[string]boundDomObject
	objectIDsByGroup  map[string]map[string]struct{}
	searches          map[string][]int64
	unsubscribe       func()
	nextNodeID        int64
	nextSearchID      int64
	enabled           bool
}

// NewCordisDomSession creates the DOM adapter for one connection.
func NewCordisDomSession(transport CdpTransport, backend *CordisDomBackend, runtime *RuntimeDomainSession) *CordisDomSession {
	session := &CordisDomSession{
		transport: transport, backend: backend, runtime: runtime,
		nodeIDByBackend:   map[int64]int64{},
		backendByNodeID:   map[int64]int64{},
		nodesSent:         map[int64]struct{}{},
		childrenSent:      map[int64]struct{}{},
		backendByObjectID: map[string]boundDomObject{},
		objectIDsByGroup:  map[string]map[string]struct{}{},
		searches:          map[string][]int64{},
		nextNodeID:        1, nextSearchID: 1,
	}
	session.unsubscribe = backend.Subscribe(func(change CordisDomChange) { session.updateDocument(change) })
	return session
}

// Handle handles one DOM command.
func (s *CordisDomSession) Handle(request CdpRequest) bool {
	if !strings.HasPrefix(request.Method, "DOM.") {
		return false
	}
	if request.Method == "DOM.resolveNode" {
		// Resolution evaluates inside the realm and therefore must not hold
		// the session lock: the Runtime object observer re-enters BindObject.
		RespondToCdpRequest(s.transport, request, func() (*sessionformat.Object, error) {
			return s.resolveNodeCommand(request.Params)
		})
		return true
	}
	s.mutex.Lock()
	defer s.mutex.Unlock()
	RespondToCdpRequest(s.transport, request, func() (*sessionformat.Object, error) {
		return s.execute(request.Method, request.Params)
	})
	return true
}

// ReleaseObject forgets a Runtime object mapping before its owner releases the
// object.
func (s *CordisDomSession) ReleaseObject(objectID sessionformat.Value) {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	text, ok := objectID.(string)
	if !ok {
		return
	}
	if _, err := CdpStringID(text, "objectId"); err != nil {
		return
	}
	delete(s.backendByObjectID, text)
	for group, ids := range s.objectIDsByGroup {
		delete(ids, text)
		if len(ids) == 0 {
			delete(s.objectIDsByGroup, group)
		}
	}
}

// BindObject recognizes a Runtime object from any realm as one current Cordis
// node.
func (s *CordisDomSession) BindObject(
	objectID string,
	realm InspectorRealmDescriptor,
	reference InspectorObjectReference,
	group *string,
) *RuntimeObjectPresentation {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	node := s.backend.NodeForRealm(realm, reference)
	if node == nil {
		return nil
	}
	if err := s.bindObjectID(objectID, *node, group); err != nil {
		return nil
	}
	return domPresentation(*node)
}

// ReleaseObjectGroup forgets every DOM mapping retained under one Runtime
// object group.
func (s *CordisDomSession) ReleaseObjectGroup(group sessionformat.Value) {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	text, ok := group.(string)
	if !ok {
		return
	}
	for objectID := range s.objectIDsByGroup[text] {
		delete(s.backendByObjectID, objectID)
	}
	delete(s.objectIDsByGroup, text)
}

// Close releases connection-owned ids and subscriptions.
func (s *CordisDomSession) Close() {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	if s.unsubscribe != nil {
		s.unsubscribe()
		s.unsubscribe = nil
	}
	s.resetDocument()
	s.searches = map[string][]int64{}
}

func (s *CordisDomSession) execute(method string, params *sessionformat.Object) (*sessionformat.Object, error) {
	if _, readOnly := cordisDomReadOnlyMethods[method]; readOnly {
		return nil, fmt.Errorf("Cordis DOM projection is read-only")
	}
	switch method {
	case "DOM.enable":
		s.enabled = true
		return sessionformat.NewObject(), nil
	case "DOM.disable":
		s.enabled = false
		s.resetDocument()
		return sessionformat.NewObject(), nil
	case "DOM.getDocument":
		depth, err := domDepthParam(params, CordisDomDefaultDocumentDepth)
		if err != nil {
			return nil, err
		}
		s.enabled = true
		s.nodesSent = map[int64]struct{}{}
		s.childrenSent = map[int64]struct{}{}
		root := s.backend.Document().Root
		return sessionformat.NewObject("root", s.serialize(&root, 0, depth, true)), nil
	case "DOM.requestChildNodes":
		node, err := s.fromNodeID(params.At("nodeId"))
		if err != nil {
			return nil, err
		}
		depth, err := domDepthParam(params, 1)
		if err != nil {
			return nil, err
		}
		s.pushChildNodes(node, depth)
		return sessionformat.NewObject(), nil
	case "DOM.describeNode":
		node, err := s.selectNode(params)
		if err != nil {
			return nil, err
		}
		depth, err := domDepthParam(params, 1)
		if err != nil {
			return nil, err
		}
		return sessionformat.NewObject("node", s.serialize(node, s.parentNodeID(node), depth, false)), nil
	case "DOM.getAttributes":
		node, err := s.fromNodeID(params.At("nodeId"))
		if err != nil {
			return nil, err
		}
		attributes := make([]sessionformat.Value, 0, len(node.Attributes)*2)
		for _, attribute := range node.Attributes {
			attributes = append(attributes, attribute[0], attribute[1])
		}
		return sessionformat.NewObject("attributes", attributes), nil
	case "DOM.getOuterHTML":
		node, err := s.selectNode(params)
		if err != nil {
			return nil, err
		}
		return sessionformat.NewObject("outerHTML", domOuterHTML(*node, "")), nil
	case "DOM.pushNodesByBackendIdsToFrontend":
		items, ok := params.At("backendNodeIds").([]any)
		if !ok {
			return nil, fmt.Errorf("backendNodeIds must be an array")
		}
		nodeIDs := make([]sessionformat.Value, len(items))
		document := s.backend.Document()
		for index, item := range items {
			number, ok := safeInteger(item)
			if !ok || number < 1 {
				nodeIDs[index] = float64(0)
				continue
			}
			node, found := document.ByBackendID[number]
			if !found {
				nodeIDs[index] = float64(0)
				continue
			}
			s.pushNodePath(&node)
			nodeIDs[index] = float64(s.nodeID(&node))
		}
		return sessionformat.NewObject("nodeIds", nodeIDs), nil
	case "DOM.resolveNode":
		return nil, fmt.Errorf("DOM.resolveNode must be resolved outside the session lock")
	case "DOM.requestNode":
		objectID, err := stringParam(params, "objectId")
		if err != nil {
			return nil, err
		}
		if _, err := CdpStringID(objectID, "objectId"); err != nil {
			return nil, err
		}
		binding, ok := s.backendByObjectID[objectID]
		if !ok {
			return nil, fmt.Errorf("RemoteObject is not a current Cordis node")
		}
		node, found := s.backend.Document().ByBackendID[binding.backendNodeID]
		if !found {
			return nil, fmt.Errorf("Cordis node is no longer available")
		}
		s.pushNodePath(&node)
		return sessionformat.NewObject("nodeId", float64(s.nodeID(&node))), nil
	case "DOM.performSearch":
		query, err := stringParam(params, "query")
		if err != nil {
			return nil, err
		}
		lowered := strings.ToLower(query)
		document := s.backend.Document()
		backendIDs := sortedBackendIDs(document)
		nodeIDs := make([]int64, 0, len(backendIDs))
		for _, backendID := range backendIDs {
			node := document.ByBackendID[backendID]
			if node.Name == "#document" || !strings.Contains(domSearchable(node), lowered) {
				continue
			}
			nodeIDs = append(nodeIDs, s.nodeID(&node))
		}
		searchID := fmt.Sprintf("cordis-search-%d", s.nextSearchID)
		s.nextSearchID++
		s.searches[searchID] = nodeIDs
		return sessionformat.NewObject("searchId", searchID, "resultCount", float64(len(nodeIDs))), nil
	case "DOM.getSearchResults":
		searchID, err := stringParam(params, "searchId")
		if err != nil {
			return nil, err
		}
		fromIndex, err := nonNegativeIntegerParam(params, "fromIndex")
		if err != nil {
			return nil, err
		}
		toIndex, err := nonNegativeIntegerParam(params, "toIndex")
		if err != nil {
			return nil, err
		}
		ids := s.searches[searchID]
		start := int(math.Min(float64(fromIndex), float64(len(ids))))
		end := int(math.Min(float64(toIndex), float64(len(ids))))
		if end < start {
			end = start
		}
		nodeIDs := ids[start:end]
		for _, nodeID := range nodeIDs {
			backendID, ok := s.backendByNodeID[nodeID]
			if !ok {
				continue
			}
			node, found := s.backend.Document().ByBackendID[backendID]
			if found {
				s.pushNodePath(&node)
			}
		}
		values := make([]sessionformat.Value, len(nodeIDs))
		for index, nodeID := range nodeIDs {
			values[index] = float64(nodeID)
		}
		return sessionformat.NewObject("nodeIds", values), nil
	case "DOM.discardSearchResults":
		searchID, err := stringParam(params, "searchId")
		if err != nil {
			return nil, err
		}
		delete(s.searches, searchID)
		return sessionformat.NewObject(), nil
	case "DOM.setInspectedNode":
		if _, err := s.fromNodeID(params.At("nodeId")); err != nil {
			return nil, err
		}
		return sessionformat.NewObject(), nil
	case "DOM.getBoxModel", "DOM.getNodeForLocation":
		return nil, fmt.Errorf("Cordis semantic nodes do not have browser layout geometry")
	default:
		return nil, fmt.Errorf("Method not found: %s", method)
	}
}

// resolveNodeCommand resolves DOM.resolveNode without holding the session lock
// across the realm evaluation.
func (s *CordisDomSession) resolveNodeCommand(params *sessionformat.Object) (*sessionformat.Object, error) {
	s.mutex.Lock()
	node, err := s.selectNode(params)
	if err != nil {
		s.mutex.Unlock()
		return nil, err
	}
	group, err := optionalStringParam(params, "objectGroup")
	if err != nil {
		s.mutex.Unlock()
		return nil, err
	}
	selected := *node
	s.mutex.Unlock()
	remote, err := s.resolveNode(selected, group)
	if err != nil {
		return nil, err
	}
	s.mutex.Lock()
	err = s.bindObjectID(mustObjectID(remote), selected, group)
	s.mutex.Unlock()
	if err != nil {
		return nil, err
	}
	return sessionformat.NewObject("object", remote), nil
}

func mustObjectID(remote *sessionformat.Object) string {
	objectID, _ := remote.At("objectId").(string)
	return objectID
}

func (s *CordisDomSession) resolveNode(node CordisDomNode, objectGroup *string) (*sessionformat.Object, error) {
	route := node.Object
	if route == nil {
		return nil, fmt.Errorf("Structural Cordis node has no live Runtime object")
	}
	if route.Connection.State == "disconnected" {
		return nil, fmt.Errorf("Cordis realm is disconnected")
	}
	expression := RealmObjectExpression(InspectorObjectReference{
		RegistryID: route.Snapshot.ObjectRegistryID, Handle: route.Node.ObjectHandle,
	})
	remote, err := s.runtime.ResolveObject(route.Source, expression, objectGroup)
	if err != nil {
		return nil, err
	}
	objectID, _ := remote.At("objectId").(string)
	if objectID == "" {
		return nil, fmt.Errorf("Cordis object lookup returned no RemoteObjectId")
	}
	if _, err := CdpStringID(objectID, "objectId"); err != nil {
		return nil, err
	}
	if err := s.bindObjectID(objectID, node, objectGroup); err != nil {
		return nil, err
	}
	presentation := domPresentation(node)
	object := sessionformat.NewObject()
	for _, key := range remote.Keys() {
		item, _ := remote.Get(key)
		object.Set(key, item)
	}
	object.Set("subtype", presentation.Subtype)
	object.Set("className", presentation.ClassName)
	object.Set("description", presentation.Description)
	return object, nil
}

func (s *CordisDomSession) bindObjectID(objectID string, node CordisDomNode, group *string) error {
	if node.Object == nil {
		return fmt.Errorf("Structural Cordis node cannot bind a Runtime object")
	}
	source := node.Object.Source
	s.backendByObjectID[objectID] = boundDomObject{
		backendNodeID: node.BackendNodeID, sourceID: source.SourceID, generation: source.Generation,
	}
	if group == nil {
		return nil
	}
	ids, ok := s.objectIDsByGroup[*group]
	if !ok {
		ids = map[string]struct{}{}
		s.objectIDsByGroup[*group] = ids
	}
	ids[objectID] = struct{}{}
	return nil
}

func (s *CordisDomSession) selectNode(params *sessionformat.Object) (*CordisDomNode, error) {
	if raw, has := params.Get("nodeId"); has && raw != nil {
		return s.fromNodeID(raw)
	}
	if raw, has := params.Get("backendNodeId"); has && raw != nil {
		number, ok := safeInteger(raw)
		if ok && number >= 1 {
			if node, found := s.backend.Document().ByBackendID[number]; found {
				return &node, nil
			}
		}
	}
	if raw, has := params.Get("objectId"); has && raw != nil {
		if text, ok := raw.(string); ok {
			if _, err := CdpStringID(text, "objectId"); err == nil {
				if binding, found := s.backendByObjectID[text]; found {
					if node, ok := s.backend.Document().ByBackendID[binding.backendNodeID]; ok {
						return &node, nil
					}
				}
			}
		}
	}
	return nil, fmt.Errorf("Cordis node is not available")
}

func (s *CordisDomSession) fromNodeID(value sessionformat.Value) (*CordisDomNode, error) {
	number, ok := safeInteger(value)
	if !ok {
		return nil, fmt.Errorf("nodeId must be an integer")
	}
	if _, err := CdpNumericID(number, "nodeId"); err != nil {
		return nil, err
	}
	backendID, ok := s.backendByNodeID[number]
	if ok {
		if node, found := s.backend.Document().ByBackendID[backendID]; found {
			return &node, nil
		}
	}
	return nil, fmt.Errorf("Cordis NodeId is not available in this document")
}

func (s *CordisDomSession) serialize(node *CordisDomNode, parentID int64, remaining float64, delivery bool) *sessionformat.Object {
	nodeID := s.nodeID(node)
	isDocument := node.Name == "#document"
	withChildren := remaining > 0
	if delivery {
		s.nodesSent[node.BackendNodeID] = struct{}{}
		if withChildren {
			s.childrenSent[node.BackendNodeID] = struct{}{}
		}
	}
	nodeName := node.Name
	localName := node.Name
	if isDocument {
		nodeName = "#document"
		localName = ""
	} else {
		nodeName = strings.ToUpper(node.Name)
	}
	object := sessionformat.NewObject(
		"nodeId", float64(nodeID),
		"backendNodeId", float64(node.BackendNodeID),
		"nodeType", float64(1),
	)
	if isDocument {
		object.Set("nodeType", float64(9))
	}
	object.Set("nodeName", nodeName)
	object.Set("localName", localName)
	object.Set("nodeValue", "")
	if parentID != 0 {
		object.Set("parentId", float64(parentID))
	}
	if isDocument {
		object.Set("documentURL", "dsh://cordis")
		object.Set("baseURL", "dsh://cordis")
	}
	object.Set("childNodeCount", float64(len(node.Children)))
	if withChildren {
		children := make([]sessionformat.Value, len(node.Children))
		for index := range node.Children {
			children[index] = s.serialize(&node.Children[index], nodeID, remaining-1, delivery)
		}
		object.Set("children", children)
	}
	attributes := make([]sessionformat.Value, 0, len(node.Attributes)*2)
	for _, attribute := range node.Attributes {
		attributes = append(attributes, attribute[0], attribute[1])
	}
	object.Set("attributes", attributes)
	return object
}

func (s *CordisDomSession) pushChildNodes(node *CordisDomNode, depth float64) {
	if depth <= 0 {
		return
	}
	if _, sent := s.childrenSent[node.BackendNodeID]; sent {
		for index := range node.Children {
			s.pushChildNodes(&node.Children[index], depth-1)
		}
		return
	}
	parentID := s.nodeID(node)
	s.childrenSent[node.BackendNodeID] = struct{}{}
	nodes := make([]sessionformat.Value, len(node.Children))
	for index := range node.Children {
		nodes[index] = s.serialize(&node.Children[index], parentID, depth-1, true)
	}
	s.transport.Send(sessionformat.NewObject(
		"method", "DOM.setChildNodes",
		"params", sessionformat.NewObject("parentId", float64(parentID), "nodes", nodes),
	))
}

func (s *CordisDomSession) pushNodePath(node *CordisDomNode) {
	document := s.backend.Document()
	chain := make([]CordisDomNode, 0, 4)
	backendID, ok := document.ParentByBackendID[node.BackendNodeID]
	for ok {
		parent, found := document.ByBackendID[backendID]
		if !found {
			break
		}
		chain = append([]CordisDomNode{parent}, chain...)
		backendID, ok = document.ParentByBackendID[parent.BackendNodeID]
	}
	for index := range chain {
		s.pushChildNodes(&chain[index], 1)
	}
}

func (s *CordisDomSession) forgetSubtree(node *CordisDomNode) {
	delete(s.nodesSent, node.BackendNodeID)
	delete(s.childrenSent, node.BackendNodeID)
	for index := range node.Children {
		s.forgetSubtree(&node.Children[index])
	}
}

func (s *CordisDomSession) nodeID(node *CordisDomNode) int64 {
	if nodeID, ok := s.nodeIDByBackend[node.BackendNodeID]; ok {
		return nodeID
	}
	nodeID := s.nextNodeID
	s.nextNodeID++
	s.nodeIDByBackend[node.BackendNodeID] = nodeID
	s.backendByNodeID[nodeID] = node.BackendNodeID
	return nodeID
}

func (s *CordisDomSession) parentNodeID(node *CordisDomNode) int64 {
	document := s.backend.Document()
	parentID, ok := document.ParentByBackendID[node.BackendNodeID]
	if !ok {
		return 0
	}
	parent, found := document.ByBackendID[parentID]
	if !found {
		return 0
	}
	return s.nodeID(&parent)
}

func (s *CordisDomSession) resetDocument() {
	s.nodeIDByBackend = map[int64]int64{}
	s.backendByNodeID = map[int64]int64{}
	s.backendByObjectID = map[string]boundDomObject{}
	s.objectIDsByGroup = map[string]map[string]struct{}{}
	s.searches = map[string][]int64{}
	s.nodesSent = map[int64]struct{}{}
	s.childrenSent = map[int64]struct{}{}
}

func (s *CordisDomSession) updateDocument(change CordisDomChange) {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	if change.Type == "source-disconnected" {
		s.releaseSourceObjects(change.Source)
		return
	}
	if s.enabled {
		changedCounts := map[int64]struct{}{}
		for _, mutation := range change.Mutations {
			if mutation.ParentBackendNodeID != 0 {
				if _, sent := s.childrenSent[mutation.ParentBackendNodeID]; !sent {
					changedCounts[mutation.ParentBackendNodeID] = struct{}{}
					continue
				}
			}
			if mutation.ParentBackendNodeID == 0 && mutation.Type != "document-updated" &&
				mutation.Type != "attribute-modified" && mutation.Type != "attribute-removed" {
				continue
			}
			s.sendMutation(mutation)
		}
		for backendID := range changedCounts {
			nodeID, ok := s.sentNodeID(backendID)
			if !ok {
				continue
			}
			node, found := s.backend.Document().ByBackendID[backendID]
			if !found {
				continue
			}
			s.transport.Send(sessionformat.NewObject(
				"method", "DOM.childNodeCountUpdated",
				"params", sessionformat.NewObject(
					"nodeId", float64(nodeID), "childNodeCount", float64(len(node.Children)),
				),
			))
		}
	}
	s.pruneDocumentState()
}

func (s *CordisDomSession) sentNodeID(backendNodeID int64) (int64, bool) {
	if _, sent := s.nodesSent[backendNodeID]; !sent {
		return 0, false
	}
	nodeID, ok := s.nodeIDByBackend[backendNodeID]
	return nodeID, ok
}

func (s *CordisDomSession) sendMutation(mutation CordisDomMutation) {
	switch mutation.Type {
	case "document-updated":
		s.resetDocument()
		s.transport.Send(sessionformat.NewObject("method", "DOM.documentUpdated", "params", sessionformat.NewObject()))
	case "child-inserted":
		parentNodeID, ok := s.sentNodeID(mutation.ParentBackendNodeID)
		if !ok {
			return
		}
		previousNodeID := int64(0)
		if mutation.PreviousBackendNodeID != 0 {
			previousNodeID, ok = s.sentNodeID(mutation.PreviousBackendNodeID)
			if !ok {
				return
			}
		}
		s.forgetSubtree(mutation.Node)
		s.transport.Send(sessionformat.NewObject(
			"method", "DOM.childNodeInserted",
			"params", sessionformat.NewObject(
				"parentNodeId", float64(parentNodeID),
				"previousNodeId", float64(previousNodeID),
				"node", s.serialize(mutation.Node, parentNodeID, 0, true),
			),
		))
	case "child-removed":
		parentNodeID, parentOK := s.sentNodeID(mutation.ParentBackendNodeID)
		nodeID, nodeOK := s.sentNodeID(mutation.Node.BackendNodeID)
		s.forgetSubtree(mutation.Node)
		if !parentOK || !nodeOK {
			return
		}
		s.transport.Send(sessionformat.NewObject(
			"method", "DOM.childNodeRemoved",
			"params", sessionformat.NewObject("parentNodeId", float64(parentNodeID), "nodeId", float64(nodeID)),
		))
	case "children-replaced":
		parentNodeID, ok := s.sentNodeID(mutation.ParentBackendNodeID)
		if !ok {
			return
		}
		for index := range mutation.Children {
			s.forgetSubtree(&mutation.Children[index])
		}
		s.childrenSent[mutation.ParentBackendNodeID] = struct{}{}
		nodes := make([]sessionformat.Value, len(mutation.Children))
		for index := range mutation.Children {
			nodes[index] = s.serialize(&mutation.Children[index], parentNodeID, 0, true)
		}
		s.transport.Send(sessionformat.NewObject(
			"method", "DOM.setChildNodes",
			"params", sessionformat.NewObject("parentId", float64(parentNodeID), "nodes", nodes),
		))
	case "attribute-modified":
		nodeID, ok := s.sentNodeID(mutation.BackendNodeID)
		if !ok {
			return
		}
		s.transport.Send(sessionformat.NewObject(
			"method", "DOM.attributeModified",
			"params", sessionformat.NewObject(
				"nodeId", float64(nodeID), "name", mutation.Name, "value", mutation.Value,
			),
		))
	case "attribute-removed":
		nodeID, ok := s.sentNodeID(mutation.BackendNodeID)
		if !ok {
			return
		}
		s.transport.Send(sessionformat.NewObject(
			"method", "DOM.attributeRemoved",
			"params", sessionformat.NewObject("nodeId", float64(nodeID), "name", mutation.Name),
		))
	}
}

func (s *CordisDomSession) pruneDocumentState() {
	document := s.backend.Document()
	for backendID, nodeID := range s.nodeIDByBackend {
		if _, ok := document.ByBackendID[backendID]; ok {
			continue
		}
		delete(s.nodeIDByBackend, backendID)
		delete(s.backendByNodeID, nodeID)
		delete(s.nodesSent, backendID)
	}
	for backendID := range s.childrenSent {
		if _, ok := document.ByBackendID[backendID]; !ok {
			delete(s.childrenSent, backendID)
		}
	}
	for objectID, binding := range s.backendByObjectID {
		node, found := document.ByBackendID[binding.backendNodeID]
		if found && node.Object != nil && node.Object.Source.SourceID == binding.sourceID &&
			node.Object.Source.Generation == binding.generation {
			continue
		}
		delete(s.backendByObjectID, objectID)
		for group, ids := range s.objectIDsByGroup {
			delete(ids, objectID)
			if len(ids) == 0 {
				delete(s.objectIDsByGroup, group)
			}
		}
	}
	for searchID, nodeIDs := range s.searches {
		retained := make([]int64, 0, len(nodeIDs))
		for _, nodeID := range nodeIDs {
			backendID, ok := s.backendByNodeID[nodeID]
			if !ok {
				continue
			}
			if _, found := document.ByBackendID[backendID]; found {
				retained = append(retained, nodeID)
			}
		}
		s.searches[searchID] = retained
	}
}

func (s *CordisDomSession) releaseSourceObjects(source SourceDescriptor) {
	for objectID, binding := range s.backendByObjectID {
		if binding.sourceID != source.SourceID || binding.generation != source.Generation {
			continue
		}
		delete(s.backendByObjectID, objectID)
		for group, ids := range s.objectIDsByGroup {
			delete(ids, objectID)
			if len(ids) == 0 {
				delete(s.objectIDsByGroup, group)
			}
		}
	}
}

func domOuterHTML(node CordisDomNode, indent string) string {
	attributes := make([]string, len(node.Attributes))
	for index, attribute := range node.Attributes {
		attributes[index] = " " + attribute[0] + "=" + quoteJSONString(attribute[1])
	}
	rendered := strings.Join(attributes, "")
	if len(node.Children) == 0 {
		return indent + "<" + node.Name + rendered + " />"
	}
	children := make([]string, len(node.Children))
	for index := range node.Children {
		children[index] = domOuterHTML(node.Children[index], indent+"  ")
	}
	return indent + "<" + node.Name + rendered + ">\n" + strings.Join(children, "\n") +
		"\n" + indent + "</" + node.Name + ">"
}

func domSearchable(node CordisDomNode) string {
	attributes := make([]string, 0, len(node.Attributes)*2)
	for _, attribute := range node.Attributes {
		attributes = append(attributes, attribute[0], attribute[1])
	}
	return strings.ToLower(node.Name + " " + node.Description + " " + strings.Join(attributes, " "))
}

func domPresentation(node CordisDomNode) *RuntimeObjectPresentation {
	className := "Context"
	if node.Object != nil && node.Object.Node.Kind == "fiber" {
		className = "Fiber"
	}
	return &RuntimeObjectPresentation{Subtype: "node", ClassName: className, Description: node.Description}
}

func sortedBackendIDs(document CordisDomDocument) []int64 {
	ids := make([]int64, 0, len(document.ByBackendID))
	for id := range document.ByBackendID {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(left, right int) bool { return ids[left] < ids[right] })
	return ids
}

func domDepthParam(params *sessionformat.Object, fallback float64) (float64, error) {
	raw, has := params.Get("depth")
	if !has || raw == nil {
		return fallback, nil
	}
	number, ok := raw.(float64)
	if !ok {
		return 0, fmt.Errorf("depth must be -1 or a positive integer")
	}
	if number == -1 {
		return math.Inf(1), nil
	}
	integer, ok := safeInteger(raw)
	if !ok || integer < 1 {
		return 0, fmt.Errorf("depth must be -1 or a positive integer")
	}
	return float64(integer), nil
}

func nonNegativeIntegerParam(params *sessionformat.Object, name string) (int64, error) {
	raw, has := params.Get(name)
	if !has || raw == nil {
		return 0, fmt.Errorf("%s must be a non-negative integer", name)
	}
	number, ok := safeInteger(raw)
	if !ok || number < 0 {
		return 0, fmt.Errorf("%s must be a non-negative integer", name)
	}
	return number, nil
}

func stringParam(params *sessionformat.Object, name string) (string, error) {
	raw, _ := params.Get(name)
	text, ok := raw.(string)
	if !ok {
		return "", fmt.Errorf("%s must be a string", name)
	}
	return text, nil
}

func optionalStringParam(params *sessionformat.Object, name string) (*string, error) {
	raw, has := params.Get(name)
	if !has || raw == nil {
		return nil, nil
	}
	text, ok := raw.(string)
	if !ok {
		return nil, fmt.Errorf("%s must be a string", name)
	}
	return &text, nil
}
