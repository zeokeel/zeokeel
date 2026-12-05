// Port of the launcher readiness signal in DSH apps/cli/src/profile-boot.ts
// (`createAppReady`, provided through `provideCmdline({ ready })` and
// committed once the tree booted).

package cli

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	appboot "github.com/zeokeel/zeokeel/packages/boot/app-boot"
)

// appReady is DSH createAppReady: the `appReady` service plus its commit.
type appReady struct {
	mu        sync.Mutex
	ready     bool
	next      int
	listeners map[int]func()
	order     []int
}

func newAppReady() *appReady { return &appReady{listeners: map[int]func(){}} }

// OnReady implements cmdline.AppReady: a committed signal runs listener at
// once; otherwise it runs on commit unless cancelled first.
func (r *appReady) OnReady(listener func()) (cancel func()) {
	r.mu.Lock()
	if r.ready {
		r.mu.Unlock()
		listener()
		return func() {}
	}
	id := r.next
	r.next++
	r.listeners[id] = listener
	r.order = append(r.order, id)
	r.mu.Unlock()
	return func() {
		r.mu.Lock()
		delete(r.listeners, id)
		r.mu.Unlock()
	}
}

// commit marks successful startup and runs the pending listeners once, in
// subscription order.
func (r *appReady) commit() {
	r.mu.Lock()
	if r.ready {
		r.mu.Unlock()
		return
	}
	r.ready = true
	var run []func()
	for _, id := range r.order {
		if listener, ok := r.listeners[id]; ok {
			run = append(run, listener)
		}
	}
	r.listeners, r.order = nil, nil
	r.mu.Unlock()
	for _, listener := range run {
		listener()
	}
}

// InitializeProfileFromDefault replaces the named custom profile with a fresh
// copy of one shipped template (DSH initializeProfileFromDefault). Only the
// template's bundle list is copied; local state from the same-named shipped
// profile is not read, and no inheritance metadata is persisted. The new
// profile is assembled in a `.<name>.staging-*` directory under the profiles
// directory and moved into place; only then is any previous target directory,
// including its dependencies and user patch, deleted. A failed move restores
// the previous directory; when restoring also fails, it stays in the staging
// directory. Shipped profile names, compared without case, are reserved.
func InitializeProfileFromDefault(name, fromDefaultProfile, home string) error {
	return initializeProfileFromDefault(name, fromDefaultProfile, home, func(line string) {
		fmt.Fprint(os.Stderr, line)
	})
}

// initializeProfileFromDefault is InitializeProfileFromDefault with the
// diagnostic sink injected.
func initializeProfileFromDefault(name, fromDefaultProfile, home string, warn func(line string)) error {
	dir, err := appboot.ResolveProfileDir(name, home)
	if err != nil {
		return err
	}
	template, ok := appboot.ProfileTemplates[fromDefaultProfile]
	if !ok {
		names := make([]string, 0, len(appboot.ProfileTemplates))
		for key := range appboot.ProfileTemplates {
			names = append(names, key)
		}
		sort.Strings(names)
		quoted := make([]string, len(names))
		for index, key := range names {
			quoted[index] = jsonString(key)
		}
		return fmt.Errorf("%s: unknown default profile %s; expected one of %s",
			Name, jsonString(fromDefaultProfile), strings.Join(quoted, ", "))
	}
	// Case-insensitive file systems resolve a case variant such as `Web` to the
	// shipped directory.
	for shipped := range appboot.ProfileTemplates {
		if strings.EqualFold(shipped, name) {
			return fmt.Errorf("%s: profile %s names shipped profile %s and cannot be a custom profile target; "+
				"omit --from-default-profile to use it", Name, jsonString(name), jsonString(shipped))
		}
	}
	parent := filepath.Dir(dir)
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return err
	}
	// The staging directory sits beside the target so both renames stay on one
	// file system.
	staging, err := os.MkdirTemp(parent, "."+name+".staging-")
	if err != nil {
		return err
	}
	previous := filepath.Join(staging, "previous")
	fresh := filepath.Join(staging, "new", name)
	if err := appboot.InitProfile(fresh, template.Bundles); err != nil {
		_ = os.RemoveAll(staging)
		return err
	}
	moved := false
	if renameErr := os.Rename(dir, previous); renameErr != nil {
		if !errors.Is(renameErr, os.ErrNotExist) {
			_ = os.RemoveAll(staging)
			return renameErr
		}
	} else {
		moved = true
	}
	if err := os.Rename(fresh, dir); err != nil {
		// Windows reports a permission error instead of "already exists", so the
		// target's state identifies a concurrent winner.
		if exists(dir) {
			// The concurrent replacement supersedes the previous profile.
			_ = os.RemoveAll(previous)
			_ = os.RemoveAll(staging)
			return fmt.Errorf("%s: profile %s was recreated concurrently at %s: %w",
				Name, jsonString(name), dir, err)
		}
		if moved {
			if restoreErr := os.Rename(previous, dir); restoreErr != nil {
				return fmt.Errorf("%s: profile replacement failed and %s could not be restored from %s: %w",
					Name, dir, previous, errors.Join(err, restoreErr))
			}
		}
		_ = os.RemoveAll(staging)
		return err
	}
	if err := os.RemoveAll(staging); err != nil {
		// The replacement is complete; leftover files only occupy space.
		warn(fmt.Sprintf("%s: replaced profile %s but could not remove %s: %v\n",
			Name, jsonString(name), staging, err))
	}
	return nil
}
