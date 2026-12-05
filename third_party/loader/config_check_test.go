// The entry's `internal/config` write-time check (DSH `ctx.on('internal/config',
// ...)`): a plugin can refuse a candidate before it is stored, on the pre-write
// resolve and on a volatile-only commit.

package loader

import (
	"errors"
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"
	"github.com/zeokeel/zeokeel/third_party/cosmokit"
)

func TestConfigCandidateCheckRejectsResolveAndVolatileCommit(t *testing.T) {
	rt := newVolatileRuntime(t)
	watcher := &watcher{}
	entry := rt.mount("checked", &watchPlugin{schema: volatileConfig(), watcher: watcher, name: "checked"},
		map[string]any{"title": "before"})

	titleOf := func(candidate cordis.Value) any {
		config, _ := candidate.(map[string]any)
		if ref, ok := config["title"].(*cosmokit.Volatile); ok {
			return ref.Get()
		}
		return config["title"]
	}
	var seen []any
	withdraw, err := entry.OnConfigCandidate(func(candidate cordis.Value) error {
		seen = append(seen, titleOf(candidate))
		if titleOf(candidate) == "rejected" {
			return errors.New("servers.taken: a plugin already registers this server name — rename the entry key")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	// A rejected candidate never reaches the caller.
	if _, err := entry.ResolveConfig(map[string]any{"title": "rejected"}); err == nil ||
		!strings.Contains(err.Error(), "a plugin already registers this server name") {
		t.Fatalf("ResolveConfig error = %v", err)
	}
	// An accepted one resolves and is interpolated by the usual pipeline.
	resolved, err := entry.ResolveConfig(map[string]any{"title": "accepted"})
	if err != nil {
		t.Fatal(err)
	}
	if titleOf(resolved) != "accepted" {
		t.Fatalf("resolved = %#v", resolved)
	}
	if config, _ := resolved.(map[string]any); config["fixed"] != "fixed" {
		t.Fatalf("resolved = %#v", resolved)
	}

	// A volatile-only update runs the check too: the rejected value is not
	// committed and no notification is emitted (DSH logs the failure).
	rt.update(entry, map[string]any{"title": "rejected"})
	if got := volatileRef(t, entry.ActiveConfig(), "title").Get(); got != "before" {
		t.Fatalf("title committed as %#v", got)
	}
	if events := watcher.notifiedWith(); len(events) != 0 {
		t.Fatalf("volatile notification for a rejected candidate: %v", events)
	}
	if len(seen) != 3 {
		t.Fatalf("check calls = %v", seen)
	}

	// Withdrawing the registration stops the check.
	withdraw()
	if _, err := entry.ResolveConfig(map[string]any{"title": "rejected"}); err != nil {
		t.Fatalf("resolve after withdraw: %v", err)
	}
}

func TestConfigCandidateCheckReplacesAndRejectsNil(t *testing.T) {
	rt := newVolatileRuntime(t)
	entry := rt.mount("checked", &watchPlugin{schema: volatileConfig(), watcher: &watcher{}, name: "checked"}, nil)
	first, err := entry.OnConfigCandidate(func(cordis.Value) error { return errors.New("first") })
	if err != nil {
		t.Fatal(err)
	}
	second, err := entry.OnConfigCandidate(func(cordis.Value) error { return errors.New("second") })
	if err != nil {
		t.Fatal(err)
	}
	// The older disposer must not clear the newer check.
	first()
	if _, err := entry.ResolveConfig(map[string]any{}); err == nil || err.Error() != "second" {
		t.Fatalf("error = %v", err)
	}
	second()
	if _, err := entry.ResolveConfig(map[string]any{}); err != nil {
		t.Fatal(err)
	}
	if _, err := entry.OnConfigCandidate(nil); err == nil {
		t.Fatal("nil check accepted")
	}
}
