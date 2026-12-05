// Port of DSH session-persistence-sqlite/tests/list-concurrency.spec.ts:
// "lists concurrent Session snapshots without reading per-Session routing
// records" — two concurrent listings see every Session while never reading a
// routing record file, because the listing travels one metadata query and the
// records only name the database.
//
// DSH spies on `node:fs/promises` `readFile`; the Go peer is
// setRoutingReadSeam, installed on the routing-record reader.

package sessionpersistencesqlite

import (
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/session/session-persistence/persistencetest"
)

func TestListConcurrencyReadsNoRoutingRecords(t *testing.T) {
	root := t.TempDir()
	m := mount(t, root, map[string]any{"compression": "none", "listConcurrency": 2})
	t.Cleanup(func() { _ = m.root.DisposeAll() })
	for ordinal := 0; ordinal < 4; ordinal++ {
		id := session.SessionID("route-" + itoa(ordinal))
		writer, err := m.persistence.Create(bg, persistencetest.Meta(string(id), ""), nil)
		must(t, err)
		must(t, writer.Flush(bg))
		must(t, writer.Close())
	}

	directory := filepath.Join(root, ".segments")
	var mu sync.Mutex
	reads := 0
	setRoutingReadSeam(func(path string) {
		if strings.HasPrefix(path, directory) && strings.HasSuffix(path, ".json") {
			mu.Lock()
			reads++
			mu.Unlock()
		}
	})
	t.Cleanup(func() { setRoutingReadSeam(nil) })

	results := make([][]struct{ id string }, 2)
	var wg sync.WaitGroup
	for index := range results {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			entries, err := m.persistence.List(bg)
			if err != nil {
				t.Error(err)
				return
			}
			for _, entry := range entries {
				results[index] = append(results[index], struct{ id string }{string(entry.Header.ID)})
			}
		}(index)
	}
	wg.Wait()
	for index, entries := range results {
		if len(entries) != 4 {
			t.Fatalf("listing %d saw %d Sessions", index, len(entries))
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if reads != 0 {
		t.Fatalf("listing read %d routing records", reads)
	}
}
