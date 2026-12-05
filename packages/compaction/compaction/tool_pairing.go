// Port of DSH packages/compaction/compaction/src/tool-pairing.ts.
//
// Tool-pairing balance over a session surface. Compaction changes surface
// positions, so safe cuts are derived from tool-call/result content in
// current surface order rather than step markers.

package compaction

import (
	"fmt"
	"runtime"
	"slices"
	"sync"
	"weak"

	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

// PairingSession is what the balance helpers read: the current surface and
// exact event reads. *session.Session implements it.
type PairingSession interface {
	Surface() session.SessionSurface
	EventAt(seq session.SessionSeq) (session.SessionEvent, bool)
}

// balanceCache is the incremental balance state for one surface generation.
type balanceCache struct {
	// generation is the surface rewrite generation this state describes.
	generation int
	// cutBalanced is the balance of every surface cut in current order: N
	// sequences have N + 1 cuts.
	cutBalanced []bool
	// indexBySeq is each event seq's current surface position.
	indexBySeq map[session.SessionSeq]int
	// inProgressToolCalls is the open call count after the processed tail.
	inProgressToolCalls int
}

// balanceCaches is DSH's module WeakMap<Session, BalanceCache>: entries for
// *session.Session are weak; other PairingSession implementations (test
// doubles) are held by identity.
var balanceCaches struct {
	mu     sync.Mutex
	weak   map[weak.Pointer[session.Session]]*balanceCache
	strong map[PairingSession]*balanceCache
}

func cachedBalance(s PairingSession) *balanceCache {
	balanceCaches.mu.Lock()
	defer balanceCaches.mu.Unlock()
	if live, ok := s.(*session.Session); ok {
		return balanceCaches.weak[weak.Make(live)]
	}
	return balanceCaches.strong[s]
}

func storeBalance(s PairingSession, cache *balanceCache) {
	balanceCaches.mu.Lock()
	defer balanceCaches.mu.Unlock()
	if live, ok := s.(*session.Session); ok {
		key := weak.Make(live)
		if balanceCaches.weak == nil {
			balanceCaches.weak = map[weak.Pointer[session.Session]]*balanceCache{}
		}
		if _, exists := balanceCaches.weak[key]; !exists {
			runtime.AddCleanup(live, func(key weak.Pointer[session.Session]) {
				balanceCaches.mu.Lock()
				delete(balanceCaches.weak, key)
				balanceCaches.mu.Unlock()
			}, key)
		}
		balanceCaches.weak[key] = cache
		return
	}
	if balanceCaches.strong == nil {
		balanceCaches.strong = map[PairingSession]*balanceCache{}
	}
	balanceCaches.strong[s] = cache
}

// foldMu serializes cache folds (DSH runs them on one thread).
var foldMu sync.Mutex

// eventDelta is how one surface event changes the in-progress tool-call count.
func eventDelta(event session.SessionEvent) int {
	switch event.Type {
	case session.EventAssistantMessage:
		data, err := session.DecodeData[session.AssistantMessageData](event)
		if err != nil {
			return 0
		}
		count := 0
		for _, block := range data.Message.Content {
			if block.Type == llm.BlockToolCall {
				count++
			}
		}
		return count
	case session.EventToolResult:
		return -1
	default:
		return 0
	}
}

// extendCache folds surface sequences not yet in the cache into its state.
// The unseen tail is validated before the live cache changes, so a corrupt
// append cannot leave a partially advanced state behind.
func extendCache(s PairingSession, cache *balanceCache, seqs []session.SessionSeq) (*balanceCache, error) {
	processed := len(cache.cutBalanced) - 1
	tail := seqs[processed:]
	pendingCuts := make([]bool, 0, len(tail))
	inProgress := cache.inProgressToolCalls
	for _, seq := range tail {
		event, ok := s.EventAt(seq)
		if !ok || event.Seq != seq {
			return nil, fmt.Errorf("tool-pairing balance: surface seq %d has no matching session event (corrupt surface)", seq)
		}
		inProgress += eventDelta(event)
		if inProgress < 0 {
			return nil, fmt.Errorf("tool-pairing balance: tool/result at surface seq %d has no matching tool-call (corrupt surface)", seq)
		}
		pendingCuts = append(pendingCuts, inProgress == 0)
	}
	for offset, seq := range tail {
		cache.indexBySeq[seq] = processed + offset
	}
	cache.cutBalanced = append(slices.Clip(cache.cutBalanced), pendingCuts...)
	cache.inProgressToolCalls = inProgress
	return cache, nil
}

// syncedBalance returns balance state synchronized with the current surface.
func syncedBalance(s PairingSession) (*balanceCache, error) {
	surface := s.Surface()
	seqs := surface.Nodes()
	generation := surface.ReplaceGeneration()
	cached := cachedBalance(s)
	if cached == nil || cached.generation != generation || len(cached.cutBalanced)-1 > len(seqs) {
		// A rebuild is the same fold started from the empty-surface state,
		// whose single leading cut is trivially balanced.
		rebuilt, err := extendCache(s, &balanceCache{generation: generation, cutBalanced: []bool{true}, indexBySeq: map[session.SessionSeq]int{}}, seqs)
		if err != nil {
			return nil, err
		}
		storeBalance(s, rebuilt)
		return rebuilt, nil
	}
	if len(cached.cutBalanced)-1 < len(seqs) {
		return extendCache(s, cached, seqs)
	}
	return cached, nil
}

func cutBalance(s PairingSession, seq session.SessionSeq, offset int) (bool, error) {
	// Folds mutate a cached state in place; serialize them.
	foldMu.Lock()
	defer foldMu.Unlock()
	cache, err := syncedBalance(s)
	if err != nil {
		return false, err
	}
	index, ok := cache.indexBySeq[seq]
	if !ok || index+offset >= len(cache.cutBalanced) {
		return false, fmt.Errorf("tool-pairing balance: surface seq %d not found", seq)
	}
	return cache.cutBalanced[index+offset], nil
}

// ToolPairingBalancedBefore says whether the cut immediately before a current
// surface sequence is tool-pairing balanced (no unanswered tool call crosses
// it). It fails when the seq is absent from the current surface, a surface
// sequence has no matching log event, or a tool result has no preceding open
// call.
func ToolPairingBalancedBefore(s PairingSession, seq session.SessionSeq) (bool, error) {
	return cutBalance(s, seq, 0)
}

// ToolPairingBalancedAfter says whether the cut immediately after a current
// surface sequence is tool-pairing balanced; failures as
// ToolPairingBalancedBefore.
func ToolPairingBalancedAfter(s PairingSession, seq session.SessionSeq) (bool, error) {
	return cutBalance(s, seq, 1)
}
