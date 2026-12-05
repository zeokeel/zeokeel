// Port of DSH packages/experimental/cua/tests/permission-store.spec.ts:
// durable profile and conversation decisions use the production storage
// composition.

package cua

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	storagedomain "github.com/zeokeel/zeokeel/packages/storage/storage-domain"
)

var psGrant = CuaApplicationGrant{ID: acID("a"), Name: "Fixture", ExecutablePath: "/fixture/app"}

type psOpened struct {
	ctx    cordis.Context
	domain *cordis.Fiber
	store  *CuaPermissionStore
}

func (r *acStorageRoot) open(t *testing.T, profile string, legacy ...CuaApplicationGrant) *psOpened {
	t.Helper()
	ctx := cordis.Root()
	t.Cleanup(func() { _ = ctx.DisposeAll() })
	domain := r.mount(t, ctx, profile)
	return &psOpened{ctx: ctx, domain: domain, store: NewCuaPermissionStore(ctx, legacy, 30_000)}
}

func psState(t testing.TB, store *CuaPermissionStore) PermissionState {
	t.Helper()
	state, err := withState(store, context.Background(), func(tx *PermissionTransaction) (PermissionState, error) { return tx.State, nil })
	acMust(t, err)
	return state
}

func psSave(t testing.TB, store *CuaPermissionStore, state PermissionState) {
	t.Helper()
	_, err := withState(store, context.Background(), func(tx *PermissionTransaction) (struct{}, error) { return struct{}{}, tx.Save(state) })
	acMust(t, err)
}

func psApplications(entries ...any) *orderedMap[ApplicationPermission] {
	m := newOrderedMap[ApplicationPermission]()
	for i := 0; i < len(entries); i += 2 {
		m.Set(string(entries[i].(CuaApplicationId)), entries[i+1].(ApplicationPermission))
	}
	return m
}

func psSessions(entries ...any) *orderedMap[sessionDecision] {
	m := newOrderedMap[sessionDecision]()
	for i := 0; i < len(entries); i += 2 {
		m.Set(entries[i].(string), entries[i+1].(sessionDecision))
	}
	return m
}

func psFiles(t testing.TB, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	acMust(t, err)
	names := []string{}
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	return names
}

func TestPermissionStoreImportsLegacyOnceAndNeverRestoresARevokedLegacyGrant(t *testing.T) {
	f := newACStorageRoot(t)
	first := f.open(t, f.directory, psGrant)
	_, err := withState(first.store, context.Background(), func(tx *PermissionTransaction) (struct{}, error) {
		app, _ := tx.State.Applications.Get(string(psGrant.ID))
		acEqual(t, app.Always, &psGrant)
		return struct{}{}, tx.Save(PermissionState{Migrated: true, Applications: psApplications(psGrant.ID, ApplicationPermission{
			Revoked: 1, Sessions: psSessions(
				"conversation", sessionDecision{Identity: psGrant, Decision: "allow", Revision: 1},
				"refused", sessionDecision{Identity: psGrant, Decision: "deny", Revision: 2},
			),
		})})
	})
	acNoErr(t, err)
	acMust(t, first.ctx.DisposeAll())
	resumed := f.open(t, f.directory, psGrant)
	stored := psState(t, resumed.store)
	app, _ := stored.Applications.Get(string(psGrant.ID))
	if app.Always != nil {
		t.Fatalf("legacy grant restored: %+v", app.Always)
	}
	conversation, _ := app.Sessions.Get("conversation")
	refused, _ := app.Sessions.Get("refused")
	_, another := app.Sessions.Get("another")
	if conversation.Decision != "allow" || refused.Decision != "deny" || another {
		t.Fatalf("sessions = %s", acJSON(t, app.Sessions))
	}
	files := psFiles(t, f.storages)
	acCount(t, "storage files", len(files), 1)
	if !regexp.MustCompile(`^cua_permissions_[a-f0-9]{64}\.json$`).MatchString(files[0]) {
		t.Fatal(files[0])
	}
	raw, err := os.ReadFile(filepath.Join(f.storages, files[0]))
	acMust(t, err)
	if !strings.Contains(string(raw), "conversation") {
		t.Fatal(string(raw))
	}
}

func TestPermissionStoreIsolatesProfilesSharingAStorageRoot(t *testing.T) {
	f := newACStorageRoot(t)
	a := f.open(t, f.directory, psGrant)
	psState(t, a.store)
	other := filepath.Join(f.root, "other")
	acMust(t, os.Mkdir(other, 0o755))
	b := f.open(t, other)
	if got := psState(t, b.store).Applications.Len(); got != 0 {
		t.Fatalf("other profile sees %d applications", got)
	}
	acCount(t, "storage files", len(psFiles(t, f.storages)), 2)
}

func TestPermissionStoreReloadsGrantsWithOmittedExecutablePaths(t *testing.T) {
	f := newACStorageRoot(t)
	first := f.open(t, f.directory)
	identity := CuaApplicationGrant{ID: psGrant.ID, Name: psGrant.Name}
	psSave(t, first.store, PermissionState{Migrated: true, Applications: psApplications(psGrant.ID, ApplicationPermission{
		Revoked: 0, Always: &identity, Sessions: psSessions("conversation", sessionDecision{Identity: identity, Decision: "allow", Revision: 1}),
	})})
	acMust(t, first.ctx.DisposeAll())
	resumed := f.open(t, f.directory)
	stored, _ := psState(t, resumed.store).Applications.Get(string(psGrant.ID))
	acEqual(t, stored.Always, &identity)
	conversation, _ := stored.Sessions.Get("conversation")
	acEqual(t, conversation.Identity, identity)
	if raw, _ := json.Marshal(identity); strings.Contains(string(raw), "executablePath") {
		t.Fatal(string(raw))
	}
}

func TestPermissionStoreUsesTheSameProfileIdentityThroughADirectorySymlink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("DSH skips directory symlinks on win32")
	}
	f := newACStorageRoot(t)
	a := f.open(t, f.directory, psGrant)
	psState(t, a.store)
	alias := filepath.Join(f.root, "alias")
	acMust(t, os.Symlink(f.directory, alias))
	b := f.open(t, alias)
	app, _ := psState(t, b.store).Applications.Get(string(psGrant.ID))
	acEqual(t, app.Always, &psGrant)
	acCount(t, "storage files", len(psFiles(t, f.storages)), 1)
}

// DSH runs tests/fixtures/permission-store-worker.ts as a child process that
// rewrites the domain file through a temporary file and rename; the writer
// is reproduced here in-process with the same file operations.
func TestPermissionStoreReloadsAnotherWritersChangesInsteadOfASnapshot(t *testing.T) {
	f := newACStorageRoot(t)
	a := f.open(t, f.directory, psGrant)
	psState(t, a.store)
	file := filepath.Join(f.storages, psFiles(t, f.storages)[0])
	raw, err := os.ReadFile(file)
	acMust(t, err)
	var record map[string]any
	acMust(t, json.Unmarshal(raw, &record))
	applications := record["global"].(map[string]any)["applications"].(map[string]any)
	revoked := 0.0
	if existing, ok := applications[string(psGrant.ID)].(map[string]any); ok {
		revoked, _ = existing["revoked"].(float64)
	}
	applications[string(psGrant.ID)] = map[string]any{"revoked": revoked + 1, "sessions": map[string]any{},
		"always": map[string]any{"id": string(psGrant.ID), "name": "Other process", "executablePath": "/other"}}
	encoded, err := json.Marshal(record)
	acMust(t, err)
	temporary := file + ".writer-test"
	acMust(t, os.WriteFile(temporary, encoded, 0o644))
	acMust(t, os.Rename(temporary, file))
	latest, _ := psState(t, a.store).Applications.Get(string(psGrant.ID))
	if latest.Revoked != 1 || latest.Always == nil || latest.Always.Name != "Other process" {
		t.Fatalf("latest = %s", acJSON(t, latest))
	}
}

func TestPermissionStoreSerializesDomainOwnersCancelsWaitersAndClosesAfterFailure(t *testing.T) {
	f := newACStorageRoot(t)
	a, b := f.open(t, f.directory), f.open(t, f.directory)
	entered, release := make(chan struct{}), make(chan struct{})
	t.Cleanup(func() {
		select {
		case <-release:
		default:
			close(release)
		}
	})
	holding := acAsync(func() error {
		_, err := withState(a.store, context.Background(), func(tx *PermissionTransaction) (PermissionState, error) {
			close(entered)
			<-release
			return tx.State, nil
		})
		return err
	})
	acRecv(t, "holder", entered)
	cancelled, cancel := context.WithCancelCause(context.Background())
	cancel(errors.New("cancelled"))
	_, err := withState(b.store, cancelled, func(*PermissionTransaction) (struct{}, error) {
		return struct{}{}, errors.New("must not enter")
	})
	acRejects(t, err, "cancelled")
	next := acAsync(func() error {
		_, err := withState(b.store, context.Background(), func(tx *PermissionTransaction) (struct{}, error) {
			if err := tx.Save(PermissionState{Migrated: true, Applications: newOrderedMap[ApplicationPermission]()}); err != nil {
				return struct{}{}, err
			}
			return struct{}{}, errors.New("operation failed after commit")
		})
		return err
	})
	close(release)
	acNoErr(t, acRecv(t, "holder", holding))
	acRejects(t, acRecv(t, "failing writer", next), "operation failed after commit")
	if !psState(t, a.store).Migrated {
		t.Fatal("not migrated")
	}
	a.store.Drain()
	b.store.Drain()
}

func TestPermissionStoreRejectsMalformedOrMismatchedDataWithoutReplacingIt(t *testing.T) {
	f := newACStorageRoot(t)
	a := f.open(t, f.directory, psGrant)
	psState(t, a.store)
	file := filepath.Join(f.storages, psFiles(t, f.storages)[0])
	valid, err := os.ReadFile(file)
	acMust(t, err)
	acMust(t, os.WriteFile(file, []byte("{broken"), 0o644))
	_, err = withState(a.store, context.Background(), func(tx *PermissionTransaction) (PermissionState, error) { return tx.State, nil })
	if err == nil {
		t.Fatal("malformed data accepted")
	}
	if raw, _ := os.ReadFile(file); string(raw) != "{broken" {
		t.Fatalf("malformed file replaced: %s", raw)
	}
	var altered map[string]any
	acMust(t, json.Unmarshal(valid, &altered))
	app := altered["global"].(map[string]any)["applications"].(map[string]any)[string(psGrant.ID)].(map[string]any)
	app["always"].(map[string]any)["id"] = string(acID("b"))
	mismatch, err := json.Marshal(altered)
	acMust(t, err)
	acMust(t, os.WriteFile(file, mismatch, 0o644))
	_, err = withState(a.store, context.Background(), func(tx *PermissionTransaction) (PermissionState, error) { return tx.State, nil })
	var domainErr *storagedomain.DomainError
	if !errors.As(err, &domainErr) || domainErr.Code != storagedomain.CodeInvalidRecord {
		t.Fatalf("err = %v, want invalid-record", err)
	}
	if raw, _ := os.ReadFile(file); string(raw) != string(mismatch) {
		t.Fatalf("mismatched file replaced: %s", raw)
	}
}

func TestPermissionStoreUsesTemporaryDecisionsWithoutAProfileAndFailsWhenStorageDisappears(t *testing.T) {
	ctx := cordis.Root()
	t.Cleanup(func() { _ = ctx.DisposeAll() })
	temporary := NewCuaPermissionStore(ctx, nil, 1000)
	if temporary.Persistent() {
		t.Fatal("profile-less store is persistent")
	}
	psSave(t, temporary, PermissionState{Migrated: true, Applications: psApplications(psGrant.ID, ApplicationPermission{
		Revoked: 0, Sessions: psSessions("conversation", sessionDecision{Identity: psGrant, Decision: "allow", Revision: 1}),
	})})
	app, _ := psState(t, temporary).Applications.Get(string(psGrant.ID))
	if decision, _ := app.Sessions.Get("conversation"); decision.Decision != "allow" {
		t.Fatal(decision)
	}
	f := newACStorageRoot(t)
	a := f.open(t, f.directory)
	acMust(t, a.domain.Dispose())
	_, err := withState(a.store, context.Background(), func(tx *PermissionTransaction) (PermissionState, error) { return tx.State, nil })
	acRejects(t, err, "require storageDomain")
}

func TestPermissionStoreDoesNotEnterWhenTheProfileDirectoryCannotBeResolved(t *testing.T) {
	f := newACStorageRoot(t)
	a := f.open(t, f.directory)
	acMust(t, os.RemoveAll(f.directory))
	entered := 0
	_, err := withState(a.store, context.Background(), func(*PermissionTransaction) (struct{}, error) { entered++; return struct{}{}, nil })
	if !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("withState err = %v, want ENOENT", err)
	}
	_, err = withApplication(a.store, psGrant.ID, context.Background(), func() (struct{}, error) { entered++; return struct{}{}, nil })
	if !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("withApplication err = %v, want ENOENT", err)
	}
	acCount(t, "entered", entered, 0)
}

func TestPermissionStoreKeepsReadsAndOtherApplicationsAvailableDuringALease(t *testing.T) {
	f := newACStorageRoot(t)
	a, b := f.open(t, f.directory), f.open(t, f.directory)
	entered, release := make(chan struct{}), make(chan struct{})
	t.Cleanup(func() {
		select {
		case <-release:
		default:
			close(release)
		}
	})
	active := acAsync(func() error {
		_, err := withApplication(a.store, psGrant.ID, context.Background(), func() (struct{}, error) {
			close(entered)
			<-release
			return struct{}{}, nil
		})
		return err
	})
	acRecv(t, "lease", entered)
	if !psState(t, b.store).Migrated {
		t.Fatal("not migrated")
	}
	got, err := withApplication(b.store, acID("b"), context.Background(), func() (string, error) { return "independent", nil })
	acResolves(t, got, err, "independent")
	waiting, cancel := context.WithCancelCause(context.Background())
	blocked := acAsync(func() error {
		_, err := withApplication(b.store, psGrant.ID, waiting, func() (string, error) { return "must not run", nil })
		return err
	})
	cancel(errors.New("cancelled"))
	acRejects(t, acRecv(t, "blocked lease", blocked), "cancelled")
	close(release)
	acNoErr(t, acRecv(t, "active lease", active))
	_, err = withApplication(b.store, psGrant.ID, context.Background(), func() (struct{}, error) {
		return struct{}{}, errors.New("dispatch failed")
	})
	acRejects(t, err, "dispatch failed")
	got, err = withApplication(a.store, psGrant.ID, context.Background(), func() (string, error) { return "released", nil })
	acResolves(t, got, err, "released")
}
