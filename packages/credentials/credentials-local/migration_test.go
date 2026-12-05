// Port of DSH packages/credentials/credentials-local/tests/migration.spec.ts.
//
// One-shot boot upgrade of the pre-release flat layout: a key stored by an
// earlier build must survive the versioned-document change without a hand
// edit, byte for byte.

package credentialslocal

import (
	"os"
	"strings"
	"testing"
	"time"
)

func writeAtomic(t *testing.T, file, text string) {
	t.Helper()
	if err := writeFileAtomic(file, []byte(text), 0o600, 0o700); err != nil {
		t.Fatal(err)
	}
}

// Every spelling an earlier build accepted: plain, quoted, block-scalar, a
// comment header, an interior blank line, and a key that happens to spell a
// section name of the versioned layout.
var flatDocument = strings.Join([]string{
	"# keys stored before the versioned layout",
	"DSH_CRED_TEST: stored",
	"",
	"# annotates the quoted entry",
	"DSH_CRED_OTHER: 'quoted value'",
	"DSH_CRED_BLOCK: |",
	"  first line",
	"  second line",
	"records: tricky",
}, "\n") + "\n"

var migratedDocument = strings.Join([]string{
	"version: 1",
	"refs:",
	"  # keys stored before the versioned layout",
	"  DSH_CRED_TEST: stored",
	"",
	"  # annotates the quoted entry",
	"  DSH_CRED_OTHER: 'quoted value'",
	"  DSH_CRED_BLOCK: |",
	"    first line",
	"    second line",
	"  records: tricky",
}, "\n") + "\n"

func TestUpgradesTheFlatDocumentInPlaceByteForByteAndServesItsKeys(t *testing.T) {
	path := tempPath(t)
	writeAtomic(t, path, flatDocument)
	b := boot(t, noWatch(path))
	expectText(t, path, migratedDocument)
	if info, _ := os.Stat(path); info.Mode().Perm() != 0o600 {
		t.Fatalf("mode %o", info.Mode().Perm())
	}
	expectResolved(t, b.service, mustRef("DSH_CRED_TEST"), "stored", "file")
	expectResolved(t, b.service, mustRef("DSH_CRED_OTHER"), "quoted value", "file")
	expectResolved(t, b.service, mustRef("DSH_CRED_BLOCK"), "first line\nsecond line\n", "file")
	expectResolved(t, b.service, mustRef("records"), "tricky", "file")
	if !strings.Contains(b.logs.all(), "credentials-local: migrated "+path+" to the version 1 layout; values are unchanged") {
		t.Fatal(b.logs.all())
	}
}

func TestASecondBootReadsTheMigratedDocumentWithoutTouchingIt(t *testing.T) {
	path := tempPath(t)
	writeAtomic(t, path, flatDocument)
	boot(t, noWatch(path))
	b := boot(t, noWatch(path))
	expectText(t, path, migratedDocument)
	expectResolved(t, b.service, mustRef("DSH_CRED_TEST"), "stored", "file")
}

func TestYieldsToAConcurrentMigratorUnderTheWriterLock(t *testing.T) {
	path := tempPath(t)
	writeAtomic(t, path, flatDocument)
	winner := "version: 1\nrefs:\n  DSH_CRED_TEST: winner\n"
	acquired := make(chan struct{})
	release := make(chan struct{})
	holderDone := make(chan error, 1)
	go func() {
		_, err := withFileLock(path, 0, func() (struct{}, error) {
			close(acquired)
			<-release
			return struct{}{}, nil
		})
		holderDone <- err
	}()
	<-acquired
	// The boot sees the flat text, then waits for the lock; the "other
	// process" completes the migration in the meantime.
	type result struct {
		b   *booted
		err error
	}
	booting := make(chan result, 1)
	go func() {
		b, err := tryBoot(t, noWatch(path), nil)
		booting <- result{b, err}
	}()
	time.Sleep(50 * time.Millisecond)
	writeAtomic(t, path, winner)
	close(release)
	if err := <-holderDone; err != nil {
		t.Fatal(err)
	}
	r := <-booting
	if r.err != nil {
		t.Fatal(r.err)
	}
	expectText(t, path, winner)
	expectResolved(t, r.b.service, mustRef("DSH_CRED_TEST"), "winner", "file")
}

func TestLeavesAnEmptyFlowMappingAlone(t *testing.T) {
	path := tempPath(t)
	writeAtomic(t, path, "{}\n")
	b := boot(t, noWatch(path))
	expectText(t, path, "{}\n")
	expectUnresolved(t, b.service, mustRef("DSH_CRED_TEST"))
}

func TestLeavesACommentOnlyDocumentAlone(t *testing.T) {
	path := tempPath(t)
	writeAtomic(t, path, "# nothing stored yet\n")
	b := boot(t, noWatch(path))
	expectText(t, path, "# nothing stored yet\n")
	expectUnresolved(t, b.service, mustRef("DSH_CRED_TEST"))
}

func TestRendersAFinalNewlineForADocumentThatLacksOne(t *testing.T) {
	got, ok := RenderFlatLayoutMigration("DSH_CRED_TEST: bare")
	if !ok || got != "version: 1\nrefs:\n  DSH_CRED_TEST: bare\n" {
		t.Fatalf("%q %v", got, ok)
	}
}
