// Port of DSH vendor/fetch-file/tests/node.spec.ts.

package fetchfile

import (
	"context"
	"errors"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"testing"
)

func fileURL(p string) string { return (&url.URL{Scheme: "file", Path: filepath.ToSlash(p)}).String() }

func TestRejectsImmediatelyWhenTheSignalIsAlreadyAborted(t *testing.T) {
	signal, cancel := context.WithCancelCause(context.Background())
	cancel(errors.New("pre-aborted"))
	if _, err := FetchFile(signal, fileURL(filepath.Join(os.TempDir(), "nonexistent.txt")), Options{}); err == nil || err.Error() != "pre-aborted" {
		t.Fatal(err)
	}
}

func TestReadsNormalLocalFiles(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "hello world.txt")
	if err := os.WriteFile(file, []byte("hello world"), 0o644); err != nil {
		t.Fatal(err)
	}
	yes := true
	resp, err := FetchFile(context.Background(), fileURL(file), Options{Download: &yes})
	if err != nil || resp.StatusCode != 200 {
		t.Fatal(resp, err)
	}
	data, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if string(data) != "hello world" || resp.Header.Get("Content-Type") != "text/plain; charset=utf-8" ||
		resp.Header.Get("Content-Disposition") != "attachment; filename*=UTF-8''hello%20world.txt" {
		t.Fatal(string(data), resp.Header)
	}
	png := filepath.Join(dir, "image.bin")
	_ = os.WriteFile(png, []byte("\x89PNG\r\n\x1a\n0000"), 0o644)
	resp, _ = FetchFile(nil, fileURL(png), Options{})
	resp.Body.Close()
	if resp.Header.Get("Content-Type") != "image/png" {
		t.Fatal(resp.Header)
	}
}

func TestMapsFailuresToStatuses(t *testing.T) {
	dir := t.TempDir()
	for name, want := range map[string]int{filepath.Join(dir, "missing"): 404, dir: 404} {
		resp, err := FetchFile(nil, fileURL(name), Options{})
		if err != nil || resp.StatusCode != want {
			t.Fatal(name, resp, err)
		}
	}
}
