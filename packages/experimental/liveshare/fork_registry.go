// Port of DSH packages/experimental/liveshare/src/host/fork-registry.ts.
//
// Durable record of the child sessions a fork created, under either share tier.
// The registry knows which share and which viewer produced a child, so a
// viewer's list shows only its own children, a revoked share stops its
// children, and a child's prompt can be refused for a reason the Host can name.
//
// One DSH home can be served by several Host processes, so every change is
// committed as a read-modify-write under the cross-process writer lock of
// util/atomic-write: the file is re-read inside the lock, this process's own
// changes are applied to what it holds, and the result replaces the file in one
// atomic step.

package liveshare

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/zeokeel/zeokeel/packages/util/atomic-write"
)

// ForkCreator is the trusted creator identity of one child session.
type ForkCreator struct {
	ProviderID string `json:"providerId"`
	TenantID   string `json:"tenantId"`
	SubjectID  string `json:"subjectId"`
}

// ForkRecord is one recorded child session and where it came from.
type ForkRecord struct {
	ChildSessionID  string      `json:"childSessionId"`
	ShareID         string      `json:"shareId"`
	SourceSessionID string      `json:"sourceSessionId"`
	Boundary        int64       `json:"boundary"`
	Creator         ForkCreator `json:"creator"`
	CreatedAt       string      `json:"createdAt"`
	RevokedAt       *string     `json:"revokedAt,omitempty"`
}

// The stable reasons one child session may not run a prompt.
const (
	ForkPromptRefusalUnknownChild       = "fork-unknown-child"
	ForkPromptRefusalViewerMismatch     = "fork-viewer-mismatch"
	ForkPromptRefusalSourceRevoked      = "fork-source-revoked"
	ForkPromptRefusalCeilingUninstalled = "fork-ceiling-uninstalled"
	ForkPromptRefusalPrepareFailed      = "fork-prepare-failed"
)

// ForkPromptDecision reports whether one child may accept a prompt.
type ForkPromptDecision struct {
	OK      bool
	Code    string
	Message string
}

// ForkOperation is one logical fork request this host already served.
type ForkOperation struct {
	Key            string `json:"key"`
	ChildSessionID string `json:"childSessionId"`
	Boundary       int64  `json:"boundary"`
	Ready          bool   `json:"ready"`
	Status         int    `json:"status"`
	Body           any    `json:"body,omitempty"`
}

// forkRegistryFile is the persisted document.
type forkRegistryFile struct {
	Version    int             `json:"version"`
	Forks      []ForkRecord    `json:"forks"`
	Operations []ForkOperation `json:"operations"`
}

// registryEntries are the entries one registry document holds.
type registryEntries struct {
	forks      []ForkRecord
	operations []ForkOperation
}

// forkRegistryDelta is one batch of this process's changes.
type forkRegistryDelta struct {
	forks       map[string]ForkRecord
	operations  map[string]ForkOperation
	revocations map[string]string
}

// ForkRegistry is the child-session registry with owner-only persistence and a
// default-deny prompt gate.
type ForkRegistry struct {
	file string

	mu         sync.Mutex
	records    map[string]ForkRecord
	operations map[string]ForkOperation
	pending    forkRegistryDelta
	// withdrawnShares are the shares this process withdrew, so a repeated
	// withdrawal of the same share is suppressed.
	withdrawnShares map[string]string
	enforced        map[string]ForkCeiling

	commitMu sync.Mutex
}

// NewForkRegistry reads one registry file and returns the registry that owns it.
func NewForkRegistry(file string) *ForkRegistry {
	registry := &ForkRegistry{file: file, records: map[string]ForkRecord{}, operations: map[string]ForkOperation{},
		withdrawnShares: map[string]string{}, enforced: map[string]ForkCeiling{},
		pending: forkRegistryDelta{forks: map[string]ForkRecord{}, operations: map[string]ForkOperation{}, revocations: map[string]string{}}}
	document, err := readForkRegistry(file)
	if err != nil {
		// A corrupt registry is treated as empty: children then read as unknown
		// and are refused.
		return registry
	}
	for _, record := range document.forks {
		registry.records[record.ChildSessionID] = record
	}
	for _, operation := range document.operations {
		registry.operations[operation.Key] = operation
	}
	return registry
}

// OperationOf returns the child one logical fork request already produced.
func (r *ForkRegistry) OperationOf(key string) *ForkOperation {
	r.mu.Lock()
	defer r.mu.Unlock()
	operation, ok := r.operations[key]
	if !ok {
		return nil
	}
	copied := operation
	return &copied
}

// RecordOperation records one served fork under its logical identity.
func (r *ForkRegistry) RecordOperation(operation ForkOperation) error {
	r.mu.Lock()
	r.operations[operation.Key] = operation
	r.pending.operations[operation.Key] = operation
	r.mu.Unlock()
	return r.persist()
}

// ReserveOperation binds one logical request to the boundary it named.
func (r *ForkRegistry) ReserveOperation(key string, boundary int64) error {
	r.mu.Lock()
	if _, exists := r.operations[key]; exists {
		r.mu.Unlock()
		return nil
	}
	operation := ForkOperation{Key: key, Boundary: boundary}
	r.operations[key] = operation
	r.pending.operations[key] = operation
	r.mu.Unlock()
	return r.persist()
}

// InstallEnforcement records that one child's own execution limit is installed.
func (r *ForkRegistry) InstallEnforcement(childSessionID string, ceiling ForkCeiling) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.records[childSessionID]; !ok {
		return false
	}
	r.enforced[childSessionID] = ceiling
	return true
}

// ReleaseEnforcement records that one child's guard is gone.
func (r *ForkRegistry) ReleaseEnforcement(childSessionID string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.enforced, childSessionID)
}

// EnforcementInstalled reports whether one child has a live guard.
func (r *ForkRegistry) EnforcementInstalled(childSessionID string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	record, ok := r.records[childSessionID]
	if !ok || record.RevokedAt != nil {
		return false
	}
	_, enforced := r.enforced[childSessionID]
	return enforced
}

// Record writes one child session, replacing an identical previous record.
func (r *ForkRegistry) Record(record ForkRecord) error {
	r.mu.Lock()
	if _, exists := r.records[record.ChildSessionID]; !exists {
		delete(r.withdrawnShares, record.ShareID)
	}
	r.records[record.ChildSessionID] = record
	r.pending.forks[record.ChildSessionID] = record
	r.mu.Unlock()
	return r.persist()
}

// Find returns one recorded child.
func (r *ForkRegistry) Find(childSessionID string) *ForkRecord {
	r.mu.Lock()
	defer r.mu.Unlock()
	record, ok := r.records[childSessionID]
	if !ok {
		return nil
	}
	copied := record
	return &copied
}

// ListForCreator lists the children one viewer created, newest last.
func (r *ForkRegistry) ListForCreator(creator ForkCreator) []ForkRecord {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := []ForkRecord{}
	for _, record := range r.records {
		if sameForkCreator(record.Creator, creator) {
			out = append(out, record)
		}
	}
	return out
}

// ListForShare lists every child of one share, whoever created it.
func (r *ForkRegistry) ListForShare(shareID string) []ForkRecord {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := []ForkRecord{}
	for _, record := range r.records {
		if record.ShareID == shareID {
			out = append(out, record)
		}
	}
	return out
}

// RevokeShare marks every child of one share revoked without deleting it.
func (r *ForkRegistry) RevokeShare(ctx context.Context, shareID string, revokedAt string) error {
	r.mu.Lock()
	changed := false
	for childSessionID, record := range r.records {
		if record.ShareID != shareID || record.RevokedAt != nil {
			continue
		}
		revoked := record
		value := revokedAt
		revoked.RevokedAt = &value
		r.records[childSessionID] = revoked
		r.pending.forks[childSessionID] = revoked
		changed = true
	}
	if !changed {
		_, withdrawn := r.withdrawnShares[shareID]
		_, owed := r.pending.revocations[shareID]
		if withdrawn && !owed {
			r.mu.Unlock()
			return nil
		}
	}
	r.withdrawnShares[shareID] = revokedAt
	r.pending.revocations[shareID] = revokedAt
	r.mu.Unlock()
	return r.persist()
}

// AllowsPrompt decides whether one child session may run a prompt.
func (r *ForkRegistry) AllowsPrompt(childSessionID string, viewer ForkCreator) ForkPromptDecision {
	r.mu.Lock()
	defer r.mu.Unlock()
	record, ok := r.records[childSessionID]
	if !ok {
		return ForkPromptDecision{Code: ForkPromptRefusalUnknownChild, Message: "this session is not a fork of a share"}
	}
	if !sameForkCreator(record.Creator, viewer) {
		return ForkPromptDecision{Code: ForkPromptRefusalViewerMismatch, Message: "this fork belongs to another viewer"}
	}
	if record.RevokedAt != nil {
		return ForkPromptDecision{Code: ForkPromptRefusalSourceRevoked,
			Message: "the share this fork came from is no longer active"}
	}
	if _, enforced := r.enforced[childSessionID]; !enforced {
		return ForkPromptDecision{Code: ForkPromptRefusalCeilingUninstalled,
			Message: "read-only execution limits are not installed on this host"}
	}
	return ForkPromptDecision{OK: true}
}

// EnforcedCeiling returns the ceiling installed for one child, nil while its
// prompts are refused.
func (r *ForkRegistry) EnforcedCeiling(childSessionID string) *ForkCeiling {
	r.mu.Lock()
	defer r.mu.Unlock()
	record, ok := r.records[childSessionID]
	if !ok || record.RevokedAt != nil {
		return nil
	}
	ceiling, enforced := r.enforced[childSessionID]
	if !enforced {
		return nil
	}
	copied := ceiling
	return &copied
}

// persist commits every change this process made since the previous batch.
func (r *ForkRegistry) persist() error {
	r.commitMu.Lock()
	defer r.commitMu.Unlock()
	r.mu.Lock()
	delta := r.pending
	r.pending = forkRegistryDelta{forks: map[string]ForkRecord{}, operations: map[string]ForkOperation{},
		revocations: map[string]string{}}
	r.mu.Unlock()
	if err := r.commit(delta); err != nil {
		r.retain(delta)
		return err
	}
	return nil
}

// commit applies one batch to the file, holding the cross-process writer lock
// for the whole cycle.
func (r *ForkRegistry) commit(delta forkRegistryDelta) error {
	if err := os.MkdirAll(filepath.Dir(r.file), 0o755); err != nil {
		return err
	}
	_, err := atomicwrite.WithFileLock(context.Background(), r.file, func() (struct{}, error) {
		base, readErr := readForkRegistry(r.file)
		if readErr != nil {
			return struct{}{}, readErr
		}
		forks := map[string]ForkRecord{}
		order := []string{}
		for _, entry := range base.forks {
			if _, exists := forks[entry.ChildSessionID]; !exists {
				order = append(order, entry.ChildSessionID)
			}
			forks[entry.ChildSessionID] = entry
		}
		// A withdrawal names the children that existed when it committed:
		// every entry the file held then, whichever process wrote it.
		for shareID, revokedAt := range delta.revocations {
			for childSessionID, entry := range forks {
				if entry.ShareID != shareID || entry.RevokedAt != nil {
					continue
				}
				revoked := entry
				value := revokedAt
				revoked.RevokedAt = &value
				forks[childSessionID] = revoked
			}
		}
		for childSessionID, entry := range delta.forks {
			if _, exists := forks[childSessionID]; !exists {
				order = append(order, childSessionID)
			}
			if existing, ok := forks[childSessionID]; ok && existing.RevokedAt != nil {
				revoked := entry
				revoked.RevokedAt = existing.RevokedAt
				forks[childSessionID] = revoked
				continue
			}
			forks[childSessionID] = entry
		}
		operations := map[string]ForkOperation{}
		operationOrder := []string{}
		for _, entry := range base.operations {
			if _, exists := operations[entry.Key]; !exists {
				operationOrder = append(operationOrder, entry.Key)
			}
			operations[entry.Key] = entry
		}
		for key, entry := range delta.operations {
			if _, exists := operations[key]; !exists {
				operationOrder = append(operationOrder, key)
			}
			operations[key] = entry
		}
		document := forkRegistryFile{Version: 1, Forks: []ForkRecord{}, Operations: []ForkOperation{}}
		for _, childSessionID := range order {
			document.Forks = append(document.Forks, forks[childSessionID])
		}
		for _, key := range operationOrder {
			document.Operations = append(document.Operations, operations[key])
		}
		content, encodeErr := encodeJSONDocument(document)
		if encodeErr != nil {
			return struct{}{}, encodeErr
		}
		return struct{}{}, atomicwrite.WriteFileAtomic(r.file, content, atomicwrite.WriteFileAtomicOptions{Mode: 0o600})
	}, atomicwrite.FileLockOptions{})
	return err
}

// retain puts a batch that failed to commit back among the pending changes.
func (r *ForkRegistry) retain(delta forkRegistryDelta) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for childSessionID, entry := range delta.forks {
		current, exists := r.records[childSessionID]
		if _, pending := r.pending.forks[childSessionID]; pending || !exists || !sameForkRecord(current, entry) {
			continue
		}
		r.pending.forks[childSessionID] = entry
	}
	for key, entry := range delta.operations {
		current, exists := r.operations[key]
		if _, pending := r.pending.operations[key]; pending || !exists || !sameForkOperation(current, entry) {
			continue
		}
		r.pending.operations[key] = entry
	}
	for shareID, revokedAt := range delta.revocations {
		if r.withdrawnShares[shareID] == revokedAt {
			r.pending.revocations[shareID] = revokedAt
		}
	}
}

// readForkRegistry reads one registry document from disk.
func readForkRegistry(file string) (registryEntries, error) {
	raw, err := os.ReadFile(file)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return registryEntries{}, nil
		}
		return registryEntries{}, err
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var parsed any
	if err := decoder.Decode(&parsed); err != nil {
		return registryEntries{}, notAForkRegistry(file)
	}
	record, ok := parsed.(map[string]any)
	if !ok {
		return registryEntries{}, notAForkRegistry(file)
	}
	version, _ := record["version"].(json.Number)
	if version.String() != "1" {
		return registryEntries{}, notAForkRegistry(file)
	}
	forks, ok := record["forks"].([]any)
	if !ok {
		return registryEntries{}, notAForkRegistry(file)
	}
	entries := registryEntries{forks: []ForkRecord{}}
	for _, value := range forks {
		if entry, ok := readForkRecord(value); ok {
			entries.forks = append(entries.forks, entry)
		}
	}
	if operations, ok := record["operations"].([]any); ok {
		for _, value := range operations {
			if operation, ok := readForkOperation(value); ok {
				entries.operations = append(entries.operations, operation)
			}
		}
	}
	return entries, nil
}

// notAForkRegistry is the failure a rewrite reports instead of discarding a
// document it cannot understand.
func notAForkRegistry(file string) error {
	return errors.New("liveshare: refusing to rewrite " + file + ": not a version 1 fork registry document")
}

func sameForkCreator(left, right ForkCreator) bool {
	return left.ProviderID == right.ProviderID && left.TenantID == right.TenantID && left.SubjectID == right.SubjectID
}

func sameForkRecord(left, right ForkRecord) bool {
	if left.ChildSessionID != right.ChildSessionID || left.ShareID != right.ShareID ||
		left.SourceSessionID != right.SourceSessionID || left.Boundary != right.Boundary ||
		left.CreatedAt != right.CreatedAt || !sameForkCreator(left.Creator, right.Creator) {
		return false
	}
	if (left.RevokedAt == nil) != (right.RevokedAt == nil) {
		return false
	}
	return left.RevokedAt == nil || *left.RevokedAt == *right.RevokedAt
}

func sameForkOperation(left, right ForkOperation) bool {
	return left.Key == right.Key && left.ChildSessionID == right.ChildSessionID && left.Boundary == right.Boundary &&
		left.Ready == right.Ready && left.Status == right.Status
}

// readForkRecord reads one validated child record.
func readForkRecord(value any) (ForkRecord, bool) {
	record, ok := value.(map[string]any)
	if !ok {
		return ForkRecord{}, false
	}
	childSessionID, _ := record["childSessionId"].(string)
	shareID, _ := record["shareId"].(string)
	sourceSessionID, _ := record["sourceSessionId"].(string)
	boundary, boundaryOK := safeIntegerValue(record["boundary"])
	creator, creatorOK := readForkCreator(record["creator"])
	createdAt, _ := record["createdAt"].(string)
	if childSessionID == "" || shareID == "" || sourceSessionID == "" || !boundaryOK || !creatorOK {
		return ForkRecord{}, false
	}
	entry := ForkRecord{ChildSessionID: childSessionID, ShareID: shareID, SourceSessionID: sourceSessionID,
		Boundary: boundary, Creator: creator, CreatedAt: createdAt}
	if revokedAt, present := record["revokedAt"]; present && revokedAt != nil {
		text, ok := revokedAt.(string)
		if !ok {
			return ForkRecord{}, false
		}
		entry.RevokedAt = &text
	}
	return entry, true
}

// readForkOperation reads one persisted operation, keeping the identity→child
// relation older files carry.
func readForkOperation(value any) (ForkOperation, bool) {
	record, ok := value.(map[string]any)
	if !ok {
		return ForkOperation{}, false
	}
	key, _ := record["key"].(string)
	if key == "" {
		return ForkOperation{}, false
	}
	childSessionID, ok := record["childSessionId"].(string)
	if !ok {
		return ForkOperation{}, false
	}
	boundary, ok := safeIntegerValue(record["boundary"])
	if !ok {
		return ForkOperation{}, false
	}
	ready, _ := record["ready"].(bool)
	status := 0
	if raw, present := record["status"]; present {
		if number, ok := safeIntegerValue(raw); ok {
			status = int(number)
		}
	}
	return ForkOperation{Key: key, ChildSessionID: childSessionID, Boundary: boundary, Ready: ready,
		Status: status, Body: record["body"]}, true
}

func readForkCreator(value any) (ForkCreator, bool) {
	record, ok := value.(map[string]any)
	if !ok {
		return ForkCreator{}, false
	}
	providerID, _ := record["providerId"].(string)
	tenantID, _ := record["tenantId"].(string)
	subjectID, _ := record["subjectId"].(string)
	if providerID == "" || subjectID == "" {
		return ForkCreator{}, false
	}
	return ForkCreator{ProviderID: providerID, TenantID: tenantID, SubjectID: subjectID}, true
}

// safeIntegerValue reads one JSON number as a safe integer.
func safeIntegerValue(value any) (int64, bool) {
	switch number := value.(type) {
	case json.Number:
		parsed, err := number.Int64()
		if err != nil || parsed > 1<<53-1 || parsed < -(1<<53-1) {
			return 0, false
		}
		return parsed, true
	case float64:
		if number != float64(int64(number)) || number > 1<<53-1 || number < -(1<<53-1) {
			return 0, false
		}
		return int64(number), true
	}
	return 0, false
}

// isExpiredAt is the millisecond form of IsExpired for callers holding a clock.
func isExpiredAt(expiresAt *string, now time.Time) bool { return IsExpired(expiresAt, now) }
