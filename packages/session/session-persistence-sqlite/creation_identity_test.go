// Port of DSH session-persistence-sqlite/tests/creation-identity.spec.ts
// "excludes another provider while the first creation holds the Session write
// lock": a competing provider cannot create a Session identity the first
// provider already holds, and the stored log stays the owner's.
//
// DSH's second provider learns this from the write lease (`already owned`)
// during its own append; the Go store materializes the pending identity at the
// first commit and therefore refuses at `Create`/`Flush` with
// `SessionAlreadyExistsError`. Both refusals keep exactly one log (deviation 3
// of this package names the group-commit ordering difference).

package sessionpersistencesqlite

import (
	"errors"
	"path/filepath"
	"testing"

	sessionpersistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
	"github.com/zeokeel/zeokeel/packages/session/session-persistence/persistencetest"
)

func TestCreationIdentityExcludesACompetingProvider(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "profiles", "sessions.sqlite")
	first := newRawStore(t, root, func(options *SqliteStoreOptions) { options.Path = path })
	second := newRawStore(t, root, func(options *SqliteStoreOptions) { options.Path = path })
	header := persistencetest.Meta("competing", "")
	owner, err := first.Create(bg, header, nil)
	must(t, err)
	must(t, owner.Append(bg, persistencetest.OneTurnLog(t)))
	must(t, owner.Flush(bg))

	// While the first provider holds the Session, the second cannot create it.
	contender, err := second.Create(bg, header, nil)
	assertAlreadyExists(t, err, "competing create")
	if contender != nil {
		_ = contender.Close()
	}
	// Closing the owner does not release the identity.
	must(t, owner.Close())
	contender, err = second.Create(bg, header, nil)
	assertAlreadyExists(t, err, "losing create after close")
	if contender != nil {
		_ = contender.Close()
	}
	// The owner's log is the only one stored.
	reader, err := first.Open(bg, "competing", sessionpersistence.AccessRead, nil)
	must(t, err)
	read, err := reader.Read(bg, 0, sessionpersistence.ReadAll)
	must(t, err)
	if len(read.Events) != len(persistencetest.OneTurnLog(t)) {
		t.Fatalf("stored events %d", len(read.Events))
	}
	must(t, reader.Close())
}

func assertAlreadyExists(t *testing.T, err error, subject string) {
	t.Helper()
	var exists *sessionpersistence.SessionAlreadyExistsError
	if !errors.As(err, &exists) {
		t.Fatalf("%s got %v", subject, err)
	}
}
