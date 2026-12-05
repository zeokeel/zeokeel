// Port of DSH packages/storage/storage/src/index.ts.
//
// Storage hub (`ctx.storage`): a named backend registry plus mounted
// data-form facilities. The hub itself performs no IO — backends own media,
// data forms (the domain layer first) own semantics.

package storage

import (
	"fmt"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"
)

// ServiceName is the Cordis service name of the hub.
const ServiceName = "storage"

// Key is the `storage` service.
var Key = cordis.NewServiceKey[*Storage](ServiceName)

// StorageBackendServiceKey derives the Cordis lifecycle service that one
// named backend plugin provides. Domain-form providers inject these keys so
// activation cannot race backend registration even though callers continue
// resolving backends through the storage registry.
func StorageBackendServiceKey(name string) string { return "storage.backend." + name }

// BackendServiceKey is the typed key of StorageBackendServiceKey(name).
func BackendServiceKey(name string) cordis.ServiceKey[StorageBackend] {
	return cordis.NewServiceKey[StorageBackend](StorageBackendServiceKey(name))
}

// Storage is the storage hub service. Backends register under Backend; data
// forms mount under their form key and are reached through Form (DSH
// `ctx.storage.<form>`; the domain form is `storagedomain.Of`).
type Storage struct {
	// Backend is the named backend table; multiple backends stay mounted side
	// by side.
	Backend *BackendRegistry

	mu    sync.Mutex
	forms map[string]any
}

// New returns an empty hub.
func New() *Storage {
	return &Storage{Backend: NewBackendRegistry(), forms: map[string]any{}}
}

// Mount mounts a data-form facility on the hub. Mounting is an effect: the
// returned disposer unmounts the form. facility must be comparable (a
// pointer).
func (s *Storage) Mount(form string, facility any) (func(), error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.forms[form]; ok {
		return nil, NewStorageError(CodeDuplicateMount, fmt.Sprintf("storage form '%s' is already mounted", form), nil)
	}
	s.forms[form] = facility
	return func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		// Same stale-disposer guard as BackendRegistry.Register.
		if current, ok := s.forms[form]; ok && current == facility {
			delete(s.forms, form)
		}
	}, nil
}

// Form resolves a mounted data form.
func (s *Storage) Form(form string) (any, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	facility, ok := s.forms[form]
	if !ok {
		return nil, NewStorageError(CodeFormNotMounted, fmt.Sprintf("storage form '%s' is not mounted", form), nil)
	}
	return facility, nil
}

// Plugin is the `storage` service plugin (DSH default-exports the Storage
// service class).
type Plugin struct{}

// Name implements cordis.Plugin.
func (Plugin) Name() string { return ServiceName }

// Activate implements cordis.Plugin.
func (Plugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	_, err := ctx.Provide(Key, New())
	return err
}
