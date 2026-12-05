// Port of DSH packages/credentials/credentials-local/tests/review-fixes.spec.ts.

package credentialslocal

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/credentials/credentials"
)

var (
	alphaRef = mustRef("DSH_REVIEW_ALPHA")
	betaRef  = mustRef("DSH_REVIEW_BETA")
	innerRef = mustRef("DSH_REVIEW_INNER")
)

// describe('read-modify-write')

func TestFoldsAnUnobservedExternalEditIntoAWriteInsteadOfOverwritingIt(t *testing.T) {
	path := tempPath(t)
	b := boot(t, noWatch(path))
	seen := updates(t, b)
	if err := b.service.Set(alphaRef, "one"); err != nil {
		t.Fatal(err)
	}
	writeCredentials(t, path, "version: 1\nrefs:\n  DSH_REVIEW_ALPHA: one\n  DSH_REVIEW_BETA: external\n")
	if err := b.service.Set(alphaRef, "two"); err != nil {
		t.Fatal(err)
	}
	text := readText(t, path)
	if !strings.Contains(text, "DSH_REVIEW_BETA: external") || !strings.Contains(text, "DSH_REVIEW_ALPHA: two") {
		t.Fatal(text)
	}
	if got := seen.list(); !reflect.DeepEqual(got, []string{string(alphaRef), string(betaRef), string(alphaRef)}) {
		t.Fatal(got)
	}
	expectResolved(t, b.service, betaRef, "external", "file")
}

func TestKeepsBothRefsWhenTwoProvidersWriteTheSameDocumentConcurrently(t *testing.T) {
	path := tempPath(t)
	first := boot(t, noWatch(path))
	second := boot(t, noWatch(path))
	var wg sync.WaitGroup
	errs := make(chan error, 6)
	for _, w := range []struct {
		p   credentials.CredentialProvider
		ref credentials.CredentialRef
	}{{first.service, alphaRef}, {second.service, betaRef}} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for _, value := range []string{"1", "2", "3"} {
				errs <- w.p.Set(w.ref, value)
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	third := boot(t, noWatch(path))
	expectResolved(t, third.service, alphaRef, "3", "file")
	expectResolved(t, third.service, betaRef, "3", "file")
}

func TestCreatesTheCredentialsDirectoryOwnerOnly(t *testing.T) {
	home := filepath.Join(t.TempDir(), "home")
	b := boot(t, noWatch(filepath.Join(home, ".credentials.yaml")))
	if err := b.service.Set(alphaRef, "one"); err != nil {
		t.Fatal(err)
	}
	if info, _ := os.Stat(home); info.Mode().Perm() != 0o700 {
		t.Fatalf("mode %o", info.Mode().Perm())
	}
}

func TestHoldsEveryWriterOfTheDocumentToTheRecordMutationLockWait(t *testing.T) {
	path := tempPath(t)
	holder := boot(t, noWatch(path))
	contender := boot(t, noWatch(path))
	doomed := credentials.MustCredentialKey("llm-pi-ai", "doomed")
	slowKey := credentials.MustCredentialKey("llm-pi-ai", "slow")
	mustPut(t, holder.service, doomed, &credentials.CredentialRecord{Kind: credentials.KindAPIKey, Key: "x"})
	entered := make(chan struct{})
	slow := make(chan error, 1)
	go func() {
		// The mutation holds the cross-process writer lock longer than
		// withFileLock's 2s default.
		_, err := holder.service.ModifyRecord(slowKey, func(*credentials.CredentialRecord) (*credentials.CredentialRecord, error) {
			close(entered)
			time.Sleep(2400 * time.Millisecond)
			return &credentials.CredentialRecord{Kind: credentials.KindAPIKey, Key: "slow"}, nil
		})
		slow <- err
	}()
	<-entered
	var wg sync.WaitGroup
	errs := make(chan error, 2)
	wg.Add(2)
	go func() { defer wg.Done(); errs <- contender.service.Set(alphaRef, "waited") }()
	go func() { defer wg.Done(); errs <- contender.service.DeleteRecord(doomed) }()
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := <-slow; err != nil {
		t.Fatal(err)
	}
	reread := boot(t, noWatch(path))
	expectResolved(t, reread.service, alphaRef, "waited", "file")
	if readRecord(t, reread.service, doomed) != nil {
		t.Fatal("doomed should be deleted")
	}
	expectRecord(t, readRecord(t, reread.service, slowKey), &credentials.CredentialRecord{Kind: credentials.KindAPIKey, Key: "slow"})
}

// describe('contained update fan-out')

func TestDoesNotFailACommittedSetWhenAListenerThrowsAndLaterListenersStillRun(t *testing.T) {
	b := boot(t, noWatch(tempPath(t)))
	if _, err := b.root.On(credentials.EventReferenceUpdated, func([]cordis.Value) cordis.EventResult {
		panic("observer boom")
	}); err != nil {
		t.Fatal(err)
	}
	second := updates(t, b)
	if err := b.service.Set(alphaRef, "one"); err != nil {
		t.Fatal(err)
	}
	if got := second.list(); !reflect.DeepEqual(got, []string{string(alphaRef)}) {
		t.Fatal(got)
	}
	expectResolved(t, b.service, alphaRef, "one", "file")
}

// describe('document editor')

func TestLeavesASiblingMultiLineValueUntouchedWhilePatchingOneEntry(t *testing.T) {
	path := tempPath(t)
	writeCredentials(t, path, "version: 1\nrefs:\n  DSH_REVIEW_WRAPPED: |-\n    line1\n    line2\n  DSH_REVIEW_ALPHA: a\n")
	b := boot(t, noWatch(path))
	if err := b.service.Set(alphaRef, "b"); err != nil {
		t.Fatal(err)
	}
	expectText(t, path, "version: 1\nrefs:\n  DSH_REVIEW_WRAPPED: |-\n    line1\n    line2\n  DSH_REVIEW_ALPHA: b\n")
	expectResolved(t, b.service, mustRef("DSH_REVIEW_WRAPPED"), "line1\nline2", "file")
}

func TestStoresAValueThatLooksLikeAnotherEntryWithoutCreatingOne(t *testing.T) {
	path := tempPath(t)
	b := boot(t, noWatch(path))
	if err := b.service.Set(alphaRef, "DSH_REVIEW_INNER: injected"); err != nil {
		t.Fatal(err)
	}
	reread := boot(t, noWatch(path))
	expectResolved(t, reread.service, alphaRef, "DSH_REVIEW_INNER: injected", "file")
	expectUnresolved(t, reread.service, innerRef)
	expectText(t, path, "version: 1\nrefs:\n  DSH_REVIEW_ALPHA: \"DSH_REVIEW_INNER: injected\"\n")
}
