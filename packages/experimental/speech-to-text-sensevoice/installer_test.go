// Port of DSH packages/experimental/speech-to-text-sensevoice/tests/installer.spec.ts:
// preparation publishes verified assets and joins failed or cancelled
// downloads.

package speechtotextsensevoice

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"testing"

	"github.com/zeokeel/zeokeel/packages/util/timeout"
)

var installerBytes = []byte("verified model")

func installerAsset() Asset {
	digest := sha256.Sum256(installerBytes)
	return Asset{Name: "model.bin", URL: "https://example.invalid/model", SHA256: hex.EncodeToString(digest[:]), Bytes: int64(len(installerBytes))}
}

func body(data []byte) io.ReadCloser { return io.NopCloser(bytes.NewReader(data)) }

func ok(request *http.Request, data []byte) *http.Response {
	return &http.Response{StatusCode: 200, Body: body(data), Request: request, Header: http.Header{}}
}

func entries(t *testing.T, root string) []string {
	t.Helper()
	list, err := os.ReadDir(root)
	must(t, err)
	names := []string{}
	for _, entry := range list {
		names = append(names, entry.Name())
	}
	return names
}

func downloadReason(t *testing.T, err error) *SpeechDownloadError {
	t.Helper()
	failure, ok := asDownloadError(err)
	if !ok {
		t.Fatalf("expected a download failure, got %v", err)
	}
	return failure
}

// countingFetch serves bytes and counts calls.
type countingFetch struct {
	mu    sync.Mutex
	calls int
}

func (c *countingFetch) serve(data []byte) func(*http.Request) (*http.Response, error) {
	return func(request *http.Request) (*http.Response, error) {
		c.mu.Lock()
		c.calls++
		c.mu.Unlock()
		return ok(request, data), nil
	}
}

func TestPublishesVerifiedFilesReusesThemOfflineAndReplacesCorruptedCachedFiles(t *testing.T) {
	root := t.TempDir()
	counter := &countingFetch{}
	stubFetch(t, counter.serve(installerBytes))
	path, err := DownloadAsset(installerAsset(), root, context.Background(), nil)
	must(t, err)
	if data, _ := os.ReadFile(path); !bytes.Equal(data, installerBytes) {
		t.Fatal("published bytes differ")
	}
	_, err = DownloadAsset(installerAsset(), root, context.Background(), nil)
	must(t, err)
	if counter.calls != 1 {
		t.Fatalf("calls %d", counter.calls)
	}
	must(t, os.WriteFile(path, []byte("corrupt"), 0o600))
	_, err = DownloadAsset(installerAsset(), root, context.Background(), nil)
	must(t, err)
	if counter.calls != 2 || !reflect.DeepEqual(entries(t, root), []string{"model.bin"}) {
		t.Fatalf("calls %d entries %v", counter.calls, entries(t, root))
	}
}

func TestRejectsAlteredDownloadsAndHTTPFailuresWithoutLeavingPartialFiles(t *testing.T) {
	root := t.TempDir()
	stubFetch(t, (&countingFetch{}).serve([]byte("corrupt")))
	_, err := DownloadAsset(installerAsset(), root, context.Background(), nil)
	if failure := downloadReason(t, err); failure.Download.Reason != "integrity" || failure.Download.Resource != "model.bin" {
		t.Fatalf("download %+v", failure.Download)
	}
	stubFetch(t, (&countingFetch{}).serve(installerBytes))
	bad := installerAsset()
	bad.SHA256 = "bad-digest"
	_, err = DownloadAsset(bad, root, context.Background(), nil)
	if downloadReason(t, err).Download.Reason != "integrity" {
		t.Fatal(err)
	}
	short := installerAsset()
	short.Bytes = 1
	_, err = DownloadAsset(short, root, context.Background(), nil)
	if downloadReason(t, err).Download.Reason != "integrity" {
		t.Fatal(err)
	}
	stubFetch(t, func(request *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 503, Body: http.NoBody, Request: request}, nil
	})
	_, err = DownloadAsset(installerAsset(), root, context.Background(), nil)
	failure := downloadReason(t, err)
	if failure.Download.Reason != "http" || failure.Download.Source != "https://example.invalid" || failure.Download.Status == nil || *failure.Download.Status != 503 {
		t.Fatalf("download %+v", failure.Download)
	}
	stubFetch(t, func(request *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Body: http.NoBody, Request: request}, nil
	})
	_, err = DownloadAsset(installerAsset(), root, context.Background(), nil)
	expectError(t, err, "200")
	if got := entries(t, root); len(got) != 0 {
		t.Fatalf("entries %v", got)
	}
}

func TestReportsFetchCausesWithoutExposingCredentialsQueryStringsOrRawCauseMessages(t *testing.T) {
	root := t.TempDir()
	cause := &CodedError{Code: "ENOTFOUND", Message: "private proxy details"}
	stubFetch(t, func(request *http.Request) (*http.Response, error) {
		return nil, &url.Error{Op: "Get", URL: request.URL.String(), Err: cause}
	})
	asset := installerAsset()
	asset.URL = "https://user:secret@example.invalid/model?token=private"
	_, err := DownloadAsset(asset, root, context.Background(), nil)
	failure := downloadReason(t, err)
	if err.Error() != "Unable to prepare model.bin from https://example.invalid: dns (ENOTFOUND)" ||
		!reflect.DeepEqual(failure.Download, downloadFailure("model.bin", "https://example.invalid", "dns", "ENOTFOUND", nil)) {
		t.Fatalf("%v %+v", err, failure.Download)
	}
	if got := entries(t, root); len(got) != 0 {
		t.Fatalf("entries %v", got)
	}
}

// failingBody yields some bytes, then a transport failure.
type failingBody struct {
	data []byte
	err  error
}

func (b *failingBody) Read(p []byte) (int, error) {
	if len(b.data) > 0 {
		n := copy(p, b.data)
		b.data = b.data[n:]
		return n, nil
	}
	return 0, b.err
}
func (b *failingBody) Close() error { return nil }

func TestReportsTheRedirectedSourceAndCleansInterruptedDownloadsWhilePreservingVerifiedFiles(t *testing.T) {
	root := t.TempDir()
	stubFetch(t, (&countingFetch{}).serve(installerBytes))
	_, err := DownloadAsset(installerAsset(), root, context.Background(), nil)
	must(t, err)
	other := installerAsset()
	other.Name = "tokens.txt"
	stubFetch(t, func(request *http.Request) (*http.Response, error) {
		redirected, _ := url.Parse("https://cdn.example.invalid/model?signature=private")
		return &http.Response{StatusCode: 200, Request: &http.Request{URL: redirected},
			Body: &failingBody{data: installerBytes[:2], err: &CodedError{Code: "ECONNRESET", Message: "connection closed"}}}, nil
	})
	_, err = DownloadAsset(other, root, context.Background(), nil)
	if failure := downloadReason(t, err); !reflect.DeepEqual(failure.Download, downloadFailure("tokens.txt", "https://cdn.example.invalid", "network", "ECONNRESET", nil)) {
		t.Fatalf("download %+v", failure.Download)
	}
	if got := entries(t, root); !reflect.DeepEqual(got, []string{"model.bin"}) {
		t.Fatalf("entries %v", got)
	}
	retry := &countingFetch{}
	stubFetch(t, retry.serve(installerBytes))
	_, err = DownloadAsset(installerAsset(), root, context.Background(), nil)
	must(t, err)
	_, err = DownloadAsset(other, root, context.Background(), nil)
	must(t, err)
	if retry.calls != 1 {
		t.Fatalf("calls %d", retry.calls)
	}
}

func TestDistinguishesExplicitCancellationFromAPreparationDeadline(t *testing.T) {
	for _, timedOut := range []bool{false, true} {
		root := t.TempDir()
		var reason error = errors.New("user cancelled")
		if timedOut {
			reason = timeout.NewTimeoutReason("SPEECH_PREPARE_TIMEOUT", 1000)
		}
		started := make(chan struct{})
		stubFetch(t, func(request *http.Request) (*http.Response, error) {
			close(started)
			<-request.Context().Done()
			return nil, &url.Error{Op: "Get", URL: request.URL.String(), Err: context.Cause(request.Context())}
		})
		signal, abort := context.WithCancelCause(context.Background())
		result := make(chan error, 1)
		go func() { _, err := DownloadAsset(installerAsset(), root, signal, nil); result <- err }()
		<-started
		abort(reason)
		err := <-result
		if timedOut {
			if failure := downloadReason(t, err); failure.Download.Reason != "timeout" || failure.Download.Resource != "model.bin" {
				t.Fatalf("download %+v", failure.Download)
			}
		} else if err != reason {
			t.Fatalf("got %v", err)
		}
		if got := entries(t, root); len(got) != 0 {
			t.Fatalf("entries %v", got)
		}
	}
}

// blockingBody blocks reads until the request is cancelled.
type blockingBody struct {
	ctx     context.Context
	reading chan struct{}
	once    sync.Once
}

func (b *blockingBody) Read([]byte) (int, error) {
	b.once.Do(func() { close(b.reading) })
	<-b.ctx.Done()
	return 0, context.Cause(b.ctx)
}
func (b *blockingBody) Close() error { return nil }

func TestCancelsStreamingDownloadsAndRefusesInvalidCacheLocations(t *testing.T) {
	root := t.TempDir()
	signal, cancel := context.WithCancelCause(context.Background())
	reading := make(chan struct{})
	stubFetch(t, func(request *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Request: request, Body: &blockingBody{ctx: request.Context(), reading: reading}}, nil
	})
	result := make(chan error, 1)
	go func() { _, err := DownloadAsset(installerAsset(), root, signal, nil); result <- err }()
	<-reading
	cancel(errors.New("cancelled"))
	expectError(t, <-result, "")
	if got := entries(t, root); len(got) != 0 {
		t.Fatalf("entries %v", got)
	}
	_, err := DownloadAsset(installerAsset(), root, signal, nil)
	expectError(t, err, "")
	file := filepath.Join(root, "invalid")
	must(t, os.WriteFile(file, []byte("file"), 0o600))
	_, err = DownloadAsset(installerAsset(), file, context.Background(), nil)
	expectError(t, err, "")
}
