// Port of DSH packages/typert/protocol/src/owned-value.ts.

package protocol

import "sync"

// TypertOwnedValue is a borrowed payload paired with the invocation owner's
// idempotent cleanup.
type TypertOwnedValue[V any] struct {
	Value   V
	once    sync.Once
	release func()
}

// NewTypertOwnedValue transfers cleanup ownership of value without adding a
// reference count; release runs at most once.
func NewTypertOwnedValue[V any](value V, release func()) *TypertOwnedValue[V] {
	return &TypertOwnedValue[V]{Value: value, release: release}
}

// Dispose releases the value once.
func (o *TypertOwnedValue[V]) Dispose() {
	o.once.Do(func() {
		if o.release != nil {
			o.release()
		}
	})
}

// isOwned marks owned values for IsTypertOwnedValue.
func (o *TypertOwnedValue[V]) isOwned() {}

// OwnedValue is any TypertOwnedValue regardless of its payload type.
type OwnedValue interface {
	Dispose()
	isOwned()
}

// IsTypertOwnedValue reports whether value carries invocation cleanup.
func IsTypertOwnedValue(value any) bool {
	_, ok := value.(OwnedValue)
	return ok
}
