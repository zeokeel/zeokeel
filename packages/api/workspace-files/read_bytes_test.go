// Port of DSH packages/api/workspace-files/tests/read-bytes.spec.ts and
// read-all.spec.ts.

package workspacefiles

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
)

var ramp = func() []byte {
	out := make([]byte, 256)
	for i := range out {
		out[i] = byte(i)
	}
	return out
}()

func withCaps(h *harness, fs FileSystem, maxBytes, maxFileBytes int64) *WorkspaceFiles {
	config := defaultConfig()
	if maxBytes > 0 {
		config.MaxBytes = maxBytes
	}
	if maxFileBytes > 0 {
		config.MaxFileBytes = maxFileBytes
	}
	return &WorkspaceFiles{ctx: h.ctx, fs: fs, config: config}
}

func window(offset, length *float64) WorkspaceByteReadOptions {
	return WorkspaceByteReadOptions{Range: &WorkspaceByteRange{Offset: offset, Length: length}}
}

func TestReadBytesWindow(t *testing.T) {
	h := openWorkspace(t)
	service := withCaps(h, h.fs, 0, 0)
	h.write("ramp.bin", string(ramp))
	read := func(options WorkspaceByteReadOptions) WorkspaceFileBytes {
		t.Helper()
		result, err := service.ReadBytes(bg(), h.scope, "ramp.bin", options)
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	whole := read(window(nil, nil))
	if !bytes.Equal(whole.Data, ramp) || whole.Offset != 0 || !whole.EOF || *whole.Bytes != 256 || whole.Version == "" {
		t.Fatal(whole)
	}
	cut := read(window(num(16), num(8)))
	if !bytes.Equal(cut.Data, ramp[16:24]) || cut.EOF || cut.Offset != 16 {
		t.Fatal(cut)
	}
	if exact := read(window(num(248), num(8))); !exact.EOF || len(exact.Data) != 8 {
		t.Fatal(exact)
	}
	if short := read(window(num(250), num(100))); !short.EOF || !bytes.Equal(short.Data, ramp[250:]) {
		t.Fatal(short)
	}
	if past := read(window(num(300), num(8))); len(past.Data) != 0 || !past.EOF || past.Offset != 300 {
		t.Fatal(past)
	}
	stat, _ := service.Stat(bg(), h.scope, "ramp.bin")
	if whole.Version != stat.Version {
		t.Fatal("version mismatch")
	}
	h.fs.noSize = true
	if full := read(window(num(0), num(256))); full.EOF {
		t.Fatal("sizeless full window reported eof")
	}
	if short := read(window(num(250), num(10))); !short.EOF || short.Bytes != nil {
		t.Fatal(short)
	}
	h.fs.noSize = false
	h.write("huge.bin", string(bytes.Repeat([]byte{7}, 200000)))
	huge, err := withCaps(h, h.fs, 1024, 4).ReadBytes(bg(), h.scope, "huge.bin", window(num(199000), num(1024)))
	if err != nil || len(huge.Data) != 1000 || !huge.EOF || *huge.Bytes != 200000 {
		t.Fatal(huge, err)
	}
	h.write("blob.bin", "\x00\xff\xfe\x80A\x00")
	if blob, _ := service.ReadBytes(bg(), h.scope, "blob.bin", window(nil, nil)); string(blob.Data) != "\x00\xff\xfe\x80A\x00" {
		t.Fatal(blob)
	}
}

func TestReadBytesDefaultsAndCap(t *testing.T) {
	h := openWorkspace(t)
	h.write("ramp64.bin", string(ramp[:64]))
	h.write("ramp.bin", string(ramp))
	capped := withCaps(h, h.fs, 64, 0)
	if result, err := capped.ReadBytes(bg(), h.scope, "ramp64.bin", window(nil, nil)); err != nil || len(result.Data) != 64 || !result.EOF {
		t.Fatal(result, err)
	}
	_, err := capped.ReadBytes(bg(), h.scope, "ramp.bin", window(nil, num(65)))
	if code, details := failureOf(t, err); code != CodeTooLarge || details["limit"] != int64(64) {
		t.Fatal(code, details)
	}
	if result, err := capped.ReadBytes(bg(), h.scope, "ramp64.bin", window(nil, num(64))); err != nil || len(result.Data) != 64 {
		t.Fatal(result, err)
	}
	service := withCaps(h, h.fs, 0, 0)
	for _, options := range []WorkspaceByteReadOptions{
		window(num(-1), nil), window(num(1.5), nil), window(nil, num(0)), window(nil, num(2.5)),
		window(num(1<<53), nil), window(num(maxSafeInteger), num(2)),
	} {
		_, err := service.ReadBytes(bg(), h.scope, "ramp.bin", options)
		if code, _ := failureOf(t, err); code != "gateway/bad-request" {
			t.Fatal(code)
		}
	}
	_ = os.Mkdir(filepath.Join(h.workspace, "dir"), 0o755)
	for _, c := range []struct{ path, code string }{{"dir", CodeNotRegularFile}, {"missing.bin", CodeNotFound}, {"", "gateway/bad-request"}} {
		_, err := service.ReadBytes(bg(), h.scope, c.path, window(nil, nil))
		if code, _ := failureOf(t, err); code != c.code {
			t.Fatal(c.path, code)
		}
	}
	h.write(filepath.Join(h.outside, "sample.bin"), string(ramp))
	if result, err := service.ReadBytes(bg(), h.scope, filepath.Join(h.outside, "sample.bin"), window(num(2), num(4))); err != nil || !bytes.Equal(result.Data, ramp[2:6]) || result.EOF {
		t.Fatal(result, err)
	}
}

// readBytesFS replaces readBytes with a fixed failure.
type readBytesFS struct {
	*localFS
	failure error
}

func (r *readBytesFS) ReadBytes(context.Context, FsTarget, int64) ([]byte, error) {
	return nil, r.failure
}

func TestReadBytesCompleteFiles(t *testing.T) {
	h := openWorkspace(t)
	h.write("file.bin", "\x00\xff\x01\x02")
	result, err := withCaps(h, h.fs, 1, 4).ReadBytes(bg(), h.scope, "file.bin", WorkspaceByteReadOptions{})
	if err != nil || string(result.Data) != "\x00\xff\x01\x02" || result.Offset != 0 || !result.EOF || *result.Bytes != 4 {
		t.Fatal(result, err)
	}
	h.write("empty", "")
	if result, err := withCaps(h, h.fs, 0, 0).ReadBytes(bg(), h.scope, "empty", WorkspaceByteReadOptions{}); err != nil || len(result.Data) != 0 || result.Data == nil || *result.Bytes != 0 {
		t.Fatal(result, err)
	}
	for _, dir := range []string{h.workspace, h.outside} {
		path := h.write(filepath.Join(dir, "large"), "abcde")
		_, err := withCaps(h, h.fs, 0, 4).ReadBytes(bg(), h.scope, path, WorkspaceByteReadOptions{})
		if code, details := failureOf(t, err); code != CodeTooLarge || details["path"] != path || details["limit"] != int64(4) {
			t.Fatal(code, details)
		}
	}
	h.write("file", "1234")
	denied := fsError("Read denied", "FS_PERMISSION_DENIED")
	if _, err := withCaps(h, &readBytesFS{h.fs, denied}, 0, 0).ReadBytes(bg(), h.scope, "file", WorkspaceByteReadOptions{}); err != denied {
		t.Fatal(err)
	}
	tooLarge := fsError("big", "FS_TOO_LARGE")
	_, err = withCaps(h, &readBytesFS{h.fs, tooLarge}, 0, 4).ReadBytes(bg(), h.scope, "file", WorkspaceByteReadOptions{})
	if code, details := failureOf(t, err); code != CodeTooLarge || details["path"] != "file" {
		t.Fatal(code, details)
	}
}

func TestReadBytesBaseFile(t *testing.T) {
	h := openWorkspace(t)
	service := withCaps(h, h.fs, 0, 0)
	h.write("nested/base.txt", "base")
	h.write("nested/near.txt", "near")
	h.write("root.txt", "root")
	h.write("base", "base")
	h.write(filepath.Join(h.outside, "outside"), "outside")
	text := func(path, base string) string {
		t.Helper()
		result, err := service.ReadBytes(bg(), h.scope, path, WorkspaceByteReadOptions{BaseFile: &base})
		if err != nil {
			t.Fatal(err)
		}
		return string(result.Data)
	}
	if text("./near.txt", "nested/base.txt") != "near" || text("../root.txt", "nested/base.txt") != "root" || text(`nested\near.txt`, "root.txt") != "near" {
		t.Fatal("base-relative reads")
	}
	if text("../workspace/base", filepath.Join(h.outside, "outside")) != "base" || text("../outside/outside", "base") != "outside" {
		t.Fatal("cross-root reads")
	}
	base := "base"
	for _, path := range []string{"", "/outside", `C:\outside`, `\\host\share`, "https://example.test/a.js", "bad\x00path"} {
		_, err := service.ReadBytes(bg(), h.scope, path, WorkspaceByteReadOptions{BaseFile: &base})
		if code, _ := failureOf(t, err); code != "gateway/bad-request" {
			t.Fatal(path, code)
		}
	}
	missing := "missing"
	_, err := service.ReadBytes(bg(), h.scope, "file", WorkspaceByteReadOptions{BaseFile: &missing})
	if code, _ := failureOf(t, err); code != CodeNotFound {
		t.Fatal(code)
	}
	page := h.write(filepath.Join(h.outside, "space # assets", "page.html"), `<script src="./app.js"></script>`)
	h.write(filepath.Join(h.outside, "space # assets", "app.js"), "EXTERNAL_ASSET")
	if text("./app.js", page) != "EXTERNAL_ASSET" {
		t.Fatal("escaped base")
	}
	h.write("nested/asset.bin", "\x00\xff\x80\x04\x05\x06")
	nestedBase := "nested/base.txt"
	ranged, err := withCaps(h, h.fs, 2, 1).ReadBytes(bg(), h.scope, "./asset.bin", WorkspaceByteReadOptions{BaseFile: &nestedBase, Range: &WorkspaceByteRange{Offset: num(1), Length: num(2)}})
	if err != nil || string(ranged.Data) != "\xff\x80" || ranged.Offset != 1 || ranged.EOF || *ranged.Bytes != 6 || ranged.AbsolutePath != filepath.Join(h.workspace, "nested/asset.bin") {
		t.Fatal(ranged, err)
	}
	_ = os.Mkdir(filepath.Join(h.workspace, "directory"), 0o755)
	directory := "directory"
	h.write("target", "target")
	_, err = service.ReadBytes(bg(), h.scope, "target", WorkspaceByteReadOptions{BaseFile: &directory})
	if code, _ := failureOf(t, err); code != CodeNotRegularFile {
		t.Fatal(code)
	}
	h.symlink("target", filepath.Join(h.workspace, "link"))
	_, err = service.ReadBytes(bg(), h.scope, "link", WorkspaceByteReadOptions{BaseFile: &base})
	if code, _ := failureOf(t, err); code != CodeNotRegularFile {
		t.Fatal(code)
	}
}
