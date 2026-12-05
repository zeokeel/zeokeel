// Port of DSH packages/experimental/cua/src/permission-store.ts.
//
// Profile-scoped application consent over the existing domain storage
// service.

package cua

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"regexp"
	"sync"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	appboot "github.com/zeokeel/zeokeel/packages/boot/app-boot"
	storagedomain "github.com/zeokeel/zeokeel/packages/storage/storage-domain"
	atomicwrite "github.com/zeokeel/zeokeel/packages/util/atomic-write"
)

var applicationIDPattern = regexp.MustCompile(`^[a-f0-9]{64}$`)

// sessionDecision is one session's application decision.
type sessionDecision struct {
	Identity CuaApplicationGrant `json:"identity"`
	// Decision is "allow", "deny" or "ask".
	Decision string  `json:"decision"`
	Revision float64 `json:"revision"`
}

// ApplicationPermission is one application's grants and revocation
// generations.
type ApplicationPermission struct {
	Attributes ApplicationAttributes        `json:"attributes,omitempty"`
	Revoked    float64                      `json:"revoked"`
	Always     *CuaApplicationGrant         `json:"always,omitempty"`
	Sessions   *orderedMap[sessionDecision] `json:"sessions"`
}

func (a ApplicationPermission) attributesOf() ApplicationAttributes { return a.Attributes }

// clone copies the record shallowly with its own sessions map.
func (a ApplicationPermission) clone() ApplicationPermission {
	a.Sessions = a.Sessions.Clone()
	return a
}

// PermissionState is the validated authoritative state; an empty migrated
// store never reimports legacy grants.
type PermissionState struct {
	Migrated     bool                               `json:"migrated"`
	Applications *orderedMap[ApplicationPermission] `json:"applications"`
}

func nonnegativeInt(v float64) bool { return v >= 0 && v == math.Trunc(v) && v <= maxSafeInteger }

func validateGrant(grant CuaApplicationGrant) error {
	if !applicationIDPattern.MatchString(string(grant.ID)) {
		return errors.New("invalid application id")
	}
	return nil
}

// validatePermissionState is the zod `state` schema with its superRefine.
func validatePermissionState(value PermissionState) error {
	if value.Applications == nil {
		return errors.New("applications: expected record")
	}
	for _, id := range value.Applications.Keys() {
		if !applicationIDPattern.MatchString(id) {
			return fmt.Errorf("applications: invalid key %q", id)
		}
		app, _ := value.Applications.Get(id)
		if !nonnegativeInt(app.Revoked) || app.Sessions == nil {
			return fmt.Errorf("applications.%s: invalid record", id)
		}
		for _, key := range app.Attributes.Keys() {
			values, _ := app.Attributes.Get(key)
			if key == "" {
				return errors.New("attributes: empty key")
			}
			for _, v := range values {
				if v == "" {
					return errors.New("attributes: empty value")
				}
			}
		}
		if app.Always != nil {
			if err := validateGrant(*app.Always); err != nil {
				return err
			}
		}
		mismatch := app.Always != nil && string(app.Always.ID) != id
		for _, sessionID := range app.Sessions.Keys() {
			session, _ := app.Sessions.Get(sessionID)
			if err := validateGrant(session.Identity); err != nil {
				return err
			}
			switch session.Decision {
			case "allow", "deny", "ask":
			default:
				return fmt.Errorf("invalid decision %q", session.Decision)
			}
			if !nonnegativeInt(session.Revision) {
				return errors.New("invalid revision")
			}
			if string(session.Identity.ID) != id {
				mismatch = true
			}
		}
		if mismatch {
			return errors.New("Application identity does not match its stored key")
		}
	}
	return nil
}

// PermissionTransaction is one locked storage operation, with writes
// returning only after durability.
type PermissionTransaction struct {
	State PermissionState
	Save  func(next PermissionState) error
}

// CuaPermissionStore opens fresh domain state under a profile lock for
// every decision and native operation. Without a profile, only
// process-local session decisions are writable. A profile requires domain
// storage.
type CuaPermissionStore struct {
	ctx       cordis.Context
	legacy    []CuaApplicationGrant
	wait      time.Duration
	directory string

	memoryMu sync.Mutex
	memory   PermissionState
	pending  sync.WaitGroup

	// hooks is a test-only seam standing in for the DSH tests' spies on
	// `persistent`, `withState` and `withApplication`; nil in production.
	hooks *permissionStoreHooks
}

// permissionStoreHooks observes or overrides store members in tests.
type permissionStoreHooks struct {
	// persistent replaces Persistent's capability check.
	persistent func() bool
	// transaction runs inside the lock before the operation and may wrap
	// tx.Save; an error fails the transaction without running it.
	transaction func(signal context.Context, tx *PermissionTransaction) error
	// application runs before withApplication acquires its lease; an error
	// fails it without running the operation.
	application func(id CuaApplicationId, signal context.Context) error
}

// enter applies the transaction hook.
func (s *CuaPermissionStore) enter(signal context.Context, tx *PermissionTransaction) error {
	if s.hooks == nil || s.hooks.transaction == nil {
		return nil
	}
	return s.hooks.transaction(signal, tx)
}

// NewCuaPermissionStore builds the store. legacy grants are imported on the
// first access to this profile's store; waitMs bounds profile-lock
// contention.
func NewCuaPermissionStore(ctx cordis.Context, legacy []CuaApplicationGrant, waitMs float64) *CuaPermissionStore {
	s := &CuaPermissionStore{ctx: ctx, legacy: legacy, wait: time.Duration(waitMs * float64(time.Millisecond))}
	if profile, ok := cordis.Get(ctx, appboot.ProfileContextKey); ok && profile != nil {
		s.directory = profile.Dir
	}
	s.memory = s.importLegacy()
	return s
}

// Persistent reports whether this composition can retain application and
// session grants across restarts.
func (s *CuaPermissionStore) Persistent() bool {
	if s.hooks != nil && s.hooks.persistent != nil {
		return s.hooks.persistent()
	}
	if s.directory == "" {
		return false
	}
	storage, ok := cordis.Get(s.ctx, storagedomain.Key)
	return ok && storage != nil
}

// withState serializes a read, write, or authorized dispatch against all
// other users of this profile.
func withState[T any](s *CuaPermissionStore, signal context.Context, operation func(tx *PermissionTransaction) (T, error)) (T, error) {
	s.pending.Add(1)
	defer s.pending.Done()
	var zero T
	if s.directory == "" {
		s.memoryMu.Lock()
		defer s.memoryMu.Unlock()
		if err := signal.Err(); err != nil {
			return zero, abortReason(signal)
		}
		tx := &PermissionTransaction{State: s.memory, Save: func(next PermissionState) error {
			s.memory = next
			return nil
		}}
		if err := s.enter(signal, tx); err != nil {
			return zero, err
		}
		return operation(tx)
	}
	storage, ok := cordis.Get(s.ctx, storagedomain.Key)
	if !ok || storage == nil {
		return zero, errors.New("Profile application permissions require storageDomain")
	}
	directory, err := filepath.EvalSymlinks(s.directory)
	if err != nil {
		return zero, err
	}
	sum := sha256.Sum256([]byte(directory))
	spec, err := storagedomain.DefineDomain(storagedomain.DomainSpec{
		Name: "cua_permissions_" + hex.EncodeToString(sum[:]), Version: 1,
		Global: &storagedomain.GlobalSpec{
			Schema:  storagedomain.JSONSchema[PermissionState](validatePermissionState),
			Initial: PermissionState{Migrated: false, Applications: newOrderedMap[ApplicationPermission]()},
		},
	})
	if err != nil {
		return zero, err
	}
	wait := s.wait
	return lockFile(signal, filepath.Join(directory, "cua-permissions"), wait, func() (result T, err error) {
		domain, err := storage.Open(spec)
		if err != nil {
			return zero, err
		}
		defer func() {
			if closeErr := domain.Close(); err == nil && closeErr != nil {
				err = closeErr
			}
		}()
		global, err := domain.Global()
		if err != nil {
			return zero, err
		}
		current, err := global.Get()
		if err != nil {
			return zero, err
		}
		state, _ := current.(PermissionState)
		if !state.Migrated {
			state = s.importLegacy()
			if err := global.Set(state); err != nil {
				return zero, err
			}
		}
		tx := &PermissionTransaction{State: state, Save: func(next PermissionState) error {
			return global.Set(next)
		}}
		if err := s.enter(signal, tx); err != nil {
			return zero, err
		}
		return operation(tx)
	})
}

// withApplication coordinates native dispatch and whole-application
// revocation without blocking other applications.
func withApplication[T any](s *CuaPermissionStore, id CuaApplicationId, signal context.Context, operation func() (T, error)) (T, error) {
	s.pending.Add(1)
	defer s.pending.Done()
	var zero T
	if s.hooks != nil && s.hooks.application != nil {
		if err := s.hooks.application(id, signal); err != nil {
			return zero, err
		}
	}
	if signal.Err() != nil {
		return zero, abortReason(signal)
	}
	if s.directory == "" {
		return operation()
	}
	directory, err := filepath.EvalSymlinks(s.directory)
	if err != nil {
		return zero, err
	}
	return lockFile(signal, filepath.Join(directory, "cua-application-"+string(id)), s.wait, operation)
}

func lockFile[T any](signal context.Context, path string, wait time.Duration, operation func() (T, error)) (T, error) {
	result, err := atomicwrite.WithFileLock(signal, path, operation, atomicwrite.FileLockOptions{Wait: &wait})
	if err != nil && signal.Err() != nil && errors.Is(err, context.Canceled) {
		return result, abortReason(signal)
	}
	return result, err
}

// Drain joins accepted operations before withdrawing this provider.
func (s *CuaPermissionStore) Drain() { s.pending.Wait() }

func (s *CuaPermissionStore) importLegacy() PermissionState {
	applications := newOrderedMap[ApplicationPermission]()
	for _, grant := range s.legacy {
		always := grant
		applications.Set(string(grant.ID), ApplicationPermission{Revoked: 0, Always: &always, Sessions: newOrderedMap[sessionDecision]()})
	}
	return PermissionState{Migrated: true, Applications: applications}
}
