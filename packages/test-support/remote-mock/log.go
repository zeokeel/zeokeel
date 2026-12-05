// Port of DSH packages/test-support/remote-mock/src/log.ts.
//
// What a RemoteMock saw: answered calls, opened streams, and requests without
// a rule.

package remotemock

import (
	"sort"
	"sync"
)

// Call states.
const (
	CallPending  = "pending"
	CallAnswered = "answered"
	CallFailed   = "failed"
)

// Stream states.
const (
	StreamOpen      = "open"
	StreamEnded     = "ended"
	StreamFailed    = "failed"
	StreamCancelled = "cancelled"
)

// LoggedCall is one unary call.
type LoggedCall struct {
	Endpoint string
	Args     []any
	State    string
	// Result is the answer once answered, or the failure once failed.
	Result any
	// Seq is the global order across calls and stream opens.
	Seq int
}

// LoggedStream is one stream open and its current state.
type LoggedStream struct {
	Endpoint string
	Args     []any
	State    string
	// Pushed counts items delivered to the consumer so far.
	Pushed int
	Seq    int
}

// LoggedMiss is one request that found no rule.
type LoggedMiss struct {
	Endpoint string
	Mode     string
}

// logStore is the mock's mutable log.
type logStore struct {
	mu      sync.Mutex
	calls   []*LoggedCall
	streams []*LoggedStream
	misses  []LoggedMiss
	seq     int
}

// newLogStore creates an empty log.
func newLogStore() *logStore { return &logStore{} }

// recordCall records one call whose rule was selected.
func (l *logStore) recordCall(endpoint string, args []any) *LoggedCall {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.seq++
	record := &LoggedCall{Endpoint: endpoint, Args: append([]any{}, args...), State: CallPending, Seq: l.seq}
	l.calls = append(l.calls, record)
	return record
}

// recordStream records one stream open.
func (l *logStore) recordStream(endpoint string, args []any) *LoggedStream {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.seq++
	record := &LoggedStream{Endpoint: endpoint, Args: append([]any{}, args...), State: StreamOpen, Seq: l.seq}
	l.streams = append(l.streams, record)
	return record
}

// recordMiss records one request without a rule.
func (l *logStore) recordMiss(endpoint, mode string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.misses = append(l.misses, LoggedMiss{Endpoint: endpoint, Mode: mode})
}

// Calls lists unary calls, oldest first, with their live state.
func (l *logStore) Calls(endpoint string) []LoggedCall {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := make([]LoggedCall, 0, len(l.calls))
	for _, record := range l.calls {
		if endpoint != "" && record.Endpoint != endpoint {
			continue
		}
		out = append(out, *record)
	}
	return out
}

// Streams lists stream opens, oldest first, with their live state.
func (l *logStore) Streams(endpoint string) []LoggedStream {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := make([]LoggedStream, 0, len(l.streams))
	for _, record := range l.streams {
		if endpoint != "" && record.Endpoint != endpoint {
			continue
		}
		out = append(out, *record)
	}
	return out
}

// Requests lists the first positional arg of every call and stream open,
// oldest first. Without an endpoint, the Gateway's own `$`-prefixed endpoints
// are excluded.
func (l *logStore) Requests(endpoint string) []any {
	l.mu.Lock()
	defer l.mu.Unlock()
	type entry struct {
		seq      int
		endpoint string
		args     []any
	}
	entries := make([]entry, 0, len(l.calls)+len(l.streams))
	for _, record := range l.calls {
		if endpoint != "" && record.Endpoint != endpoint {
			continue
		}
		entries = append(entries, entry{seq: record.Seq, endpoint: record.Endpoint, args: record.Args})
	}
	for _, record := range l.streams {
		if endpoint != "" && record.Endpoint != endpoint {
			continue
		}
		entries = append(entries, entry{seq: record.Seq, endpoint: record.Endpoint, args: record.Args})
	}
	sort.SliceStable(entries, func(left, right int) bool { return entries[left].seq < entries[right].seq })
	out := make([]any, 0, len(entries))
	for _, item := range entries {
		if endpoint == "" && len(item.endpoint) > 0 && item.endpoint[0] == '$' {
			continue
		}
		if len(item.args) == 0 {
			out = append(out, nil)
			continue
		}
		out = append(out, item.args[0])
	}
	return out
}

// Unmatched lists requests that found no rule, oldest first.
func (l *logStore) Unmatched() []LoggedMiss {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]LoggedMiss{}, l.misses...)
}
