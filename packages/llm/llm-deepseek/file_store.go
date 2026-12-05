// Port of DSH packages/llm/llm-deepseek/src/file-store.ts.
//
// DeepSeek Files API upload reuse, invalidation, and quota recovery.

package llmdeepseek

import (
	"context"
	"errors"
	"math"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/zeokeel/zeokeel/packages/llm/llm"
	"github.com/zeokeel/zeokeel/packages/util/timeout"
)

const ownedFilePrefix = "dsh-"

// FilesAPITimeout is the per-image deadline code whose expiry during upload
// starts Files backoff.
const FilesAPITimeout = "DEEPSEEK_FILES_API_TIMEOUT"

type uploadBackoff struct {
	interval  uint64
	reason    *timeout.TimeoutReason
	remaining uint64
}

// DeepSeekFilePolicy is the resolved file-store policy from the plugin
// configuration.
type DeepSeekFilePolicy struct {
	ExpiresAfterSeconds  float64
	RefreshMarginSeconds float64
	QuotaCleanupBatch    int
	// UploadConcurrency is the maximum simultaneous file resolutions in one model request.
	UploadConcurrency int
	// UploadTimeoutMs is the per-image resolution deadline, including retry delays.
	UploadTimeoutMs float64
	// UploadMaxRetries are the additional attempts shared by rate-limit and quota recovery.
	UploadMaxRetries int
	// UploadRetryDelayMs is the local delay after HTTP 429.
	UploadRetryDelayMs float64
}

// DeepSeekFileConnection are the connection facts needed by file operations.
type DeepSeekFileConnection struct {
	BaseURL string
	// Headers are the provider-resolved authentication headers for this endpoint.
	Headers map[string]string
}

// DeepSeekFileReference is the result of one file-id resolution.
type DeepSeekFileReference struct {
	Record   DeepSeekUploadRecord
	Uploaded bool
}

// FileStoreOptions are the testable index, clock, and transport boundaries.
type FileStoreOptions struct {
	Index *DeepSeekUploadIndex
	// Now returns Unix milliseconds (nil = wall clock).
	Now        func() float64
	HTTPClient HTTPDoer
}

// FileRequestBackoff is the timeout decision shared by all cache misses in
// one model request on the same endpoint and credential.
type FileRequestBackoff struct {
	mu sync.Mutex
	// decided is false before the first cache miss.
	decided bool
	// skippedAfter is nil when uploads are admitted, or the timeout behind the skip.
	skippedAfter *timeout.TimeoutReason
}

type sharedUpload struct {
	ctx             context.Context
	cancel          context.CancelCauseFunc
	done            chan struct{}
	result          DeepSeekFileReference
	err             error
	settled         bool
	waiters         int
	onUploadTimeout func(reason *timeout.TimeoutReason)
}

type quotaRecovery struct {
	done      chan struct{}
	available int
}

// fileScope: the Files resource's parent URL identifies the upload namespace.
func fileScope(connection DeepSeekFileConnection) DeepSeekFileScope {
	return DeepSeekFileScopeOf(MessagesAPIRoot(connection.BaseURL), SerializeAuthHeaders(connection.Headers))
}

func mediaExtension(mediaType llm.ImageMediaType) string {
	switch mediaType {
	case llm.ImagePNG:
		return "png"
	case llm.ImageJPEG:
		return "jpeg"
	case llm.ImageWebP:
		return "webp"
	case llm.ImageGIF:
		return "gif"
	}
	return ""
}

func sliceString(text string, start, end int) string {
	start, end = min(start, len(text)), min(end, len(text))
	return text[start:end]
}

func uploadFilename(version llm.RequestImageAttachment) string {
	prefix := len("sha256:")
	attachment := sliceString(string(version.Attachment.AttachmentID), prefix, prefix+16)
	variant := sliceString(string(version.VariantID), prefix, prefix+8)
	return ownedFilePrefix + attachment + "-" + variant + "." + mediaExtension(version.MediaType)
}

// DeepSeekFileStore is the user-scoped durable file-id reuse for the DeepSeek
// route.
type DeepSeekFileStore struct {
	index  *DeepSeekUploadIndex
	now    func() float64
	client HTTPDoer

	mu              sync.Mutex
	backoffs        map[DeepSeekFileScope]*uploadBackoff
	inflight        map[string]*sharedUpload
	quotaRecoveries map[DeepSeekFileScope]*quotaRecovery
}

// NewDeepSeekFileStore builds a store.
func NewDeepSeekFileStore(options FileStoreOptions) *DeepSeekFileStore {
	store := &DeepSeekFileStore{
		index: options.Index, now: options.Now, client: options.HTTPClient,
		backoffs: map[DeepSeekFileScope]*uploadBackoff{}, inflight: map[string]*sharedUpload{},
		quotaRecoveries: map[DeepSeekFileScope]*quotaRecovery{},
	}
	if store.index == nil {
		store.index = NewDeepSeekUploadIndex("")
	}
	if store.now == nil {
		store.now = func() float64 { return float64(time.Now().UnixMilli()) }
	}
	return store
}

func (s *DeepSeekFileStore) filesClient(connection DeepSeekFileConnection) *DeepSeekFilesClient {
	return NewDeepSeekFilesClient(FilesClientOptions{BaseURL: connection.BaseURL, Headers: connection.Headers, HTTPClient: s.client})
}

func abortReason(ctx context.Context) error {
	if cause := context.Cause(ctx); cause != nil {
		return cause
	}
	return errors.New("DeepSeek file upload cancelled with a non-Error reason.")
}

func (s *DeepSeekFileStore) waitForUpload(operation *sharedUpload, ctx context.Context) (DeepSeekFileReference, error) {
	if ctx != nil && ctx.Err() != nil {
		// A waiter that aborts before it registers still owns this upload: no
		// other waiter will stop the shared transport, so stop it here. DSH
		// cannot reach this window (its waitForUpload starts in the same tick
		// as the upload); Go's upload goroutine can be preempted first.
		s.mu.Lock()
		abandoned := operation.waiters == 0 && !operation.settled
		hook := operation.onUploadTimeout
		s.mu.Unlock()
		if abandoned {
			if expired := timeout.TimeoutOf(ctx, FilesAPITimeout); expired != nil && hook != nil {
				hook(expired)
			}
			operation.cancel(abortReason(ctx))
		}
		return DeepSeekFileReference{}, context.Cause(ctx)
	}
	s.mu.Lock()
	operation.waiters++
	s.mu.Unlock()
	released := false
	release := func(cancelled error) {
		s.mu.Lock()
		defer s.mu.Unlock()
		if released {
			return
		}
		released = true
		operation.waiters--
		if cancelled != nil && operation.waiters == 0 && !operation.settled {
			operation.cancel(cancelled)
		}
	}
	if ctx == nil {
		<-operation.done
		release(nil)
		return operation.result, operation.err
	}
	select {
	case <-operation.done:
		release(nil)
		return operation.result, operation.err
	case <-ctx.Done():
		reason := abortReason(ctx)
		if expired := timeout.TimeoutOf(ctx, FilesAPITimeout); expired != nil {
			s.mu.Lock()
			hook := operation.onUploadTimeout
			s.mu.Unlock()
			if hook != nil {
				hook(expired)
			}
		}
		release(reason)
		return DeepSeekFileReference{}, reason
	}
}

// EnsureUploaded resolves or uploads one deterministic request image.
// Concurrent calls share one upload while retaining independent waits; the
// shared transport stops when no waiter remains. request is the timeout
// backoff decision shared by images in the same request (nil counts
// independently). During backoff the first cache miss consumes one skip for
// the request; skipped uploads fail with FILES_API_SKIPPED.
func (s *DeepSeekFileStore) EnsureUploaded(
	ctx context.Context, version llm.RequestImageAttachment, connection DeepSeekFileConnection,
	policy DeepSeekFilePolicy, request *FileRequestBackoff,
) (DeepSeekFileReference, error) {
	if ctx != nil && ctx.Err() != nil {
		return DeepSeekFileReference{}, context.Cause(ctx)
	}
	if request == nil {
		request = &FileRequestBackoff{}
	}
	if version.Bytes > MaxImageBytes {
		return DeepSeekFileReference{}, llm.NewLlmError("DeepSeek image exceeds the 32 MiB per-image limit.", "INVALID_REQUEST", nil)
	}
	scope := fileScope(connection)
	marginMs := policy.RefreshMarginSeconds * 1_000
	startedAt := s.now()
	cached, err := s.index.Get(ctx, scope, version.VariantID, startedAt, marginMs)
	if err != nil {
		return DeepSeekFileReference{}, err
	}
	if ctx != nil && ctx.Err() != nil {
		return DeepSeekFileReference{}, context.Cause(ctx)
	}
	if cached != nil {
		return DeepSeekFileReference{Record: *cached, Uploaded: false}, nil
	}
	request.mu.Lock()
	if !request.decided {
		request.decided = true
		s.mu.Lock()
		if backoff := s.backoffs[scope]; backoff != nil && backoff.remaining > 0 {
			backoff.remaining--
			request.skippedAfter = backoff.reason
		}
		s.mu.Unlock()
	}
	skipped := request.skippedAfter
	request.mu.Unlock()
	if skipped != nil {
		return DeepSeekFileReference{}, llm.LlmErrorFromFailure(llm.LlmFailure{
			Message: "DeepSeek Files API upload skipped after a timeout.", Code: "FILES_API_SKIPPED",
		}, skipped)
	}
	key := string(scope) + "\x00" + string(version.VariantID)
	s.mu.Lock()
	active := s.inflight[key]
	if active != nil && active.ctx.Err() != nil {
		delete(s.inflight, key)
		active = nil
	}
	if active != nil {
		s.mu.Unlock()
		return s.waitForUpload(active, ctx)
	}
	uploadCtx, cancel := context.WithCancelCause(context.Background())
	shared := &sharedUpload{ctx: uploadCtx, cancel: cancel, done: make(chan struct{})}
	s.inflight[key] = shared
	s.mu.Unlock()
	go func() {
		result, err := s.uploadOnce(version, connection, policy, scope, shared, startedAt+policy.UploadTimeoutMs)
		s.mu.Lock()
		shared.result, shared.err, shared.settled = result, err, true
		if s.inflight[key] == shared {
			delete(s.inflight, key)
		}
		s.mu.Unlock()
		close(shared.done)
	}()
	return s.waitForUpload(shared, ctx)
}

func (s *DeepSeekFileStore) uploadOnce(
	version llm.RequestImageAttachment, connection DeepSeekFileConnection, policy DeepSeekFilePolicy,
	scope DeepSeekFileScope, shared *sharedUpload, retryUntil float64,
) (DeepSeekFileReference, error) {
	signal := shared.ctx
	marginMs := policy.RefreshMarginSeconds * 1_000
	client := s.filesClient(connection)
	upload := func() (DeepSeekUploadRecord, error) {
		if signal.Err() != nil {
			return DeepSeekUploadRecord{}, context.Cause(signal)
		}
		s.mu.Lock()
		previous := s.backoffs[scope]
		// Count overlapping uploads from one failure interval once, even if an aborted transport never settles.
		shared.onUploadTimeout = func(reason *timeout.TimeoutReason) {
			s.mu.Lock()
			defer s.mu.Unlock()
			current := s.backoffs[scope]
			if current != nil && current != previous {
				return
			}
			interval := uint64(1)
			if current != nil {
				interval = current.interval * 2
			}
			s.backoffs[scope] = &uploadBackoff{interval: interval, remaining: interval, reason: reason}
		}
		s.mu.Unlock()
		remote, err := client.Upload(signal, FileUpload{
			Data: version.Data, MediaType: version.MediaType, Filename: uploadFilename(version),
			ExpiresAfterSeconds: policy.ExpiresAfterSeconds,
		})
		s.mu.Lock()
		shared.onUploadTimeout = nil
		s.mu.Unlock()
		if err != nil {
			return DeepSeekUploadRecord{}, err
		}
		if remote.Bytes != float64(len(version.Data)) {
			return DeepSeekUploadRecord{}, llm.NewLlmError("DeepSeek Files API upload response does not match the submitted image.", "INVALID_RESPONSE", nil)
		}
		if signal.Err() == nil {
			s.mu.Lock()
			delete(s.backoffs, scope)
			s.mu.Unlock()
		}
		return DeepSeekUploadRecord{
			Scope: scope, AttachmentID: version.Attachment.AttachmentID, VariantID: version.VariantID,
			FileID: remote.ID, Bytes: remote.Bytes, CreatedAt: remote.CreatedAt * 1_000, ExpiresAt: *remote.ExpiresAt * 1_000,
		}, nil
	}
	var candidate DeepSeekUploadRecord
	reclaimed := false
	for attempt := 0; ; attempt++ {
		record, err := upload()
		if err == nil {
			candidate = record
			break
		}
		if attempt >= policy.UploadMaxRetries {
			return DeepSeekFileReference{}, err
		}
		if IsFilesQuotaError(err) {
			if reclaimed {
				return DeepSeekFileReference{}, err
			}
			reserved, reserveErr := s.reserveQuotaSlot(signal, scope, connection, policy.QuotaCleanupBatch)
			if reserveErr != nil {
				return DeepSeekFileReference{}, reserveErr
			}
			if !reserved {
				return DeepSeekFileReference{}, err
			}
			reclaimed = true
			continue
		}
		var files *DeepSeekFilesError
		if !errors.As(err, &files) || files.Code != "RATE_LIMIT" {
			return DeepSeekFileReference{}, err
		}
		wait := policy.UploadRetryDelayMs
		if files.Failure.ProviderRetryAfterMs != nil {
			wait = math.Max(*files.Failure.ProviderRetryAfterMs, wait)
		}
		if wait >= retryUntil-s.now() {
			return DeepSeekFileReference{}, err
		}
		timer := time.NewTimer(time.Duration(wait * float64(time.Millisecond)))
		select {
		case <-timer.C:
		case <-signal.Done():
			timer.Stop()
			return DeepSeekFileReference{}, context.Cause(signal)
		}
	}
	committed, err := s.index.Commit(candidate, s.now(), marginMs)
	if err != nil {
		return DeepSeekFileReference{}, err
	}
	if !committed.Accepted {
		// The winning mapping is durable. A failed duplicate cleanup affects quota only and is retried by recovery.
		_ = client.Delete(signal, candidate.FileID)
	}
	return DeepSeekFileReference{Record: committed.Record, Uploaded: committed.Accepted}, nil
}

// reserveQuotaSlot: overlapping quota failures claim distinct deleted slots,
// listing again only when the batch runs out.
func (s *DeepSeekFileStore) reserveQuotaSlot(ctx context.Context, scope DeepSeekFileScope, connection DeepSeekFileConnection, count int) (bool, error) {
	s.mu.Lock()
	previous := s.quotaRecoveries[scope]
	next := &quotaRecovery{done: make(chan struct{})}
	s.quotaRecoveries[scope] = next
	s.mu.Unlock()
	available := 0
	defer func() {
		next.available = available
		close(next.done)
		s.mu.Lock()
		if s.quotaRecoveries[scope] == next {
			delete(s.quotaRecoveries, scope)
		}
		s.mu.Unlock()
	}()
	if previous != nil {
		<-previous.done
		available = previous.available
	}
	if ctx.Err() != nil {
		return false, context.Cause(ctx)
	}
	if available > 0 {
		available--
		return true, nil
	}
	deleted, err := s.ReclaimOldestOwned(ctx, connection, count)
	if err != nil {
		return false, err
	}
	available = max(0, deleted-1)
	return deleted > 0, nil
}

// Invalidate invalidates exact local mappings in one index update after a
// model request rejects their remote ids.
func (s *DeepSeekFileStore) Invalidate(generations []FileGeneration, connection DeepSeekFileConnection) error {
	return s.index.Remove(fileScope(connection), generations)
}

// Release deletes the indexed remote file for one attachment and removes its
// local mapping; it reports whether an indexed file existed and was deleted.
func (s *DeepSeekFileStore) Release(ctx context.Context, version llm.RequestImageAttachment, connection DeepSeekFileConnection, policy DeepSeekFilePolicy) (bool, error) {
	scope := fileScope(connection)
	record, err := s.index.Get(nil, scope, version.VariantID, s.now(), policy.RefreshMarginSeconds*1_000)
	if err != nil || record == nil {
		return false, err
	}
	if err := s.filesClient(connection).Delete(ctx, record.FileID); err != nil {
		return false, err
	}
	if err := s.index.Remove(scope, []FileGeneration{{VariantID: version.VariantID, FileID: record.FileID}}); err != nil {
		return false, err
	}
	return true, nil
}

// ReclaimOldestOwned deletes the oldest provider files whose names identify
// harness ownership and returns the number deleted.
func (s *DeepSeekFileStore) ReclaimOldestOwned(ctx context.Context, connection DeepSeekFileConnection, count int) (int, error) {
	client := s.filesClient(connection)
	var after *DeepSeekFileID
	type owned struct {
		id        DeepSeekFileID
		createdAt float64
	}
	candidates := []owned{}
	limit := 1_000
	for {
		page, err := client.List(ctx, FileListOptions{After: after, Limit: &limit})
		if err != nil {
			return 0, err
		}
		for _, file := range page.Data {
			if strings.HasPrefix(file.Filename, ownedFilePrefix) {
				candidates = append(candidates, owned{file.ID, file.CreatedAt})
			}
		}
		// The API offers no ascending-order query; retain the oldest candidates across every page.
		slices.SortStableFunc(candidates, func(left, right owned) int {
			switch {
			case left.createdAt < right.createdAt:
				return -1
			case left.createdAt > right.createdAt:
				return 1
			}
			return 0
		})
		if len(candidates) > count {
			candidates = candidates[:count]
		}
		if !page.HasMore || page.LastID == nil || (after != nil && *page.LastID == *after) {
			break
		}
		after = page.LastID
	}
	for _, file := range candidates {
		if err := client.Delete(ctx, file.id); err != nil {
			return 0, err
		}
	}
	return len(candidates), nil
}

// ReleaseAll deletes every remote harness-owned file in the active API-key
// namespace and clears its index; it returns the number deleted.
func (s *DeepSeekFileStore) ReleaseAll(ctx context.Context, connection DeepSeekFileConnection) (int, error) {
	total := 0
	for {
		deleted, err := s.ReclaimOldestOwned(ctx, connection, 1_000)
		if err != nil {
			return total, err
		}
		total += deleted
		if deleted < 1_000 {
			break
		}
	}
	return total, s.index.Clear(fileScope(connection))
}
