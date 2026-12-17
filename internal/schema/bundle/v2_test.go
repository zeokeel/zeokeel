package bundle

import (
	"archive/tar"
	"bytes"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/klauspost/compress/zstd"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zeokeel/zeokeel/internal/contract"
)

func testManifest() *Manifest {
	at := time.Date(2026, 12, 11, 8, 0, 0, 0, time.UTC)
	return NewManifest("crm", "客户管理", "paas.old.example", 3, at, []Entry{
		{Path: "files.jsonl", Kind: EntryFiles},
		{Path: "blobs/ab", Kind: EntryBlob, SHA256: "ab"},
		{Path: "tables/00-obj_01.jsonl", Kind: EntryTable, ObjectID: "obj_01", Name: "customer"},
	})
}

func writeV2(t *testing.T, m *Manifest, dslSrc string, extra map[string]string, order []string) []byte {
	t.Helper()
	var buf bytes.Buffer
	w, err := NewWriter(&buf)
	require.NoError(t, err)
	require.NoError(t, w.WriteHead(m, dslSrc))
	for _, name := range order {
		require.NoError(t, w.Add(name, int64(len(extra[name])), strings.NewReader(extra[name])))
	}
	require.NoError(t, w.Close())
	return buf.Bytes()
}

func TestV2_RoundTrip(t *testing.T) {
	m := testManifest()
	raw := writeV2(t, m, appSrc, map[string]string{"files.jsonl": "{}\n", "blobs/ab": "hello", "tables/00-obj_01.jsonl": "{\"id\":1}\n"},
		[]string{"files.jsonl", "blobs/ab", "tables/00-obj_01.jsonl"})
	assert.True(t, IsV2(raw))
	assert.False(t, IsV2([]byte(`{"format":"zeokeel.app-bundle/v1"}`)))

	r, err := NewReader(bytes.NewReader(raw))
	require.NoError(t, err)
	defer r.Close()
	got, src, err := r.ReadHead()
	require.NoError(t, err)
	assert.Equal(t, FormatV2, got.Format)
	assert.Equal(t, "crm", got.App.Key)
	assert.Equal(t, m.Entries, got.Entries)
	assert.Equal(t, appSrc, src)

	var names, bodies []string
	for {
		e, body, err := r.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		require.NoError(t, err)
		b, err := io.ReadAll(body)
		require.NoError(t, err)
		names = append(names, e.Path)
		bodies = append(bodies, string(b))
	}
	assert.Equal(t, []string{"files.jsonl", "blobs/ab", "tables/00-obj_01.jsonl"}, names)
	assert.Equal(t, "hello", bodies[1])

	// v1 视图：用于改写组名与 key、生成 content 兼容包。
	b := got.Bundle(src)
	assert.Equal(t, Format, b.Format)
	out, err := b.Source("crm2", "paas.example.com")
	require.NoError(t, err)
	assert.Contains(t, string(out), "name: crm2")
	assert.Contains(t, string(out), "apiVersion: paas.example.com/")
}

func TestV2_NextReturnsManifestEntry(t *testing.T) {
	m := testManifest()
	raw := writeV2(t, m, appSrc, map[string]string{"files.jsonl": "", "blobs/ab": "x", "tables/00-obj_01.jsonl": ""},
		[]string{"files.jsonl", "blobs/ab", "tables/00-obj_01.jsonl"})
	r, err := NewReader(bytes.NewReader(raw))
	require.NoError(t, err)
	defer r.Close()
	_, _, err = r.ReadHead()
	require.NoError(t, err)
	_, _, _ = r.Next()
	e, _, err := r.Next()
	require.NoError(t, err)
	assert.Equal(t, EntryBlob, e.Kind)
	assert.Equal(t, "ab", e.SHA256)
}

func TestV2_Invalid(t *testing.T) {
	m := testManifest()
	// 条目不在 manifest 中。
	raw := writeV2(t, m, appSrc, map[string]string{"evil": "x"}, []string{"evil"})
	r, err := NewReader(bytes.NewReader(raw))
	require.NoError(t, err)
	_, _, err = r.ReadHead()
	require.NoError(t, err)
	_, _, err = r.Next()
	requireValidation(t, err, "manifest")
	r.Close()

	// 缺少 manifest 中的条目：读到末尾时报错。
	raw = writeV2(t, m, appSrc, map[string]string{"files.jsonl": ""}, []string{"files.jsonl"})
	r, err = NewReader(bytes.NewReader(raw))
	require.NoError(t, err)
	_, _, err = r.ReadHead()
	require.NoError(t, err)
	_, _, err = r.Next()
	require.NoError(t, err)
	_, _, err = r.Next()
	requireValidation(t, err, "缺少")
	r.Close()

	// 格式标识错误。
	bad := *m
	bad.Format = "nope"
	raw = writeV2(t, &bad, appSrc, nil, nil)
	r, err = NewReader(bytes.NewReader(raw))
	require.NoError(t, err)
	_, _, err = r.ReadHead()
	requireValidation(t, err, "格式")
	r.Close()

	// DSL 没有 Application。
	raw = writeV2(t, m, "apiVersion: a.b/v1\nkind: Object\nmetadata:\n  name: x\n", nil, nil)
	r, err = NewReader(bytes.NewReader(raw))
	require.NoError(t, err)
	_, _, err = r.ReadHead()
	requireValidation(t, err, "Application")
	r.Close()

	// 不是 zstd。
	_, err = NewReader(strings.NewReader("plain"))
	requireValidation(t, err, "")

	// 第一个条目不是 manifest.json。
	var buf bytes.Buffer
	zw, _ := zstd.NewWriter(&buf)
	tw := tar.NewWriter(zw)
	require.NoError(t, tw.WriteHeader(&tar.Header{Name: "dsl.yaml", Mode: 0o644, Size: 1}))
	_, _ = tw.Write([]byte("x"))
	require.NoError(t, tw.Close())
	require.NoError(t, zw.Close())
	r, err = NewReader(&buf)
	require.NoError(t, err)
	_, _, err = r.ReadHead()
	requireValidation(t, err, "manifest.json")
	r.Close()
}

func TestV2_WriterRejectsSizeMismatch(t *testing.T) {
	w, err := NewWriter(io.Discard)
	require.NoError(t, err)
	require.NoError(t, w.WriteHead(testManifest(), appSrc))
	require.Error(t, w.Add("files.jsonl", 10, strings.NewReader("short")))
}

func TestEntryPathValidation(t *testing.T) {
	for _, p := range []string{"", "/abs", "../x", "a/../../b", "a\\b"} {
		m := NewManifest("crm", "x", "a.b", 1, time.Now(), []Entry{{Path: p, Kind: EntryFiles}})
		var buf bytes.Buffer
		w, err := NewWriter(&buf)
		require.NoError(t, err)
		assert.Error(t, w.WriteHead(m, appSrc), p)
	}
}

func requireValidation(t *testing.T, err error, msg string) {
	t.Helper()
	require.Error(t, err)
	var ce *contract.Error
	require.True(t, errors.As(err, &ce), err)
	assert.Equal(t, contract.CodeValidationFailed, ce.Code)
	assert.Contains(t, err.Error(), msg)
}
