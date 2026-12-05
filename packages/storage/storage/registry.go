// Port of DSH packages/storage/storage/src/registry.ts.
//
// Named backend registry of the storage hub.

package storage

import (
	"fmt"
	"strings"
	"sync"
)

// BackendRegistry is the mutable name → backend table. Multiple backends stay
// mounted side by side; which backend serves which consumer is the
// consumer's configuration (e.g. the domain layer's route table), never a
// hub-global choice.
type BackendRegistry struct {
	mu       sync.Mutex
	names    []string
	backends map[string]StorageBackend
}

// NewBackendRegistry returns an empty registry.
func NewBackendRegistry() *BackendRegistry {
	return &BackendRegistry{backends: map[string]StorageBackend{}}
}

// Register registers a named backend. Registration is an effect: the
// returned disposer removes the name. Disposal does NOT close the backend —
// the owning plugin closes it after unregistering.
func (r *BackendRegistry) Register(name string, backend StorageBackend) (func(), error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.backends[name]; ok {
		return nil, NewStorageError(CodeDuplicateBackend, fmt.Sprintf("storage backend '%s' is already registered", name), nil)
	}
	r.backends[name] = backend
	r.names = append(r.names, name)
	return func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		// Remove only this registration's contribution: after dispose +
		// re-register, a stale disposer firing again must not remove the
		// successor.
		if current, ok := r.backends[name]; ok && current == backend {
			delete(r.backends, name)
			for i, n := range r.names {
				if n == name {
					r.names = append(r.names[:i:i], r.names[i+1:]...)
					break
				}
			}
		}
	}, nil
}

// Get resolves a backend by name.
func (r *BackendRegistry) Get(name string) (StorageBackend, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	backend, ok := r.backends[name]
	if !ok {
		registered := strings.Join(r.names, ", ")
		if registered == "" {
			registered = "none"
		}
		return nil, NewStorageError(CodeBackendNotFound, fmt.Sprintf("storage backend '%s' is not registered (registered: %s)", name, registered), nil)
	}
	return backend, nil
}

// Names returns the registered backend names, for diagnostics.
func (r *BackendRegistry) Names() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string{}, r.names...)
}
