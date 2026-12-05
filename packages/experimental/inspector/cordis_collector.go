// Port of DSH packages/experimental/inspector/src/shared/cordis/collector.ts and
// src/shared/cordis/object-registry.ts.
//
// Shared Host projection from live Cordis objects to a bounded semantic tree,
// plus the realm-local table that keeps the objects a snapshot names alive.
//
// DSH discovers contexts by walking the prototype chain and the Cordis
// internals (`registry.values()`, `events._hooks`). The Go kernel exposes the
// same relation as `Registry.Fibers()` with `Fiber.Parent()` and
// `Fiber.Context()`, so the tree is derived from fibers instead of prototypes
// (PARITY 偏差: same tree, one derivation path).

package inspector

import (
	"fmt"
	"sort"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"
)

// CordisTreeLimits are the bounds applied before one snapshot enters a source
// frame.
type CordisTreeLimits struct {
	// MaxNodes bounds Context and Fiber nodes.
	MaxNodes int
	// MaxBytes bounds the encoded snapshot.
	MaxBytes int
}

// RealmObjectRegistry is one realm's bounded table of objects retained by its
// latest semantic snapshot.
type RealmObjectRegistry struct {
	mutex    sync.Mutex
	id       string
	handles  map[any]string
	retained map[string]any
	next     int
	disposed bool
}

// NewRealmObjectRegistry creates an empty realm table.
func NewRealmObjectRegistry() *RealmObjectRegistry {
	return &RealmObjectRegistry{
		id:       mustInspectorIDString(fmt.Sprintf("registry-%s", RandomUUID()), "registryId"),
		handles:  map[any]string{},
		retained: map[string]any{},
	}
}

func mustInspectorIDString(value string, label string) string {
	id, err := InspectorIDOf[struct{ ID string }](value, label)
	if err != nil {
		panic(err)
	}
	return id
}

// ID is the realm-unique identity carried by every reference from this table.
func (r *RealmObjectRegistry) ID() string {
	if r == nil {
		return ""
	}
	return r.id
}

// begin starts one replacement generation.
func (r *RealmObjectRegistry) begin() (*realmObjectGeneration, error) {
	r.mutex.Lock()
	defer r.mutex.Unlock()
	if r.disposed {
		return nil, fmt.Errorf("inspector: realm object registry is disposed")
	}
	return &realmObjectGeneration{owner: r, retained: map[string]any{}}, nil
}

// resolve returns the live object behind one committed handle.
func (r *RealmObjectRegistry) resolve(handle string) (any, bool) {
	r.mutex.Lock()
	defer r.mutex.Unlock()
	value, ok := r.retained[handle]
	return value, ok
}

// close removes the table and releases every strong reference.
func (r *RealmObjectRegistry) close() {
	r.mutex.Lock()
	defer r.mutex.Unlock()
	if r.disposed {
		return
	}
	r.disposed = true
	r.retained = map[string]any{}
}

func (r *RealmObjectRegistry) retain(value any, next map[string]any) ObjectReference {
	r.mutex.Lock()
	defer r.mutex.Unlock()
	handle, known := r.handles[value]
	if !known {
		r.next++
		handle = mustInspectorIDString(fmt.Sprintf("object-%d", r.next), "objectHandle")
		r.handles[value] = handle
	}
	next[handle] = value
	return ObjectReference{RegistryID: r.id, Handle: handle}
}

func (r *RealmObjectRegistry) commit(next map[string]any) {
	r.mutex.Lock()
	defer r.mutex.Unlock()
	r.retained = next
}

type realmObjectGeneration struct {
	owner     *RealmObjectRegistry
	retained  map[string]any
	committed bool
}

func (g *realmObjectGeneration) retain(value any) ObjectReference {
	return g.owner.retain(value, g.retained)
}

func (g *realmObjectGeneration) release(handle string) {
	delete(g.retained, handle)
}

func (g *realmObjectGeneration) commit() {
	if g.committed {
		return
	}
	g.committed = true
	g.owner.commit(g.retained)
}

// CordisTreeCollector retains Contexts and Fibers for one inspected realm.
type CordisTreeCollector struct {
	mutex    sync.Mutex
	root     cordis.Context
	limits   CordisTreeLimits
	objects  *RealmObjectRegistry
	revision int64
	closed   bool
}

// NewCordisTreeCollector creates a collector over one realm root.
func NewCordisTreeCollector(root cordis.Context, limits CordisTreeLimits) *CordisTreeCollector {
	return &CordisTreeCollector{root: root, limits: limits, objects: NewRealmObjectRegistry()}
}

// Objects is the live-object table replaced atomically with each snapshot.
func (c *CordisTreeCollector) Objects() *RealmObjectRegistry { return c.objects }

// Snapshot captures the current reachable Context/Fiber tree.
func (c *CordisTreeCollector) Snapshot() (CordisTreeSnapshot, error) {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	collected, truncated := collectContexts(c.root)
	generation, err := c.objects.begin()
	if err != nil {
		return CordisTreeSnapshot{}, err
	}
	nodeCount := 0

	var contextNode func(info *contextInfo) (*mutableTreeNode, bool)
	var fiberNode func(fiber *cordis.Fiber, owned *contextInfo) (*mutableTreeNode, bool)
	contextNode = func(info *contextInfo) (*mutableTreeNode, bool) {
		if nodeCount >= c.limits.MaxNodes {
			truncated = true
			return nil, false
		}
		nodeCount++
		node := &mutableTreeNode{
			kind:   "context",
			handle: generation.retain(info.value).Handle,
			owner:  info,
		}
		for _, child := range info.children {
			if child.fiber != nil {
				if projected, ok := fiberNode(child.fiber, child); ok {
					node.children = append(node.children, projected)
				}
				continue
			}
			if projected, ok := contextNode(child); ok {
				node.children = append(node.children, projected)
			}
		}
		return node, true
	}
	fiberNode = func(fiber *cordis.Fiber, owned *contextInfo) (*mutableTreeNode, bool) {
		uid, hasUID := fiber.UID()
		if !hasUID {
			return nil, false
		}
		if nodeCount+2 > c.limits.MaxNodes {
			truncated = true
			return nil, false
		}
		nodeCount++
		context, ok := contextNode(owned)
		if !ok {
			return nil, false
		}
		return &mutableTreeNode{
			kind:     "fiber",
			handle:   generation.retain(fiber).Handle,
			uid:      int64(uid),
			children: []*mutableTreeNode{context},
			owner:    owned,
		}, true
	}

	root, ok := contextNode(collected)
	if !ok {
		return CordisTreeSnapshot{}, fmt.Errorf("inspector: maxNodes cannot retain the root Context")
	}
	c.revision++
	snapshot := CordisTreeSnapshot{
		Revision:         c.revision,
		ObjectRegistryID: c.objects.ID(),
		Root:             root.toNode(),
		Truncated:        truncated,
	}
	for JSONByteLength(snapshot.Object()) > c.limits.MaxBytes {
		removed := root.pruneLast()
		if len(removed) == 0 {
			break
		}
		for _, handle := range removed {
			generation.release(handle)
		}
		snapshot.Truncated = true
	}
	if JSONByteLength(snapshot.Object()) > c.limits.MaxBytes {
		return CordisTreeSnapshot{}, fmt.Errorf("inspector: Cordis root exceeds the source-frame byte limit")
	}
	generation.commit()
	return snapshot, nil
}

// Close releases every retained object and disables the collector.
func (c *CordisTreeCollector) Close() {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	if c.closed {
		return
	}
	c.closed = true
	c.objects.close()
}

type contextInfo struct {
	value    cordis.Context
	children []*contextInfo
	fiber    *cordis.Fiber
	fiberUID uint64
	hasFiber bool
}

type mutableTreeNode struct {
	kind     string
	handle   string
	uid      int64
	children []*mutableTreeNode
	owner    *contextInfo
}

func (n *mutableTreeNode) toNode() CordisTreeNode {
	node := CordisTreeNode{Kind: n.kind, ObjectHandle: n.handle, UID: n.uid}
	if len(n.children) > 0 {
		node.Children = make([]CordisTreeNode, len(n.children))
		for index, child := range n.children {
			node.Children[index] = child.toNode()
		}
	}
	return node
}

// pruneLast removes the last descendant and reports the handles that no longer
// appear in the tree.
func (n *mutableTreeNode) pruneLast() []string {
	if len(n.children) == 0 {
		return nil
	}
	child := n.children[len(n.children)-1]
	if child.kind == "context" {
		if nested := child.pruneLast(); len(nested) > 0 {
			return nested
		}
		n.children = n.children[:len(n.children)-1]
		return []string{child.handle}
	}
	owned := child.children[0]
	if nested := owned.pruneLast(); len(nested) > 0 {
		return nested
	}
	n.children = n.children[:len(n.children)-1]
	return []string{child.handle, owned.handle}
}

// collectContexts derives the reachable Context/Fiber tree from the kernel's
// fiber registry, which is the Go spelling of DSH's prototype +
// `registry.values()` + event-hook walk.
func collectContexts(root cordis.Context) (*contextInfo, bool) {
	infos := map[cordis.Context]*contextInfo{}
	truncated := false
	rootInfo := &contextInfo{value: root}
	infos[root] = rootInfo

	var ensure func(value cordis.Context, depth int) *contextInfo
	ensure = func(value cordis.Context, depth int) *contextInfo {
		if depth > 100 {
			truncated = true
			return nil
		}
		if existing, ok := infos[value]; ok {
			return existing
		}
		info := &contextInfo{value: value}
		infos[value] = info
		fiber := value.Fiber()
		if fiber == nil {
			return info
		}
		parent, ok := fiber.Parent()
		if !ok {
			return info
		}
		parentInfo := ensure(parent, depth+1)
		if parentInfo == nil {
			return nil
		}
		parentInfo.children = append(parentInfo.children, info)
		if uid, hasUID := fiber.UID(); hasUID {
			info.fiber = fiber
			info.fiberUID = uid
			info.hasFiber = true
		}
		return info
	}

	registry := root.Registry()
	if registry != nil {
		for _, fiber := range registry.Fibers() {
			if fiber == nil {
				continue
			}
			uid, hasUID := fiber.UID()
			if !hasUID || uid == 0 {
				continue
			}
			owned, ok := fiber.Context()
			if !ok {
				continue
			}
			ensure(owned, 0)
		}
	}
	for _, info := range infos {
		sort.SliceStable(info.children, func(left, right int) bool {
			return childOrder(info.children[left]) < childOrder(info.children[right])
		})
	}
	return rootInfo, truncated
}

func childOrder(info *contextInfo) uint64 {
	if info == nil || !info.hasFiber {
		return ^uint64(0)
	}
	return info.fiberUID
}
