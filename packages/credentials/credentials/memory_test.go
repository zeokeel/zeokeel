// Port of DSH packages/credentials/credentials/tests/memory.ts.
//
// In-memory credentials provider for interface and consumer tests: one
// always-writable `memory` source seeded from plugin config.

package credentials

import (
	"errors"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"
)

// MemoryCredentials is the in-memory provider.
type MemoryCredentials struct {
	Notifier
	mu      sync.Mutex
	store   map[string]string
	records map[CredentialKey]*CredentialRecord
	order   []CredentialKey
}

// NewMemoryCredentials seeds the store.
func NewMemoryCredentials(ctx cordis.Context, seed map[string]string) *MemoryCredentials {
	m := &MemoryCredentials{Notifier: Notifier{Ctx: ctx}, store: map[string]string{}, records: map[CredentialKey]*CredentialRecord{}}
	for key, value := range seed {
		m.store[key] = value
	}
	return m
}

func (m *MemoryCredentials) Resolve(ref CredentialRef) (*ResolvedCredential, error) {
	m.mu.Lock()
	value, ok := m.store[string(ref)]
	m.mu.Unlock()
	if !ok || value == "" {
		return nil, nil
	}
	return &ResolvedCredential{Value: value, Source: "memory"}, nil
}

func (m *MemoryCredentials) Describe(ref CredentialRef) (CredentialInfo, error) {
	m.mu.Lock()
	value, ok := m.store[string(ref)]
	m.mu.Unlock()
	configured := ok && value != ""
	info := CredentialInfo{Configured: configured, Writable: true}
	if configured {
		info.Source = "memory"
	}
	return info, nil
}

func (m *MemoryCredentials) Set(ref CredentialRef, value string) error {
	if value == "" {
		return errors.New("memory credentials: an empty value cannot be stored; use unset")
	}
	m.mu.Lock()
	m.store[string(ref)] = value
	m.mu.Unlock()
	m.Ctx.Emit(EventReferenceUpdated, ref)
	return nil
}

func (m *MemoryCredentials) Unset(ref CredentialRef) error {
	m.mu.Lock()
	_, ok := m.store[string(ref)]
	delete(m.store, string(ref))
	m.mu.Unlock()
	if ok {
		m.Ctx.Emit(EventReferenceUpdated, ref)
	}
	return nil
}

func (m *MemoryCredentials) ReadRecord(key CredentialKey) (*CredentialRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.records[key], nil
}

func (m *MemoryCredentials) DescribeRecord(key CredentialKey) (CredentialRecordInfo, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	stored := m.records[key]
	if stored == nil {
		return CredentialRecordInfo{Configured: false, Writable: true}, nil
	}
	return CredentialRecordInfo{Configured: true, Kind: stored.Kind, Writable: true}, nil
}

func (m *MemoryCredentials) ListRecords() ([]CredentialRecordEntry, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	entries := []CredentialRecordEntry{}
	for _, key := range m.order {
		entries = append(entries, CredentialRecordEntry{Key: key, Kind: m.records[key].Kind})
	}
	return entries, nil
}

func (m *MemoryCredentials) ModifyRecord(key CredentialKey, mutate RecordMutation) (*CredentialRecord, error) {
	m.mu.Lock()
	current := m.records[key]
	m.mu.Unlock()
	next, err := mutate(current)
	if err != nil {
		return nil, err
	}
	if next == nil {
		return current, nil
	}
	m.mu.Lock()
	if _, ok := m.records[key]; !ok {
		m.order = append(m.order, key)
	}
	m.records[key] = next
	m.mu.Unlock()
	m.Ctx.Emit(EventRecordUpdated, key)
	return next, nil
}

func (m *MemoryCredentials) DeleteRecord(key CredentialKey) error {
	m.mu.Lock()
	_, ok := m.records[key]
	if ok {
		delete(m.records, key)
		for i, k := range m.order {
			if k == key {
				m.order = append(m.order[:i], m.order[i+1:]...)
				break
			}
		}
	}
	m.mu.Unlock()
	if ok {
		m.Ctx.Emit(EventRecordUpdated, key)
	}
	return nil
}

// memoryPlugin mounts a MemoryCredentials as `credentials`.
type memoryPlugin struct{ seed map[string]string }

func (memoryPlugin) Name() string { return "memory-credentials" }

func (p memoryPlugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	_, err := ctx.Provide(Key, CredentialProvider(NewMemoryCredentials(ctx, p.seed)))
	return err
}
