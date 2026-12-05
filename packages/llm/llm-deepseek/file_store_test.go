// Port of DSH packages/llm/llm-deepseek/tests/file-store.spec.ts.
//
// DSH stubs `fetch` and spies on the upload index; Go drives the real store
// through a scripted HTTPDoer and the real on-disk upload index.

package llmdeepseek

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/packages/llm/llm"
	"github.com/zeokeel/zeokeel/packages/util/timeout"
)

const storeNow = 1_700_000_000_000

var storePolicy = DeepSeekFilePolicy{
	ExpiresAfterSeconds: 604_800, RefreshMarginSeconds: 3_600, QuotaCleanupBatch: 100,
	UploadMaxRetries: 2, UploadRetryDelayMs: 500, UploadConcurrency: 3, UploadTimeoutMs: 60_000,
}

func storeRef(digit string) llm.ImageAttachmentRef {
	return llm.ImageAttachmentRef{AttachmentID: llm.AttachmentID("sha256:" + strings.Repeat(digit, 64)),
		MediaType: llm.ImagePNG, Bytes: 3, Width: 1, Height: 1}
}

// storeVersion is the spec's VERSION for one variant digit.
func storeVersion(digit string) llm.RequestImageAttachment {
	return llm.RequestImageAttachment{
		VariantID: llm.ImageVariantID("sha256:" + strings.Repeat(digit, 64)), Attachment: storeRef("a"),
		Data: []byte{1, 2, 3}, MediaType: llm.ImagePNG, Bytes: 3, Width: 1, Height: 1,
		Depth: "uchar", Space: "srgb", HasAlpha: true,
	}
}

var storeConnection = DeepSeekFileConnection{BaseURL: "https://api.deepseek.com", Headers: map[string]string{"x-api-key": "key"}}

// isoAt formats one Unix-millisecond instant the way the provider reports
// `created_at`.
func isoAt(milliseconds float64) string {
	return time.UnixMilli(int64(milliseconds)).UTC().Format("2006-01-02T15:04:05.000Z")
}

// uploadedFilenamePattern reads the multipart filename in full.
var uploadedFilenamePattern = regexp.MustCompile(`filename="([^"]+)"`)

// digitOf is the first digest character of an attachment id; the store
// fixtures repeat one character, so it identifies the image.
func digitOf(id llm.AttachmentID) string {
	text := string(id)
	return text[len("sha256:") : len("sha256:")+1]
}

// storedFile is one provider file object.
func storedFile(id string, createdAtMs float64, filename string) map[string]any {
	return map[string]any{"id": id, "type": "file", "size_bytes": 3, "created_at": isoAt(createdAtMs),
		"filename": filename, "mime_type": "image/png"}
}

// responseJSONBody encodes value as a 200 JSON response.
func responseJSONBody(value any) *http.Response {
	encoded, _ := json.Marshal(value)
	return jsonResponse(200, string(encoded))
}

// uploadOK is the accepted upload response for one file id.
func uploadOK(id string, bytes int, createdAtMs float64) *http.Response {
	return responseJSONBody(map[string]any{"id": id, "type": "file", "size_bytes": bytes,
		"created_at": isoAt(createdAtMs), "filename": "dsh-upload.png", "mime_type": "image/png"})
}

func deletedResponse(id string) *http.Response {
	return responseJSONBody(map[string]any{"id": id, "type": "file_deleted"})
}

// newStore builds a store over a temp index with a fixed clock and the given
// transport.
func newStore(t *testing.T, transport *scriptedTransport, clock func() float64) (*DeepSeekFileStore, *DeepSeekUploadIndex) {
	t.Helper()
	index := NewDeepSeekUploadIndex(filepath.Join(t.TempDir(), "index.json"))
	return NewDeepSeekFileStore(FileStoreOptions{Index: index, Now: clock, HTTPClient: transport}), index
}

// fixedClock returns a mutable clock function.
func fixedClock() (func() float64, func(float64)) {
	var mu sync.Mutex
	now := float64(storeNow)
	return func() float64 {
			mu.Lock()
			defer mu.Unlock()
			return now
		}, func(value float64) {
			mu.Lock()
			defer mu.Unlock()
			now = value
		}
}

func eventually(t *testing.T, what string, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !condition() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(time.Millisecond)
	}
}

func timeoutOf(t *testing.T, err error, code string) *timeout.TimeoutReason {
	t.Helper()
	if err == nil {
		t.Fatal("want a failure")
	}
	reason := timeout.TimeoutOf(err, code)
	if reason == nil {
		t.Fatalf("%v carries no %s", err, code)
	}
	return reason
}

// uploadIDs hands out `file-api-N` ids in upload order and reports each
// request's resulting file id.
type uploadIDs struct {
	mu    sync.Mutex
	count int
}

func (u *uploadIDs) next() string {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.count++
	return fmt.Sprintf("file-api-%d", u.count)
}

func (u *uploadIDs) issued() int {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.count
}

// blockedUploader answers POST /files with either a blocked wait or a
// successful upload, keyed by the attachment digit.
type blockedUploader struct {
	mu      sync.Mutex
	block   map[string]int // digit -> number of uploads that must block
	entered chan struct{}
	aborted chan error
	proceed chan struct{}
	ids     uploadIDs
	clock   func() float64
}

func newBlockedUploader(clock func() float64) *blockedUploader {
	return &blockedUploader{block: map[string]int{}, entered: make(chan struct{}, 16), aborted: make(chan error, 16),
		proceed: make(chan struct{}), clock: clock}
}

func (b *blockedUploader) blockNext(digit string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.block[digit]++
}

func (b *blockedUploader) handle(request *http.Request, body []byte) (*http.Response, error) {
	digit := uploadedDigit(body)
	b.mu.Lock()
	mustBlock := b.block[digit] > 0
	if mustBlock {
		b.block[digit]--
	}
	b.mu.Unlock()
	if mustBlock {
		b.entered <- struct{}{}
		// Like fetch, an aborted upload rejects instead of settling later.
		select {
		case <-b.proceed:
		case <-request.Context().Done():
			b.aborted <- context.Cause(request.Context())
			return nil, request.Context().Err()
		}
	}
	_ = digit
	return uploadOK(b.ids.next(), bodyData(body), b.clock()), nil
}

// bodyData is the submitted image length: every store fixture is three bytes.
func bodyData([]byte) int { return 3 }

func TestSkipsUploadRequestsBetweenTimeoutsAndResetsAfterAnUpload(t *testing.T) {
	clock, setClock := fixedClock()
	_ = setClock
	uploader := newBlockedUploader(clock)
	transport := &scriptedTransport{handle: func(request *http.Request, body []byte) (*http.Response, error) {
		return uploader.handle(request, body)
	}}
	store, _ := newStore(t, transport, clock)

	cached := storeVersion("c")
	if _, err := store.EnsureUploaded(context.Background(), cached, storeConnection, storePolicy, nil); err != nil {
		t.Fatal(err)
	}
	expire := func(image llm.RequestImageAttachment) {
		uploader.blockNext(digitOf(image.Attachment.AttachmentID))
		ctx, cancel := context.WithCancelCause(context.Background())
		defer cancel(nil)
		done := make(chan error, 1)
		go func() {
			_, err := store.EnsureUploaded(ctx, image, storeConnection, storePolicy, nil)
			done <- err
		}()
		select {
		case <-uploader.entered:
		case <-time.After(5 * time.Second):
			t.Fatal("upload never started")
		}
		// Wait until the waiter has registered so the abort exercises the
		// ordinary wait path; the pre-registration window is covered by
		// TestWaitForUploadStopsAnUploadWhoseWaiterAbortedBeforeRegistering.
		eventually(t, "the upload waiter to register", func() bool {
			store.mu.Lock()
			defer store.mu.Unlock()
			for _, shared := range store.inflight {
				if shared.waiters > 0 {
					return true
				}
			}
			return false
		})
		reason := timeout.NewTimeoutReason(FilesAPITimeout, 20_000)
		cancel(reason)
		if err := <-done; err != reason {
			t.Fatalf("%v want the timeout reason", err)
		}
		// The aborted upload settles like a rejected fetch: it leaves no
		// in-flight entry behind.
		select {
		case err := <-uploader.aborted:
			if err != reason {
				t.Fatalf("upload abort reason %v want %v", err, reason)
			}
		case <-time.After(5 * time.Second):
			store.mu.Lock()
			detail := ""
			for key, shared := range store.inflight {
				detail += fmt.Sprintf(" key=%x waiters=%d settled=%v ctxErr=%v;", key[:8], shared.waiters, shared.settled, shared.ctx.Err())
			}
			store.mu.Unlock()
			t.Fatalf("the expired upload was not aborted; inflight:%s", detail)
		}
	}
	for _, count := range []int{1, 2, 4, 8} {
		expire(storeVersion("b"))
		uploads := transport.uploads()
		for i := 0; i < count; i++ {
			reference, err := store.EnsureUploaded(context.Background(), cached, storeConnection, storePolicy, nil)
			if err != nil || reference.Uploaded {
				t.Fatalf("cached: %v %+v", err, reference)
			}
			_, err = store.EnsureUploaded(context.Background(), storeVersion("b"), storeConnection, storePolicy, nil)
			wantCode(t, err, "FILES_API_SKIPPED")
			if reason := timeout.TimeoutOf(err, FilesAPITimeout); reason == nil {
				t.Fatalf("%v carries no timeout cause", err)
			}
		}
		if got := transport.uploads(); got != uploads {
			t.Fatalf("uploads %d want %d", got, uploads)
		}
		otherCredential := DeepSeekFileConnection{BaseURL: storeConnection.BaseURL, Headers: map[string]string{"x-api-key": "other"}}
		if _, err := store.EnsureUploaded(context.Background(), storeVersion("b"), otherCredential, storePolicy, nil); err != nil {
			t.Fatal(err)
		}
		otherEndpoint := DeepSeekFileConnection{BaseURL: "https://other.example", Headers: storeConnection.Headers}
		if _, err := store.EnsureUploaded(context.Background(), storeVersion("b"), otherEndpoint, storePolicy, nil); err != nil {
			t.Fatal(err)
		}
	}
	reference, err := store.EnsureUploaded(context.Background(), storeVersion("b"), storeConnection, storePolicy, nil)
	if err != nil || !reference.Uploaded {
		t.Fatalf("%v %+v", err, reference)
	}
	fresh := storeVersion("d")
	expire(fresh)
	_, err = store.EnsureUploaded(context.Background(), fresh, storeConnection, storePolicy, nil)
	wantCode(t, err, "FILES_API_SKIPPED")
	// The failed probe starts while the old interval still exists; another
	// image succeeds before it times out.
	uploader.blockNext("a")
	ctx, cancel := context.WithCancelCause(context.Background())
	defer cancel(nil)
	probe := make(chan error, 1)
	go func() {
		_, err := store.EnsureUploaded(ctx, fresh, storeConnection, storePolicy, nil)
		probe <- err
	}()
	select {
	case <-uploader.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("probe never started")
	}
	other := storeVersion("f")
	if reference, err := store.EnsureUploaded(context.Background(), other, storeConnection, storePolicy, nil); err != nil || !reference.Uploaded {
		t.Fatalf("%v %+v", err, reference)
	}
	reason := timeout.NewTimeoutReason(FilesAPITimeout, 20_000)
	cancel(reason)
	if err := <-probe; err != reason {
		t.Fatalf("%v", err)
	}
	// Two independent requests race for the last skip; the other must upload.
	type outcome struct {
		reference DeepSeekFileReference
		err       error
	}
	results := make(chan outcome, 2)
	for i := 0; i < 2; i++ {
		go func() {
			reference, err := store.EnsureUploaded(context.Background(), fresh, storeConnection, storePolicy, nil)
			results <- outcome{reference, err}
		}()
	}
	skipped, uploaded := 0, 0
	for i := 0; i < 2; i++ {
		result := <-results
		if result.err != nil {
			if codeOf(result.err) == "FILES_API_SKIPPED" {
				skipped++
			} else {
				t.Fatalf("%v", result.err)
			}
			continue
		}
		if !result.reference.Uploaded {
			t.Fatalf("%+v", result.reference)
		}
		uploaded++
	}
	if skipped != 1 || uploaded != 1 {
		t.Fatalf("skipped=%d uploaded=%d", skipped, uploaded)
	}
}

func TestRetriesTheNextUploadAfterAnHTTPFailure(t *testing.T) {
	for _, c := range []struct {
		status int
		body   string
		code   string
	}{{503, "{}", "SERVER"}, {200, "{}", "INVALID_RESPONSE"}} {
		clock, _ := fixedClock()
		ids := uploadIDs{}
		attempt := 0
		transport := &scriptedTransport{handle: func(_ *http.Request, body []byte) (*http.Response, error) {
			attempt++
			if attempt == 1 {
				return jsonResponse(c.status, c.body), nil
			}
			return uploadOK(ids.next(), 3, clock()), nil
		}}
		store, _ := newStore(t, transport, clock)
		_, err := store.EnsureUploaded(context.Background(), storeVersion("b"), storeConnection, storePolicy, nil)
		wantCode(t, err, c.code)
		reference, err := store.EnsureUploaded(context.Background(), storeVersion("b"), storeConnection, storePolicy, nil)
		if err != nil || !reference.Uploaded {
			t.Fatalf("%v %+v", err, reference)
		}
		if got := transport.uploads(); got != 2 {
			t.Fatalf("uploads %d want 2", got)
		}
	}
}

func TestDoesNotCountAFilesDeadlineReachedBeforeTheUploadStarts(t *testing.T) {
	clock, _ := fixedClock()
	ids := uploadIDs{}
	transport := &scriptedTransport{handle: func(_ *http.Request, _ []byte) (*http.Response, error) {
		return uploadOK(ids.next(), 3, clock()), nil
	}}
	store, _ := newStore(t, transport, clock)
	ctx, cancel := context.WithCancelCause(context.Background())
	reason := timeout.NewTimeoutReason(FilesAPITimeout, 20_000)
	cancel(reason)
	if _, err := store.EnsureUploaded(ctx, storeVersion("b"), storeConnection, storePolicy, nil); err != reason {
		t.Fatalf("%v", err)
	}
	reference, err := store.EnsureUploaded(context.Background(), storeVersion("b"), storeConnection, storePolicy, nil)
	if err != nil || !reference.Uploaded {
		t.Fatalf("%v %+v", err, reference)
	}
	if ids.issued() != 1 {
		t.Fatalf("uploads %d want 1", ids.issued())
	}
}

func TestCountsOverlappingTimeoutsOnceAndKeepsAbandonedResponseFromClearingBackoff(t *testing.T) {
	clock, _ := fixedClock()
	ids := uploadIDs{}
	entered := make(chan string, 4)
	proceed := make(chan struct{})
	transport := &scriptedTransport{handle: func(request *http.Request, body []byte) (*http.Response, error) {
		entered <- uploadedDigit(body)
		<-proceed
		return uploadOK(ids.next(), 3, clock()), nil
	}}
	store, index := newStore(t, transport, clock)
	type stalled struct {
		ctx    context.Context
		cancel context.CancelCauseFunc
		err    chan error
	}
	start := func(digit string) stalled {
		ctx, cancel := context.WithCancelCause(context.Background())
		done := make(chan error, 1)
		go func() {
			_, err := store.EnsureUploaded(ctx, storeVersion(digit), storeConnection, storePolicy, nil)
			done <- err
		}()
		return stalled{ctx, cancel, done}
	}
	first := start("c")
	second := start("d")
	for i := 0; i < 2; i++ {
		select {
		case <-entered:
		case <-time.After(5 * time.Second):
			t.Fatal("upload never started")
		}
	}
	for _, upload := range []stalled{first, second} {
		reason := timeout.NewTimeoutReason(FilesAPITimeout, 20_000)
		upload.cancel(reason)
		if err := <-upload.err; err != reason {
			t.Fatalf("%v", err)
		}
	}
	// Deliver both abandoned responses; the durable commits must still land.
	close(proceed)
	eventually(t, "both abandoned uploads to commit", func() bool {
		scope := fileScope(storeConnection)
		a, err := index.Get(nil, scope, storeVersion("c").VariantID, storeNow, 0)
		if err != nil || a == nil {
			return false
		}
		b, err := index.Get(nil, scope, storeVersion("d").VariantID, storeNow, 0)
		return err == nil && b != nil
	})
	_, err := store.EnsureUploaded(context.Background(), storeVersion("b"), storeConnection, storePolicy, nil)
	wantCode(t, err, "FILES_API_SKIPPED")
	reference, err := store.EnsureUploaded(context.Background(), storeVersion("b"), storeConnection, storePolicy, nil)
	if err != nil || !reference.Uploaded {
		t.Fatalf("%v %+v", err, reference)
	}
}

func TestIsolatesCredentialValuesAndHeaderKindsWhileReusingReorderedHeaders(t *testing.T) {
	clock, _ := fixedClock()
	ids := uploadIDs{}
	transport := &scriptedTransport{handle: func(_ *http.Request, _ []byte) (*http.Response, error) {
		return uploadOK(ids.next(), 3, clock()), nil
	}}
	store, _ := newStore(t, transport, clock)
	first, err := store.EnsureUploaded(context.Background(), storeVersion("b"), storeConnection, storePolicy, nil)
	if err != nil {
		t.Fatal(err)
	}
	account, err := store.EnsureUploaded(context.Background(), storeVersion("b"),
		DeepSeekFileConnection{BaseURL: storeConnection.BaseURL, Headers: map[string]string{"x-dsh-auth-token": "key"}}, storePolicy, nil)
	if err != nil {
		t.Fatal(err)
	}
	replacement, err := store.EnsureUploaded(context.Background(), storeVersion("b"),
		DeepSeekFileConnection{BaseURL: storeConnection.BaseURL, Headers: map[string]string{"x-api-key": "new-key"}}, storePolicy, nil)
	if err != nil {
		t.Fatal(err)
	}
	scopes := map[DeepSeekFileScope]bool{first.Record.Scope: true, account.Record.Scope: true, replacement.Record.Scope: true}
	if len(scopes) != 3 {
		t.Fatalf("%v", scopes)
	}
	combined, err := store.EnsureUploaded(context.Background(), storeVersion("b"),
		DeepSeekFileConnection{BaseURL: storeConnection.BaseURL, Headers: map[string]string{"a": "one", "b": "two"}}, storePolicy, nil)
	if err != nil {
		t.Fatal(err)
	}
	reordered, err := store.EnsureUploaded(context.Background(), storeVersion("b"),
		DeepSeekFileConnection{BaseURL: storeConnection.BaseURL, Headers: map[string]string{"b": "two", "a": "one"}}, storePolicy, nil)
	if err != nil {
		t.Fatal(err)
	}
	if reordered.Record != combined.Record {
		t.Fatalf("%+v vs %+v", reordered.Record, combined.Record)
	}
	if ids.issued() != 4 {
		t.Fatalf("uploads %d want 4", ids.issued())
	}
}

func TestReusesEquivalentAPIRootsAndIsolatesOtherEndpoints(t *testing.T) {
	clock, setClock := fixedClock()
	ids := uploadIDs{}
	transport := &scriptedTransport{handle: func(_ *http.Request, _ []byte) (*http.Response, error) {
		return uploadOK(ids.next(), 3, clock()), nil
	}}
	store, index := newStore(t, transport, clock)
	alternate := DeepSeekFileConnection{BaseURL: "https://other.example", Headers: storeConnection.Headers}
	other, err := store.EnsureUploaded(context.Background(), storeVersion("b"), alternate, storePolicy, nil)
	if err != nil {
		t.Fatal(err)
	}
	first, err := store.EnsureUploaded(context.Background(), storeVersion("b"), storeConnection, storePolicy, nil)
	if err != nil {
		t.Fatal(err)
	}
	if want := DeepSeekFileScopeOf("https://api.deepseek.com/v1", SerializeAuthHeaders(storeConnection.Headers)); first.Record.Scope != want {
		t.Fatalf("%s want %s", first.Record.Scope, want)
	}
	if first.Record.Scope == other.Record.Scope {
		t.Fatal("endpoints share a scope")
	}
	trailing, err := store.EnsureUploaded(context.Background(), storeVersion("b"),
		DeepSeekFileConnection{BaseURL: "https://api.deepseek.com/v1/", Headers: storeConnection.Headers}, storePolicy, nil)
	if err != nil || trailing.Record != first.Record {
		t.Fatalf("%v %+v", err, trailing)
	}
	reopened := NewDeepSeekFileStore(FileStoreOptions{Index: index, Now: clock, HTTPClient: transport})
	reused, err := reopened.EnsureUploaded(context.Background(), storeVersion("b"), storeConnection, storePolicy, nil)
	if err != nil || reused.Record != first.Record || reused.Uploaded {
		t.Fatalf("%v %+v", err, reused)
	}
	if err := reopened.Invalidate([]FileGeneration{{VariantID: storeVersion("b").VariantID, FileID: other.Record.FileID}}, storeConnection); err != nil {
		t.Fatal(err)
	}
	unchanged, err := reopened.EnsureUploaded(context.Background(), storeVersion("b"), storeConnection, storePolicy, nil)
	if err != nil || unchanged.Record != first.Record {
		t.Fatalf("%v %+v", err, unchanged)
	}
	if ids.issued() != 2 {
		t.Fatalf("uploads %d want 2", ids.issued())
	}
	if err := reopened.Invalidate([]FileGeneration{{VariantID: storeVersion("b").VariantID, FileID: first.Record.FileID}}, storeConnection); err != nil {
		t.Fatal(err)
	}
	replacement, err := reopened.EnsureUploaded(context.Background(), storeVersion("b"), storeConnection, storePolicy, nil)
	if err != nil {
		t.Fatal(err)
	}
	if replacement.Record.FileID == first.Record.FileID {
		t.Fatal("invalidated mapping was reused")
	}
	if reference, err := reopened.EnsureUploaded(context.Background(), storeVersion("b"), alternate, storePolicy, nil); err != nil || reference.Record != other.Record {
		t.Fatalf("%v %+v", err, reference)
	}
	if ids.issued() != 3 {
		t.Fatalf("uploads %d want 3", ids.issued())
	}
	refreshed_at := replacement.Record.ExpiresAt - storePolicy.RefreshMarginSeconds*1_000
	setClock(refreshed_at)
	refreshed, err := reopened.EnsureUploaded(context.Background(), storeVersion("b"), storeConnection, storePolicy, nil)
	if err != nil {
		t.Fatal(err)
	}
	if refreshed.Record.FileID == replacement.Record.FileID {
		t.Fatal("expired mapping was reused")
	}
	if want := refreshed_at + storePolicy.ExpiresAfterSeconds*1_000; refreshed.Record.ExpiresAt != want {
		t.Fatalf("expiresAt %v want %v", refreshed.Record.ExpiresAt, want)
	}
	if ids.issued() != 4 {
		t.Fatalf("uploads %d want 4", ids.issued())
	}
}

func TestBoundsUploadAttempts(t *testing.T) {
	for _, c := range []struct {
		failures []int
		retries  int
		uploads  int
		succeeds bool
	}{
		{[]int{429, 429}, 2, 3, true},
		{[]int{429, 429, 429}, 2, 3, false},
		{[]int{429}, 0, 1, false},
		{[]int{503}, 2, 1, false},
	} {
		clock, _ := fixedClock()
		ids := uploadIDs{}
		remaining := append([]int{}, c.failures...)
		var mu sync.Mutex
		transport := &scriptedTransport{handle: func(_ *http.Request, _ []byte) (*http.Response, error) {
			mu.Lock()
			status := 0
			if len(remaining) > 0 {
				status = remaining[0]
				remaining = remaining[1:]
			}
			mu.Unlock()
			if status != 0 {
				return jsonResponse(status, "busy"), nil
			}
			return uploadOK(ids.next(), 3, clock()), nil
		}}
		store, _ := newStore(t, transport, clock)
		policy := storePolicy
		policy.UploadMaxRetries, policy.UploadRetryDelayMs = c.retries, 1
		reference, err := store.EnsureUploaded(context.Background(), storeVersion("b"), storeConnection, policy, nil)
		if c.succeeds {
			if err != nil || !reference.Uploaded {
				t.Fatalf("%v %+v", err, reference)
			}
		} else {
			failure := llmFailure(t, err)
			if failure.Status == nil || *failure.Status != c.failures[len(c.failures)-1] {
				t.Fatalf("%+v want status %d", failure, c.failures[len(c.failures)-1])
			}
		}
		if got := transport.uploads(); got != c.uploads {
			t.Fatalf("%v: uploads %d want %d", c.failures, got, c.uploads)
		}
	}
}

func TestSharesTheRetryBudgetAcrossQuotaErrors(t *testing.T) {
	for _, c := range []struct {
		messages []string
		retries  int
		attempts int
		cleanups int
	}{
		{[]string{"quota"}, 0, 1, 0},
		{[]string{"quota", "quota"}, 2, 2, 1},
		{[]string{"limit", "quota", "limit"}, 2, 3, 1},
	} {
		clock, _ := fixedClock()
		remaining := append([]string{}, c.messages...)
		lists, deletes := 0, 0
		var mu sync.Mutex
		transport := &scriptedTransport{handle: func(request *http.Request, _ []byte) (*http.Response, error) {
			mu.Lock()
			defer mu.Unlock()
			if request.Method == http.MethodPost {
				message := "busy"
				if len(remaining) > 0 {
					message = remaining[0]
					remaining = remaining[1:]
				}
				return jsonResponse(429, `{"error":{"message":"`+message+`"}}`), nil
			}
			if request.Method == http.MethodDelete {
				deletes++
				return deletedResponse(request.URL.Path[strings.LastIndex(request.URL.Path, "/")+1:]), nil
			}
			lists++
			return responseJSONBody(map[string]any{"data": []any{storedFile("owned-old", storeNow, "dsh-owned.png")}, "has_more": false}), nil
		}}
		store, _ := newStore(t, transport, clock)
		policy := storePolicy
		policy.UploadMaxRetries, policy.UploadRetryDelayMs = c.retries, 1
		_, err := store.EnsureUploaded(context.Background(), storeVersion("b"), storeConnection, policy, nil)
		wantCode(t, err, "RATE_LIMIT")
		if got := transport.uploads(); got != c.attempts {
			t.Fatalf("%v: attempts %d want %d", c.messages, got, c.attempts)
		}
		if lists != c.cleanups {
			t.Fatalf("%v: lists %d want %d", c.messages, lists, c.cleanups)
		}
		if deletes != 0 && c.cleanups == 0 {
			t.Fatalf("unexpected deletes %d", deletes)
		}
	}
}

func TestCancelsAServerRequestedRetryDelayWithoutSendingTheUploadAgain(t *testing.T) {
	clock, _ := fixedClock()
	transport := &scriptedTransport{handle: func(_ *http.Request, _ []byte) (*http.Response, error) {
		response := jsonResponse(429, "busy")
		response.Header.Set("retry-after", "30")
		return response, nil
	}}
	store, _ := newStore(t, transport, clock)
	ctx, cancel := context.WithCancelCause(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := store.EnsureUploaded(ctx, storeVersion("b"), storeConnection, storePolicy, nil)
		done <- err
	}()
	eventually(t, "the upload attempt", func() bool { return transport.uploads() == 1 })
	cancelled := errors.New("caller cancelled")
	cancel(cancelled)
	if err := <-done; err != cancelled {
		t.Fatalf("%v", err)
	}
	if got := transport.uploads(); got != 1 {
		t.Fatalf("uploads %d want 1", got)
	}
}

func TestFallsBackImmediatelyWhenRetryAfterExceedsTheRemainingDeadline(t *testing.T) {
	now := float64(storeNow)
	clock := func() float64 { return now }
	transport := &scriptedTransport{handle: func(_ *http.Request, _ []byte) (*http.Response, error) {
		now += 45_000
		response := jsonResponse(429, "busy")
		response.Header.Set("retry-after", "20")
		return response, nil
	}}
	store, _ := newStore(t, transport, clock)
	_, err := store.EnsureUploaded(context.Background(), storeVersion("b"), storeConnection, storePolicy, nil)
	failure := llmFailure(t, err)
	if failure.ProviderRetryAfterMs == nil || *failure.ProviderRetryAfterMs != 20_000 {
		t.Fatalf("%+v", failure)
	}
	if got := transport.uploads(); got != 1 {
		t.Fatalf("uploads %d want 1", got)
	}
}

// filesState is the scripted provider Files namespace used by the quota
// recovery cases.
type filesState struct {
	mu      sync.Mutex
	stored  map[string]any
	deleted []string
	lists   int
	posts   int
	quota   bool
	want    int
	full    chan struct{}
	once    sync.Once
	onList  func()
	trace   []string
}

func (f *filesState) handle(request *http.Request, _ []byte) (*http.Response, error) {
	switch request.Method {
	case http.MethodPost:
		f.mu.Lock()
		f.posts++
		ordinal := f.posts
		// The first `want` uploads are the concurrent wave: each waits until
		// all of them started, then the provider reports the quota.
		wait := f.quota && ordinal <= f.want && len(f.stored) == f.want
		if wait && ordinal == f.want {
			f.once.Do(func() { close(f.full) })
		}
		f.trace = append(f.trace, fmt.Sprintf("%d:wait=%v:stored=%d", ordinal, wait, len(f.stored)))
		var accepted any
		if !wait {
			id := fmt.Sprintf("new-%d", ordinal)
			f.stored[id] = storedFile(id, storeNow, "dsh-new.png")
			accepted = f.stored[id]
		}
		f.mu.Unlock()
		if wait {
			<-f.full
			return jsonResponse(429, `{"error":{"message":"stored files quota"}}`), nil
		}
		return responseJSONBody(accepted), nil
	case http.MethodDelete:
		id := request.URL.Path[strings.LastIndex(request.URL.Path, "/")+1:]
		f.mu.Lock()
		_, present := f.stored[id]
		delete(f.stored, id)
		if present {
			f.deleted = append(f.deleted, id)
		}
		f.mu.Unlock()
		if !present {
			return jsonResponse(404, `{}`), nil
		}
		return deletedResponse(id), nil
	default:
		if f.onList != nil {
			f.onList()
		}
		f.mu.Lock()
		data := make([]any, 0, len(f.stored))
		for _, value := range f.stored {
			data = append(data, value)
		}
		f.lists++
		f.mu.Unlock()
		return responseJSONBody(map[string]any{"data": data, "has_more": false}), nil
	}
}

// TestReservesDistinctFileSlotsAcrossConcurrentQuotaFailures is the
// concurrency-visible half of the spec case: three uploads meet the provider
// quota together and each retry succeeds after the owned files are reclaimed.
//
// The spec also runs it with a cleanup batch of 3. Whether three concurrent
// failures actually overlap inside one reservation is up to the scheduler (DSH
// relies on microtask ordering), and a serialized failure legitimately finds no
// owned file left to reclaim; the batch-3 slot arithmetic is therefore asserted
// deterministically by TestSharesOneCleanupAcrossOverlappingQuotaFailures.
func TestReservesDistinctFileSlotsAcrossConcurrentQuotaFailures(t *testing.T) {
	for _, batch := range []int{1} {
		clock, _ := fixedClock()
		state := &filesState{stored: map[string]any{}, quota: true, want: 3, full: make(chan struct{})}
		for _, id := range []string{"old-1", "old-2", "old-3"} {
			state.stored[id] = storedFile(id, storeNow-1_000, "dsh-owned.png")
		}
		transport := &scriptedTransport{handle: func(request *http.Request, body []byte) (*http.Response, error) {
			if !strings.Contains(request.URL.Path, "/files") {
				return successResponse(), nil
			}
			return state.handle(request, body)
		}}
		store, _ := newStore(t, transport, clock)
		h := newFilesHarness(t, harnessOptions{
			config: Options{"fileQuotaCleanupBatch": batch},
			store:  func(*filesHarness) *DeepSeekFileStore { return store },
			attachments: &projectedAttachments{read: func(_ context.Context, ref llm.ImageAttachmentRef, _ llm.ImageRequestTarget) (llm.RequestImageAttachment, error) {
				return storeVersion(digitOf(ref.AttachmentID)), nil
			}},
		})
		refs := []llm.ImageAttachmentRef{storeRef("c"), storeRef("d"), storeRef("e")}
		options := h.options("deepseek-flash", []llm.Message{llm.CreateUserMessage(
			[]llm.ContentBlock{llm.ImageBlock(refs[0]), llm.ImageBlock(refs[1]), llm.ImageBlock(refs[2])},
			llm.MessageSource{Kind: llm.SourceUser})})
		if _, err := collect(h.adapter.Stream(options)); err != nil {
			t.Fatal(err)
		}
		state.mu.Lock()
		postAttempts := state.posts
		deleted := sortedIDs(append([]string{}, state.deleted...))
		state.mu.Unlock()
		body := h.harnessBody()
		if postAttempts != 6 {
			state.mu.Lock()
			trace := append([]string{}, state.trace...)
			state.mu.Unlock()
			t.Fatalf("batch %d: upload attempts %d want 6 (%v)", batch, postAttempts, trace)
		}
		for _, id := range []string{"old-1", "old-2", "old-3"} {
			if !strings.Contains(strings.Join(deleted, ","), id) {
				t.Fatalf("batch %d: owned file %s not reclaimed (%v)", batch, id, deleted)
			}
		}
		if got := h.transport.count(http.MethodPost, "messages"); got != 1 {
			t.Fatalf("batch %d: messages %d", batch, got)
		}
		// Every image ends up with its own Files id; a cleanup that runs after a
		// retry commits may reclaim that retry's upload too (DSH has the same
		// hazard when the failures do not overlap), so only the references are
		// asserted here and the slot arithmetic above.
		wireIDs := fileIDOrder(body)
		if len(wireIDs) != 3 || wireIDs[0] == wireIDs[1] || wireIDs[1] == wireIDs[2] || wireIDs[0] == wireIDs[2] {
			t.Fatalf("batch %d: wire ids %v", batch, wireIDs)
		}
		if strings.Contains(string(body), `"base64"`) {
			t.Fatalf("batch %d: inline bytes", batch)
		}
	}
}

// TestSharesOneCleanupAcrossOverlappingQuotaFailures is the arithmetic half of
// the spec case: overlapping quota failures claim distinct deleted slots, and
// only a batch that runs out lists again.
func TestSharesOneCleanupAcrossOverlappingQuotaFailures(t *testing.T) {
	for _, batch := range []int{1, 3} {
		clock, _ := fixedClock()
		state := &filesState{stored: map[string]any{}, want: 3, full: make(chan struct{})}
		for _, id := range []string{"old-1", "old-2", "old-3"} {
			state.stored[id] = storedFile(id, storeNow-1_000, "dsh-owned.png")
		}
		release := make(chan struct{})
		state.onList = func() {
			// Hold the first cleanup until every overlapping failure has
			// queued behind it (DSH's microtask scheduling).
			if state.lists == 0 {
				<-release
			}
		}
		transport := &scriptedTransport{handle: func(request *http.Request, body []byte) (*http.Response, error) {
			return state.handle(request, body)
		}}
		store, _ := newStore(t, transport, clock)
		started := sync.WaitGroup{}
		started.Add(3)
		results := make(chan bool, 3)
		for i := 0; i < 3; i++ {
			go func() {
				started.Done()
				started.Wait()
				reserved, err := store.reserveQuotaSlot(context.Background(), fileScope(storeConnection), storeConnection, batch)
				if err != nil {
					t.Errorf("%v", err)
				}
				results <- reserved
			}()
		}
		started.Wait()
		time.Sleep(50 * time.Millisecond)
		close(release)
		for i := 0; i < 3; i++ {
			if !<-results {
				t.Fatal("a slot reservation was refused")
			}
		}
		state.mu.Lock()
		lists, deleted := state.lists, len(state.deleted)
		state.mu.Unlock()
		if lists != 3/batch {
			t.Fatalf("batch %d: lists %d want %d", batch, lists, 3/batch)
		}
		if deleted != 3 {
			t.Fatalf("batch %d: deleted %d want 3", batch, deleted)
		}
	}
}

func storedFileIDs(stored map[string]any) []string {
	out := []string{}
	for id := range stored {
		out = append(out, id)
	}
	sortStrings(out)
	return out
}

func sortStrings(values []string) {
	for i := 1; i < len(values); i++ {
		for j := i; j > 0 && values[j] < values[j-1]; j-- {
			values[j], values[j-1] = values[j-1], values[j]
		}
	}
}

func TestReclaimsTheOldestOwnedFileAcrossDescendingPages(t *testing.T) {
	clock, _ := fixedClock()
	deleted := []string{}
	cursors := []string{}
	uploads := 0
	transport := &scriptedTransport{handle: func(request *http.Request, body []byte) (*http.Response, error) {
		if request.Method == http.MethodPost {
			uploads++
			if uploads == 1 {
				return jsonResponse(429, `{"error":{"type":"quota","message":"storage quota"}}`), nil
			}
			return uploadOK("file-uploaded", 3, clock()), nil
		}
		if request.Method == http.MethodDelete {
			id := request.URL.Path[strings.LastIndex(request.URL.Path, "/")+1:]
			deleted = append(deleted, id)
			return deletedResponse(id), nil
		}
		query := request.URL.Query()
		if query.Has("order") || query.Has("purpose") {
			t.Fatalf("unexpected list query %s", request.URL.RawQuery)
		}
		cursor := query.Get("after_id")
		cursors = append(cursors, cursor)
		if cursor == "" {
			return responseJSONBody(map[string]any{"data": []any{
				storedFile("newest", storeNow-1_000, "dsh-owned.png"),
				storedFile("middle", storeNow-2_000, "dsh-owned.png"),
			}, "last_id": "middle", "has_more": true}), nil
		}
		return responseJSONBody(map[string]any{"data": []any{
			storedFile("oldest-owned", storeNow-3_000, "dsh-owned.png"),
			storedFile("foreign", storeNow-4_000, "user-file.png"),
		}, "has_more": false}), nil
	}}
	store, _ := newStore(t, transport, clock)
	policy := storePolicy
	policy.QuotaCleanupBatch = 1
	reference, err := store.EnsureUploaded(context.Background(), storeVersion("b"), storeConnection, policy, nil)
	if err != nil || reference.Record.FileID != "file-uploaded" {
		t.Fatalf("%v %+v", err, reference)
	}
	if strings.Join(cursors, ",") != ",middle" {
		t.Fatalf("cursors %v", cursors)
	}
	if strings.Join(deleted, ",") != "oldest-owned" {
		t.Fatalf("deleted %v", deleted)
	}
	if uploads != 2 {
		t.Fatalf("uploads %d", uploads)
	}
}

func TestSingleflightsTheFirstUploadAndReusesTheDurableMapping(t *testing.T) {
	clock, _ := fixedClock()
	ids := uploadIDs{}
	transport := &scriptedTransport{handle: func(_ *http.Request, _ []byte) (*http.Response, error) {
		return uploadOK(ids.next(), 3, clock()), nil
	}}
	store, index := newStore(t, transport, clock)
	type outcome struct {
		reference DeepSeekFileReference
		err       error
	}
	results := make(chan outcome, 2)
	for i := 0; i < 2; i++ {
		go func() {
			reference, err := store.EnsureUploaded(context.Background(), storeVersion("b"), storeConnection, storePolicy, nil)
			results <- outcome{reference, err}
		}()
	}
	for i := 0; i < 2; i++ {
		result := <-results
		if result.err != nil || result.reference.Record.FileID != "file-api-1" {
			t.Fatalf("%v %+v", result.err, result.reference)
		}
	}
	if ids.issued() != 1 {
		t.Fatalf("uploads %d want 1", ids.issued())
	}
	resumed := NewDeepSeekFileStore(FileStoreOptions{Index: index, Now: clock, HTTPClient: transport})
	reference, err := resumed.EnsureUploaded(context.Background(), storeVersion("b"), storeConnection, storePolicy, nil)
	if err != nil || reference.Record.FileID != "file-api-1" || reference.Uploaded {
		t.Fatalf("%v %+v", err, reference)
	}
	if ids.issued() != 1 {
		t.Fatalf("uploads %d want 1", ids.issued())
	}
}

func TestKeepsASharedUploadAliveAfterOneWaiterExits(t *testing.T) {
	for _, timeoutWaiter := range []bool{false, true} {
		clock, _ := fixedClock()
		entered := make(chan struct{}, 1)
		complete := make(chan *http.Response, 1)
		var mu sync.Mutex
		var uploadCtx context.Context
		transport := &scriptedTransport{handle: func(request *http.Request, _ []byte) (*http.Response, error) {
			mu.Lock()
			uploadCtx = request.Context()
			mu.Unlock()
			select {
			case entered <- struct{}{}:
			default:
			}
			response := <-complete
			return response, nil
		}}
		store, _ := newStore(t, transport, clock)
		ctx, cancel := context.WithCancelCause(context.Background())
		cancelled := make(chan error, 1)
		completed := make(chan outcome, 1)
		go func() {
			_, err := store.EnsureUploaded(ctx, storeVersion("b"), storeConnection, storePolicy, nil)
			cancelled <- err
		}()
		go func() {
			reference, err := store.EnsureUploaded(context.Background(), storeVersion("b"), storeConnection, storePolicy, nil)
			completed <- outcome{reference, err}
		}()
		<-entered
		if got := transport.uploads(); got != 1 {
			t.Fatalf("uploads %d want 1", got)
		}
		// Both waiters must be registered before one aborts, so the abort
		// exercises the shared-upload path rather than the pre-registration one.
		eventually(t, "both upload waiters to register", func() bool {
			store.mu.Lock()
			defer store.mu.Unlock()
			for _, shared := range store.inflight {
				return shared.waiters == 2
			}
			return false
		})
		var reason error = errors.New("cancel one upload waiter")
		if timeoutWaiter {
			reason = timeout.NewTimeoutReason(FilesAPITimeout, 20_000)
		}
		cancel(reason)
		if err := <-cancelled; err != reason {
			t.Fatalf("%v", err)
		}
		mu.Lock()
		aborted := uploadCtx.Err() != nil
		mu.Unlock()
		if aborted {
			t.Fatal("the shared upload was aborted")
		}
		if timeoutWaiter {
			_, err := store.EnsureUploaded(context.Background(), storeVersion("b"), storeConnection, storePolicy, nil)
			wantCode(t, err, "FILES_API_SKIPPED")
		}
		complete <- uploadOK("file-api-shared", 3, clock())
		result := <-completed
		if result.err != nil || result.reference.Record.FileID != "file-api-shared" {
			t.Fatalf("%v %+v", result.err, result.reference)
		}
	}
}

// TestWaitForUploadStopsAnUploadWhoseWaiterAbortedBeforeRegistering covers the
// Go-only window between starting the shared upload and registering its waiter:
// the upload must not be left running with no waiter.
func TestWaitForUploadStopsAnUploadWhoseWaiterAbortedBeforeRegistering(t *testing.T) {
	clock, _ := fixedClock()
	transport := &scriptedTransport{handle: func(*http.Request, []byte) (*http.Response, error) {
		t.Fatal("unexpected Files API request")
		return nil, nil
	}}
	store, _ := newStore(t, transport, clock)
	uploadCtx, cancelUpload := context.WithCancelCause(context.Background())
	shared := &sharedUpload{ctx: uploadCtx, cancel: cancelUpload, done: make(chan struct{})}
	store.inflight["key"] = shared
	ctx, cancel := context.WithCancelCause(context.Background())
	defer cancel(nil)
	reason := timeout.NewTimeoutReason(FilesAPITimeout, 20_000)
	cancel(reason)
	if _, err := store.waitForUpload(shared, ctx); err != reason {
		t.Fatalf("%v", err)
	}
	if cause := context.Cause(uploadCtx); cause != reason {
		t.Fatalf("the shared upload was not stopped: %v", cause)
	}
}

func TestAbortsTheSharedUploadAfterItsOnlyWaiterCancels(t *testing.T) {
	clock, _ := fixedClock()
	entered := make(chan struct{}, 1)
	aborted := make(chan error, 1)
	transport := &scriptedTransport{handle: func(request *http.Request, _ []byte) (*http.Response, error) {
		select {
		case entered <- struct{}{}:
		default:
		}
		<-request.Context().Done()
		aborted <- context.Cause(request.Context())
		return nil, request.Context().Err()
	}}
	store, _ := newStore(t, transport, clock)
	ctx, cancel := context.WithCancelCause(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := store.EnsureUploaded(ctx, storeVersion("b"), storeConnection, storePolicy, nil)
		done <- err
	}()
	<-entered
	reason := errors.New("cancel only upload waiter")
	cancel(reason)
	if err := <-done; err != reason {
		t.Fatalf("%v", err)
	}
	select {
	case got := <-aborted:
		if got != reason {
			t.Fatalf("%v", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the shared upload was not aborted")
	}
}

func TestStartsAFreshUploadWhileTheCancelledTransportSettles(t *testing.T) {
	clock, _ := fixedClock()
	entered := make(chan struct{}, 1)
	widthFirst := make(chan struct{})
	requests := 0
	transport := &scriptedTransport{handle: func(_ *http.Request, _ []byte) (*http.Response, error) {
		requests++
		if requests == 1 {
			select {
			case entered <- struct{}{}:
			default:
			}
			<-widthFirst
			return nil, errors.New("cancelled transport closed")
		}
		return uploadOK("file-api-retry", 3, clock()), nil
	}}
	store, _ := newStore(t, transport, clock)
	ctx, cancel := context.WithCancelCause(context.Background())
	first := make(chan error, 1)
	go func() {
		_, err := store.EnsureUploaded(ctx, storeVersion("b"), storeConnection, storePolicy, nil)
		first <- err
	}()
	<-entered
	cancel(errors.New("cancel first"))
	if err := <-first; err == nil || err.Error() != "cancel first" {
		t.Fatalf("%v", err)
	}
	// The cancelled transport is still blocked; a new request starts its own
	// upload instead of joining the abandoned one.
	second := make(chan outcome, 1)
	go func() {
		reference, err := store.EnsureUploaded(context.Background(), storeVersion("b"), storeConnection, storePolicy, nil)
		second <- outcome{reference, err}
	}()
	result := <-second
	if result.err != nil || result.reference.Record.FileID != "file-api-retry" {
		t.Fatalf("%v %+v", result.err, result.reference)
	}
	if requests != 2 {
		t.Fatalf("requests %d want 2", requests)
	}
	close(widthFirst)
}

func TestRejectsARequestVersionAboveThePerImageLimit(t *testing.T) {
	clock, _ := fixedClock()
	transport := &scriptedTransport{handle: func(*http.Request, []byte) (*http.Response, error) {
		t.Fatal("unexpected Files API request")
		return nil, nil
	}}
	store, _ := newStore(t, transport, clock)
	oversized := storeVersion("b")
	oversized.Bytes = MaxImageBytes + 1
	_, err := store.EnsureUploaded(context.Background(), oversized, storeConnection, storePolicy, nil)
	wantCode(t, err, "INVALID_REQUEST")
	if err.Error() != "DeepSeek image exceeds the 32 MiB per-image limit." {
		t.Fatalf("%v", err)
	}
}

func TestDoesNotPersistAnUploadWhoseResponseIsMissing(t *testing.T) {
	clock, _ := fixedClock()
	ids := uploadIDs{}
	first := true
	transport := &scriptedTransport{handle: func(_ *http.Request, _ []byte) (*http.Response, error) {
		if first {
			first = false
			return &http.Response{StatusCode: 204, Body: io.NopCloser(strings.NewReader("")),
				Header: http.Header{"Content-Type": {"application/json"}}}, nil
		}
		return uploadOK(ids.next(), 3, clock()), nil
	}}
	store, _ := newStore(t, transport, clock)
	if _, err := store.EnsureUploaded(context.Background(), storeVersion("b"), storeConnection, storePolicy, nil); err == nil {
		t.Fatal("want a failure")
	}
	reference, err := store.EnsureUploaded(context.Background(), storeVersion("b"), storeConnection, storePolicy, nil)
	if err != nil || !reference.Uploaded || reference.Record.FileID != "file-api-1" {
		t.Fatalf("%v %+v", err, reference)
	}
}

func TestRejectsAnUploadResponseWhoseByteCountDiffers(t *testing.T) {
	clock, _ := fixedClock()
	transport := &scriptedTransport{handle: func(_ *http.Request, _ []byte) (*http.Response, error) {
		return uploadOK("file-api-wrong-size", 2, clock()), nil
	}}
	store, _ := newStore(t, transport, clock)
	_, err := store.EnsureUploaded(context.Background(), storeVersion("b"), storeConnection, storePolicy, nil)
	wantCode(t, err, "INVALID_RESPONSE")
}

func TestUsesTheMediaTypeFilenameExtension(t *testing.T) {
	for _, c := range []struct {
		mediaType llm.ImageMediaType
		extension string
	}{{llm.ImageJPEG, ".jpeg"}, {llm.ImageWebP, ".webp"}, {llm.ImageGIF, ".gif"}} {
		clock, _ := fixedClock()
		var filename string
		transport := &scriptedTransport{handle: func(_ *http.Request, body []byte) (*http.Response, error) {
			if match := uploadedFilenamePattern.FindSubmatch(body); match != nil {
				filename = string(match[1])
			}
			return uploadOK("file-api-1", 3, clock()), nil
		}}
		store, _ := newStore(t, transport, clock)
		version := storeVersion("b")
		version.MediaType = c.mediaType
		if _, err := store.EnsureUploaded(context.Background(), version, storeConnection, storePolicy, nil); err != nil {
			t.Fatal(err)
		}
		if !strings.HasSuffix(filename, c.extension) {
			t.Fatalf("%s: %q", c.mediaType, filename)
		}
	}
}

func TestReusesTheLocalExpiryAboveTheRefreshMargin(t *testing.T) {
	clock, setClock := fixedClock()
	ids := uploadIDs{}
	transport := &scriptedTransport{handle: func(_ *http.Request, _ []byte) (*http.Response, error) {
		return uploadOK(ids.next(), 3, clock()), nil
	}}
	store, _ := newStore(t, transport, clock)
	reference, err := store.EnsureUploaded(context.Background(), storeVersion("b"), storeConnection, storePolicy, nil)
	if err != nil || reference.Record.FileID != "file-api-1" || !reference.Uploaded {
		t.Fatalf("%v %+v", err, reference)
	}
	setClock(storeNow + (storePolicy.ExpiresAfterSeconds-storePolicy.RefreshMarginSeconds)*1_000 - 1)
	reference, err = store.EnsureUploaded(context.Background(), storeVersion("b"), storeConnection, storePolicy, nil)
	if err != nil || reference.Record.FileID != "file-api-1" || reference.Uploaded {
		t.Fatalf("%v %+v", err, reference)
	}
	setClock(storeNow + (storePolicy.ExpiresAfterSeconds-storePolicy.RefreshMarginSeconds)*1_000)
	reference, err = store.EnsureUploaded(context.Background(), storeVersion("b"), storeConnection, storePolicy, nil)
	if err != nil || reference.Record.FileID != "file-api-2" || !reference.Uploaded {
		t.Fatalf("%v %+v", err, reference)
	}
	if ids.issued() != 2 {
		t.Fatalf("uploads %d want 2", ids.issued())
	}
}

func TestReleasesAnIndexedFileThroughDelete(t *testing.T) {
	clock, _ := fixedClock()
	ids := uploadIDs{}
	transport := &scriptedTransport{handle: func(request *http.Request, _ []byte) (*http.Response, error) {
		if request.Method == http.MethodDelete {
			return deletedResponse(request.URL.Path[strings.LastIndex(request.URL.Path, "/")+1:]), nil
		}
		return uploadOK(ids.next(), 3, clock()), nil
	}}
	store, _ := newStore(t, transport, clock)
	if _, err := store.EnsureUploaded(context.Background(), storeVersion("b"), storeConnection, storePolicy, nil); err != nil {
		t.Fatal(err)
	}
	released, err := store.Release(context.Background(), storeVersion("b"), storeConnection, storePolicy)
	if err != nil || !released {
		t.Fatalf("%v %v", err, released)
	}
	released, err = store.Release(context.Background(), storeVersion("b"), storeConnection, storePolicy)
	if err != nil || released {
		t.Fatalf("%v %v", err, released)
	}
	if got := transport.methodCount(http.MethodDelete); got != 1 {
		t.Fatalf("deletes %d want 1", got)
	}
}

func TestRemovesALosingUploadAndKeepsTheWinningMapping(t *testing.T) {
	clock, _ := fixedClock()
	var mu sync.Mutex
	ids := uploadIDs{}
	started := make(chan struct{}, 2)
	release := make(chan struct{})
	transport := &scriptedTransport{handle: func(request *http.Request, _ []byte) (*http.Response, error) {
		if request.Method == http.MethodDelete {
			return jsonResponse(500, "failed"), nil
		}
		// Both uploads must miss the durable cache before either commits.
		started <- struct{}{}
		<-release
		return uploadOK(ids.next(), 3, clock()), nil
	}}
	index := NewDeepSeekUploadIndex(filepath.Join(t.TempDir(), "index.json"))
	winner, loser := NewDeepSeekFileStore(FileStoreOptions{Index: index, Now: clock, HTTPClient: transport}),
		NewDeepSeekFileStore(FileStoreOptions{Index: index, Now: clock, HTTPClient: transport})
	type outcome struct {
		reference DeepSeekFileReference
		err       error
	}
	results := make(chan outcome, 2)
	for _, store := range []*DeepSeekFileStore{winner, loser} {
		go func(store *DeepSeekFileStore) {
			reference, err := store.EnsureUploaded(context.Background(), storeVersion("b"), storeConnection, storePolicy, nil)
			results <- outcome{reference, err}
		}(store)
	}
	for i := 0; i < 2; i++ {
		select {
		case <-started:
		case <-time.After(10 * time.Second):
			t.Fatal("both uploads never started")
		}
	}
	close(release)
	outcomes := []outcome{<-results, <-results}
	mu.Lock()
	defer mu.Unlock()
	first, second := outcomes[0], outcomes[1]
	if first.err != nil || second.err != nil {
		t.Fatalf("%v %v", first.err, second.err)
	}
	if first.reference.Record != second.reference.Record {
		t.Fatalf("duplicate winners: %+v %+v", first.reference.Record, second.reference.Record)
	}
	uploaded := 0
	for _, result := range outcomes {
		if result.reference.Uploaded {
			uploaded++
		}
	}
	if uploaded != 1 {
		t.Fatalf("uploaded %d want 1", uploaded)
	}
	// The losing upload's cleanup fails; the winning durable mapping remains.
	if got := transport.methodCount(http.MethodDelete); got != 1 {
		t.Fatalf("deletes %d want 1", got)
	}
	reused, err := winner.EnsureUploaded(context.Background(), storeVersion("b"), storeConnection, storePolicy, nil)
	if err != nil || reused.Record != first.reference.Record {
		t.Fatalf("%v %+v", err, reused)
	}
}

func TestReclaimsOneOwnedFileAfterQuotaRejection(t *testing.T) {
	clock, _ := fixedClock()
	uploads := 0
	transport := &scriptedTransport{handle: func(request *http.Request, _ []byte) (*http.Response, error) {
		if request.Method == http.MethodPost {
			uploads++
			if uploads == 1 {
				return jsonResponse(400, `{"error":{"message":"stored file quota exceeded","code":"file_quota"}}`), nil
			}
			return uploadOK("file-api-recovered", 3, clock()), nil
		}
		if request.Method == http.MethodDelete {
			return deletedResponse("file-api-old"), nil
		}
		if request.URL.Path != "/v1/files" {
			t.Fatalf("list path %s", request.URL.Path)
		}
		return responseJSONBody(map[string]any{"data": []any{storedFile("file-api-old", storeNow, "dsh-old.png")},
			"first_id": "file-api-old", "last_id": "file-api-old", "has_more": false}), nil
	}}
	store, _ := newStore(t, transport, clock)
	reference, err := store.EnsureUploaded(context.Background(), storeVersion("b"), storeConnection, storePolicy, nil)
	if err != nil || reference.Record.FileID != "file-api-recovered" || !reference.Uploaded {
		t.Fatalf("%v %+v", err, reference)
	}
	if uploads != 2 {
		t.Fatalf("uploads %d want 2", uploads)
	}
}

func TestPreservesAQuotaErrorWhenNoOwnedFileCanBeReclaimed(t *testing.T) {
	clock, _ := fixedClock()
	transport := &scriptedTransport{handle: func(request *http.Request, _ []byte) (*http.Response, error) {
		if request.Method == http.MethodPost {
			return jsonResponse(400, `{"error":{"message":"file count quota exceeded","code":"file_quota"}}`), nil
		}
		return responseJSONBody(map[string]any{"data": []any{storedFile("file-api-foreign", storeNow, "foreign.png")},
			"has_more": false}), nil
	}}
	store, _ := newStore(t, transport, clock)
	_, err := store.EnsureUploaded(context.Background(), storeVersion("b"), storeConnection, storePolicy, nil)
	wantCode(t, err, "FILES_API")
}

func TestFinishesPaginationBeforeDeletingCursorFiles(t *testing.T) {
	clock, _ := fixedClock()
	deleted := map[string]bool{}
	transport := &scriptedTransport{handle: func(request *http.Request, _ []byte) (*http.Response, error) {
		if request.Method == http.MethodDelete {
			id := request.URL.Path[strings.LastIndex(request.URL.Path, "/")+1:]
			deleted[id] = true
			return deletedResponse(id), nil
		}
		after := request.URL.Query().Get("after_id")
		if after != "" && deleted[after] {
			t.Fatal("a deleted cursor was reused")
		}
		id := "file-api-oldest"
		if after != "" {
			id = "file-api-next"
		}
		return responseJSONBody(map[string]any{"data": []any{storedFile(id, storeNow, "dsh-"+id+".png")},
			"first_id": id, "last_id": id, "has_more": after == ""}), nil
	}}
	store, _ := newStore(t, transport, clock)
	count, err := store.ReclaimOldestOwned(context.Background(), storeConnection, 2)
	if err != nil || count != 2 {
		t.Fatalf("%v %d", err, count)
	}
	if !deleted["file-api-oldest"] || !deleted["file-api-next"] {
		t.Fatalf("%v", deleted)
	}
}

func TestStopsPaginationWhenAPageOmitsOrRepeatsItsCursor(t *testing.T) {
	for _, mode := range []string{"missing", "repeated"} {
		clock, _ := fixedClock()
		pages := 0
		transport := &scriptedTransport{handle: func(request *http.Request, _ []byte) (*http.Response, error) {
			if request.Method == http.MethodDelete {
				return deletedResponse("file"), nil
			}
			pages++
			payload := map[string]any{"data": []any{}, "has_more": true}
			if mode == "repeated" {
				payload["last_id"] = "file-api-same"
			}
			return responseJSONBody(payload), nil
		}}
		store, _ := newStore(t, transport, clock)
		count, err := store.ReclaimOldestOwned(context.Background(), storeConnection, 1)
		if err != nil || count != 0 {
			t.Fatalf("%v %d", err, count)
		}
		want := 1
		if mode == "repeated" {
			want = 2
		}
		if pages != want {
			t.Fatalf("%s: pages %d want %d", mode, pages, want)
		}
	}
}

func TestReleasesEveryBatchAndClearsTheScopedIndex(t *testing.T) {
	clock, _ := fixedClock()
	lists := 0
	transport := &scriptedTransport{handle: func(request *http.Request, _ []byte) (*http.Response, error) {
		if request.Method == http.MethodDelete {
			return deletedResponse(request.URL.Path[strings.LastIndex(request.URL.Path, "/")+1:]), nil
		}
		lists++
		count := 1_000
		if lists == 2 {
			count = 2
		}
		data := make([]any, 0, count)
		for i := 0; i < count; i++ {
			id := fmt.Sprintf("owned-%d-%d", lists, i)
			data = append(data, storedFile(id, storeNow, "dsh-owned.png"))
		}
		return responseJSONBody(map[string]any{"data": data, "has_more": false}), nil
	}}
	store, index := newStore(t, transport, clock)
	scope := fileScope(storeConnection)
	if _, err := index.Commit(DeepSeekUploadRecord{Scope: scope, AttachmentID: storeRef("a").AttachmentID,
		VariantID: storeVersion("b").VariantID, FileID: "file-api-indexed", Bytes: 3,
		CreatedAt: storeNow, ExpiresAt: storeNow + storePolicy.ExpiresAfterSeconds*1_000}, storeNow, 0); err != nil {
		t.Fatal(err)
	}
	total, err := store.ReleaseAll(context.Background(), storeConnection)
	if err != nil || total != 1_002 {
		t.Fatalf("%v %d", err, total)
	}
	if lists != 2 {
		t.Fatalf("lists %d want 2", lists)
	}
	record, err := index.Get(nil, scope, storeVersion("b").VariantID, storeNow, 0)
	if err != nil || record != nil {
		t.Fatalf("%v %+v", err, record)
	}
}

// outcome carries one EnsureUploaded result.
type outcome struct {
	reference DeepSeekFileReference
	err       error
}
