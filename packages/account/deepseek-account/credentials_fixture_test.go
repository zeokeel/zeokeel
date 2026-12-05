// Test support for the account.spec.ts cases whose fixture replaces methods of
// the mounted credentials service with spies (a failing deleteRecord /
// readRecord / modifyRecord, a held write). Go has no monkey patching: the
// service here is a test-local provider that delegates to a real
// credentials-local provider and lets one test intercept those calls.

package deepseekaccount

import (
	"path/filepath"
	"sync"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/credentials/credentials"
	credentialslocal "github.com/zeokeel/zeokeel/packages/credentials/credentials-local"
)

// fakeCredentialProvider is the mounted `credentials` service: every method
// delegates to a real credentials-local provider, except the account record
// operations one test intercepts through the hooks below.
type fakeCredentialProvider struct {
	real *credentialslocal.LocalCredentialProvider
	// ctx is the context the service is provided on; record updates of a
	// provider mounted elsewhere are re-emitted here.
	ctx cordis.Context

	mu     sync.Mutex
	read   func(key credentials.CredentialKey, next func() (*credentials.CredentialRecord, error)) (*credentials.CredentialRecord, error)
	modify func(key credentials.CredentialKey, next func() (*credentials.CredentialRecord, error)) (*credentials.CredentialRecord, error)
	delete func(key credentials.CredentialKey, next func() error) error
}

var _ credentials.CredentialProvider = (*fakeCredentialProvider)(nil)

func newFakeCredentialProvider(t *testing.T) *fakeCredentialProvider {
	t.Helper()
	// The real provider owns storage; its own record notifications go to this
	// private root and are re-emitted on the test's root after a commit.
	storage := cordis.Root()
	t.Cleanup(func() { _ = storage.DisposeAll() })
	real, err := credentialslocal.Apply(storage, credentialslocal.Config{
		Path: filepath.Join(t.TempDir(), "credentials.yaml"),
	})
	if err != nil {
		t.Fatal(err)
	}
	return &fakeCredentialProvider{real: real}
}

func (f *fakeCredentialProvider) mount(ctx cordis.Context) {
	f.ctx = ctx
	if _, err := ctx.Provide(credentials.Key, credentials.CredentialProvider(f)); err != nil {
		panic(err)
	}
}

func (f *fakeCredentialProvider) setRead(hook func(credentials.CredentialKey, func() (*credentials.CredentialRecord, error)) (*credentials.CredentialRecord, error)) {
	f.mu.Lock()
	f.read = hook
	f.mu.Unlock()
}

func (f *fakeCredentialProvider) setModify(hook func(credentials.CredentialKey, func() (*credentials.CredentialRecord, error)) (*credentials.CredentialRecord, error)) {
	f.mu.Lock()
	f.modify = hook
	f.mu.Unlock()
}

func (f *fakeCredentialProvider) setDelete(hook func(credentials.CredentialKey, func() error) error) {
	f.mu.Lock()
	f.delete = hook
	f.mu.Unlock()
}

func (f *fakeCredentialProvider) Resolve(ref credentials.CredentialRef) (*credentials.ResolvedCredential, error) {
	return f.real.Resolve(ref)
}

func (f *fakeCredentialProvider) Describe(ref credentials.CredentialRef) (credentials.CredentialInfo, error) {
	return f.real.Describe(ref)
}

func (f *fakeCredentialProvider) Set(ref credentials.CredentialRef, value string) error {
	return f.real.Set(ref, value)
}

func (f *fakeCredentialProvider) Unset(ref credentials.CredentialRef) error {
	return f.real.Unset(ref)
}

func (f *fakeCredentialProvider) ReadRecord(key credentials.CredentialKey) (*credentials.CredentialRecord, error) {
	f.mu.Lock()
	hook := f.read
	f.mu.Unlock()
	next := func() (*credentials.CredentialRecord, error) { return f.real.ReadRecord(key) }
	if hook == nil {
		return next()
	}
	return hook(key, next)
}

func (f *fakeCredentialProvider) DescribeRecord(key credentials.CredentialKey) (credentials.CredentialRecordInfo, error) {
	return f.real.DescribeRecord(key)
}

func (f *fakeCredentialProvider) ListRecords() ([]credentials.CredentialRecordEntry, error) {
	return f.real.ListRecords()
}

func (f *fakeCredentialProvider) ModifyRecord(key credentials.CredentialKey, mutate credentials.RecordMutation) (*credentials.CredentialRecord, error) {
	f.mu.Lock()
	hook := f.modify
	f.mu.Unlock()
	next := func() (*credentials.CredentialRecord, error) {
		record, err := f.real.ModifyRecord(key, mutate)
		if err == nil {
			f.ctx.Emit(credentials.EventRecordUpdated, key)
		}
		return record, err
	}
	if hook == nil {
		return next()
	}
	return hook(key, next)
}

func (f *fakeCredentialProvider) DeleteRecord(key credentials.CredentialKey) error {
	f.mu.Lock()
	hook := f.delete
	f.mu.Unlock()
	next := func() error {
		err := f.real.DeleteRecord(key)
		if err == nil {
			f.ctx.Emit(credentials.EventRecordUpdated, key)
		}
		return err
	}
	if hook == nil {
		return next()
	}
	return hook(key, next)
}
