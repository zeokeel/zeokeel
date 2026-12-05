// Port of DSH packages/credentials/authorization/tests/memory.ts.
//
// In-memory credentials provider: only the record half is exercised.

package authorization

import (
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/credentials/credentials"
)

type memoryCredentials struct {
	ctx     cordis.Context
	mu      sync.Mutex
	records map[credentials.CredentialKey]credentials.CredentialRecord
	// beforeModify, when set, runs before each ModifyRecord (a spy hook).
	beforeModify func()
}

func (*memoryCredentials) Name() string { return credentials.ServiceName }

func (m *memoryCredentials) Resolve(credentials.CredentialRef) (*credentials.ResolvedCredential, error) {
	return nil, nil
}

func (m *memoryCredentials) Describe(credentials.CredentialRef) (credentials.CredentialInfo, error) {
	return credentials.CredentialInfo{Writable: true}, nil
}

func (m *memoryCredentials) Set(credentials.CredentialRef, string) error { return nil }
func (m *memoryCredentials) Unset(credentials.CredentialRef) error       { return nil }

func (m *memoryCredentials) ReadRecord(key credentials.CredentialKey) (*credentials.CredentialRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	record, ok := m.records[key]
	if !ok {
		return nil, nil
	}
	return &record, nil
}

func (m *memoryCredentials) DescribeRecord(key credentials.CredentialKey) (credentials.CredentialRecordInfo, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	record, ok := m.records[key]
	if !ok {
		return credentials.CredentialRecordInfo{Writable: true}, nil
	}
	return credentials.CredentialRecordInfo{Configured: true, Kind: record.Kind, Writable: true}, nil
}

func (m *memoryCredentials) ListRecords() ([]credentials.CredentialRecordEntry, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []credentials.CredentialRecordEntry{}
	for key, record := range m.records {
		out = append(out, credentials.CredentialRecordEntry{Key: key, Kind: record.Kind})
	}
	return out, nil
}

func (m *memoryCredentials) ModifyRecord(key credentials.CredentialKey, mutate credentials.RecordMutation) (*credentials.CredentialRecord, error) {
	if m.beforeModify != nil {
		m.beforeModify()
	}
	m.mu.Lock()
	var current *credentials.CredentialRecord
	if record, ok := m.records[key]; ok {
		current = &record
	}
	m.mu.Unlock()
	next, err := mutate(current)
	if err != nil || next == nil {
		return current, err
	}
	m.mu.Lock()
	m.records[key] = *next
	m.mu.Unlock()
	m.ctx.Emit(credentials.EventRecordUpdated, key)
	return next, nil
}

func (m *memoryCredentials) DeleteRecord(key credentials.CredentialKey) error {
	m.mu.Lock()
	_, ok := m.records[key]
	delete(m.records, key)
	m.mu.Unlock()
	if ok {
		m.ctx.Emit(credentials.EventRecordUpdated, key)
	}
	return nil
}
