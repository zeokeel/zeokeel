// Package workspacetest provides the `workspaceRegistry` service for test
// compositions that mount Loader rows injecting it (session-controller and
// friends), the way DSH's host specs `ctx.provide('workspaceRegistry', …)`.
//
// The Go service key is the concrete *workspace.WorkspaceRegistry, so instead
// of a structural fake this mounts the real registry over an isolated JSON
// storage root. When the composition has no session persistence, the registry
// runs in its own root over an empty persistence and only the registry itself
// is provided to the composition.
package workspacetest

import (
	"context"
	"errors"
	"os"

	cordis "github.com/zeokeel/zeokeel-kernel"

	sessionpersistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
	"github.com/zeokeel/zeokeel/packages/storage/storage"
	storagedomain "github.com/zeokeel/zeokeel/packages/storage/storage-domain"
	storagejson "github.com/zeokeel/zeokeel/packages/storage/storage-json"
	"github.com/zeokeel/zeokeel/packages/workspace/workspace"
)

// Plugin mounts storage (when absent), a workspace domain and the real
// Workspace registry. Dir is the storage root; empty means a fresh temp dir
// removed when the plugin is disposed.
type Plugin struct {
	Dir string
}

// Name implements cordis.Plugin.
func (Plugin) Name() string { return "test-workspace-registry" }

// Activate implements cordis.Plugin.
func (p Plugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	dir := p.Dir
	if dir == "" {
		temp, err := os.MkdirTemp("", "zeokeel-workspacetest-")
		if err != nil {
			return err
		}
		dir = temp
		if _, err := ctx.Effect(func() cordis.Effect {
			return cordis.Effect{cordis.CleanupOf(func() { _ = os.RemoveAll(temp) })}
		}); err != nil {
			return err
		}
	}
	if _, ok := cordis.Get(ctx, sessionpersistence.Key); ok {
		// A composition with real persistence gets the real row over it.
		if err := mountRegistry(ctx, dir); err != nil {
			return err
		}
		// The services above become visible once this fiber is active, so the
		// registry row activates right after (Cordis inject), not synchronously.
		_, err := ctx.Plugin(workspace.Plugin{}, nil)
		return err
	}
	// Without persistence, build the registry in an isolated root over an
	// empty persistence and provide only `workspaceRegistry` here — DSH's
	// specs likewise provide just a registry object, so the composition's own
	// service set (and e.g. its cold-lookup behaviour) is left untouched.
	isolated := cordis.Root()
	if _, err := ctx.Effect(func() cordis.Effect {
		return cordis.Effect{cordis.CleanupOf(func() { _ = isolated.DisposeAll() })}
	}); err != nil {
		return err
	}
	if _, err := isolated.Provide(sessionpersistence.Key, sessionpersistence.SessionPersistence(emptyPersistence{})); err != nil {
		return err
	}
	if err := mountRegistry(isolated, dir); err != nil {
		return err
	}
	if err := active(isolated.Plugin(workspace.Plugin{}, nil)); err != nil {
		return err
	}
	registry, ok := cordis.Get(isolated, workspace.Key)
	if !ok || registry == nil {
		return errors.New("workspacetest: workspace registry was not provided")
	}
	_, err := ctx.Provide(workspace.Key, registry)
	return err
}

// mountRegistry mounts storage (when absent), a JSON backend at dir and the
// workspace domain facility on ctx.
func mountRegistry(ctx cordis.Context, dir string) error {
	if _, ok := cordis.Get(ctx, storage.Key); !ok {
		if err := active(ctx.Plugin(storage.Plugin{}, nil)); err != nil {
			return err
		}
	}
	hub, ok := cordis.Get(ctx, storage.Key)
	if !ok || hub == nil {
		return errors.New("workspacetest: storage service unavailable")
	}
	if _, err := hub.Backend.Register("workspacetest", storagejson.NewJSONStorageBackend(dir)); err != nil {
		return err
	}
	if _, ok := cordis.Get(ctx, storagedomain.Key); !ok {
		facility := storagedomain.NewDomainFacility(ctx, storagedomain.Config{Backend: "workspacetest"})
		if _, err := hub.Mount(storagedomain.FormName, facility); err != nil {
			return err
		}
		if _, err := ctx.Provide(storagedomain.Key, facility); err != nil {
			return err
		}
	}
	return nil
}

func active(fiber *cordis.Fiber, err error) error {
	if err != nil {
		return err
	}
	if fiber.State() != cordis.Active {
		if ferr := fiber.Error(); ferr != nil {
			return ferr
		}
		return errors.New("workspacetest: workspace registry did not activate")
	}
	return nil
}

// emptyPersistence lists no Sessions; nothing else is reached by the
// registry's start-up.
type emptyPersistence struct {
	sessionpersistence.SessionPersistence
}

func (emptyPersistence) List(context.Context) ([]sessionpersistence.SessionPersistenceSnapshot, error) {
	return nil, nil
}
