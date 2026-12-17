package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/data"
	"github.com/zeokeel/zeokeel/internal/data/model"
	"github.com/zeokeel/zeokeel/internal/files"
	"github.com/zeokeel/zeokeel/internal/schema/bundle"
)

const bundleTestDSL = `apiVersion: paas.example.com/v1
kind: Application
metadata:
  name: src
  id: app_01
spec:
  displayName: 来源
`

type fakeBundleData struct {
	tables   map[data.BundleTable]string
	order    []data.BundleTable
	imported []string // "kind:name=内容"
	opts     data.ImportOptions
}

func (f *fakeBundleData) ExportTables(_ context.Context, app *model.App, open func(data.BundleTable) (io.Writer, error)) error {
	for _, t := range f.order {
		w, err := open(t)
		if err != nil {
			return err
		}
		if _, err := io.WriteString(w, f.tables[t]); err != nil {
			return err
		}
	}
	return nil
}

type fakeImporter struct{ f *fakeBundleData }

func (i fakeImporter) Table(_ context.Context, t data.BundleTable, r io.Reader) error {
	b, err := io.ReadAll(r)
	i.f.imported = append(i.f.imported, t.Kind+":"+t.Name+"="+string(b))
	return err
}
func (fakeImporter) Tx() pgx.Tx { return nil }

func (f *fakeBundleData) ImportTables(ctx context.Context, _ *model.App, opts data.ImportOptions, fn func(context.Context, tableImporter) error) error {
	f.opts = opts
	return fn(ctx, fakeImporter{f})
}

type fakeBundleObjects struct {
	list     []files.BundleFile
	objects  map[string][]byte // app/sha → 内容
	inserted []files.BundleFile
}

func (f *fakeBundleObjects) BundleFiles(context.Context, string) ([]files.BundleFile, error) {
	return f.list, nil
}
func (f *fakeBundleObjects) OpenObject(_ context.Context, app, sha string) (io.ReadCloser, error) {
	b, ok := f.objects[app+"/"+sha]
	if !ok {
		return nil, errors.New("不存在")
	}
	return io.NopCloser(bytes.NewReader(b)), nil
}
func (f *fakeBundleObjects) PutObject(_ context.Context, app, sha string, size int64, r io.Reader) error {
	b, err := io.ReadAll(r)
	if err != nil {
		return err
	}
	if int64(len(b)) != size || shaHex(b) != sha {
		return errors.New("哈希不一致")
	}
	f.objects[app+"/"+sha] = b
	return nil
}
func (f *fakeBundleObjects) InsertFile(_ context.Context, _ pgx.Tx, app string, bf files.BundleFile) error {
	if _, ok := f.objects[app+"/"+bf.SHA256]; !ok {
		return fmt.Errorf("对象 %s 尚未写入", bf.SHA256)
	}
	f.inserted = append(f.inserted, bf)
	return nil
}

func shaHex(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

func TestAppBundlerExportImport(t *testing.T) {
	ctx := context.Background()
	cust := data.BundleTable{Kind: data.BundleKindTable, ObjectID: "obj_c", Name: "customer"}
	m2m := data.BundleTable{Kind: data.BundleKindM2M, ObjectID: "obj_d", FieldID: "fld_m", Name: "contacts"}
	ctr := data.BundleTable{Kind: data.BundleKindCounter, Name: "counter"}
	fd := &fakeBundleData{order: []data.BundleTable{cust, m2m, ctr}, tables: map[data.BundleTable]string{
		cust: `{"id":"r1","name":"甲"}` + "\n" + `{"id":"r2","name":"乙"}` + "\n", m2m: `{"source_id":"a","target_id":"b"}` + "\n", ctr: "",
	}}
	scan, pic := []byte("扫描件"), []byte("图片")
	ghost, alice := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	ff := &fakeBundleObjects{objects: map[string][]byte{"src/" + shaHex(scan): scan, "src/" + shaHex(pic): pic}, list: []files.BundleFile{
		{ID: uuid.Must(uuid.NewV7()), SHA256: shaHex(scan), Size: int64(len(scan)), Name: "a.pdf", UploadedBy: alice},
		{ID: uuid.Must(uuid.NewV7()), SHA256: shaHex(scan), Size: int64(len(scan)), Name: "b.pdf", UploadedBy: ghost},
		{ID: uuid.Must(uuid.NewV7()), SHA256: shaHex(pic), Size: int64(len(pic)), Name: "c.png", UploadedBy: alice},
	}}
	at := time.Date(2026, 12, 11, 8, 0, 0, 0, time.UTC)
	b := appBundler{
		data: fd, files: ff, tempDir: t.TempDir(),
		model: func(_ context.Context, app string) (*model.App, error) { return &model.App{Key: app}, nil },
		dsl: func(_ context.Context, key, name string) (*bundle.Bundle, error) {
			return bundle.New(key, name, "paas.example.com", 4, bundleTestDSL, at), nil
		},
		knownUsers: func(_ context.Context, ids []uuid.UUID) (map[uuid.UUID]bool, error) {
			out := map[uuid.UUID]bool{}
			for _, id := range ids {
				out[id] = id != ghost
			}
			return out, nil
		},
	}
	var buf bytes.Buffer
	m, v1, err := b.Export(ctx, "src", "来源", &buf)
	require.NoError(t, err)
	assert.Equal(t, bundle.FormatV2, m.Format)
	assert.Equal(t, 4, m.VersionNo)
	assert.Equal(t, bundle.Format, v1.Format, "同时返回 v1（content 兼容）视图")
	var kinds []string
	for _, e := range m.Entries {
		kinds = append(kinds, e.Kind)
	}
	assert.Equal(t, []string{bundle.EntryFiles, bundle.EntryBlob, bundle.EntryBlob, bundle.EntryTable, bundle.EntryM2M, bundle.EntryCounter}, kinds,
		"附件在数据之前（file 字段的外键引用 files），同一内容只存一份")
	assert.EqualValues(t, 2, m.Entries[3].Rows)
	assert.True(t, bundle.IsV2(buf.Bytes()))

	// 导入到 dst：数据表按顺序交给 data，附件写入对象与文件行，不存在的用户映射为 system。
	stats, err := b.Import(ctx, "dst", bytes.NewReader(buf.Bytes()))
	require.NoError(t, err)
	assert.Equal(t, []string{
		"table:customer=" + fd.tables[cust], "m2m:contacts=" + fd.tables[m2m], "counter:counter=",
	}, fd.imported)
	assert.NotNil(t, fd.opts.KnownUsers)
	assert.Equal(t, scan, ff.objects["dst/"+shaHex(scan)])
	assert.Equal(t, pic, ff.objects["dst/"+shaHex(pic)])
	require.Len(t, ff.inserted, 3)
	byName := map[string]files.BundleFile{}
	for _, f := range ff.inserted {
		byName[f.Name] = f
	}
	assert.Equal(t, contract.SystemUserID, byName["b.pdf"].UploadedBy)
	assert.Equal(t, alice, byName["a.pdf"].UploadedBy)
	assert.Equal(t, 3, stats.Files)
	assert.EqualValues(t, 3, stats.Rows)

	// 损坏的包。
	_, err = b.Import(ctx, "dst", strings.NewReader("not a bundle"))
	require.Error(t, err)
}

// 没有附件存储时导出不含附件；导入含附件的包时报错。
func TestAppBundlerWithoutFiles(t *testing.T) {
	ctx := context.Background()
	fd := &fakeBundleData{}
	b := appBundler{data: fd, tempDir: t.TempDir(),
		model: func(_ context.Context, app string) (*model.App, error) { return &model.App{Key: app}, nil },
		dsl: func(_ context.Context, key, name string) (*bundle.Bundle, error) {
			return bundle.New(key, name, "paas.example.com", 1, bundleTestDSL, time.Now()), nil
		}}
	var buf bytes.Buffer
	m, _, err := b.Export(ctx, "src", "来源", &buf)
	require.NoError(t, err)
	assert.Equal(t, bundle.EntryFiles, m.Entries[0].Kind)
	_, err = b.Import(ctx, "dst", bytes.NewReader(buf.Bytes()))
	require.NoError(t, err, "没有附件时不需要附件存储")
}

func TestImportDataPayloadJSON(t *testing.T) {
	p := importDataPayload{App: "dst", CreatedBy: contract.SystemUserID, SourceApp: "src", FileID: uuid.Nil.String()}
	b, err := json.Marshal(p)
	require.NoError(t, err)
	var back importDataPayload
	require.NoError(t, json.Unmarshal(b, &back))
	assert.Equal(t, p, back)
}

type fakeReindexer struct{ got []string }

func (f *fakeReindexer) Reindex(_ context.Context, app, obj string, id uuid.UUID) error {
	f.got = append(f.got, app+"/"+obj+"/"+id.String()[:1])
	return nil
}

func (f *fakeReindexer) Sync(_ context.Context, app, obj string, id uuid.UUID) error {
	f.got = append(f.got, "vec:"+obj+"/"+id.String()[:1])
	return nil
}

// 导入后的检索重建：逐对象分页读取记录 ID，逐条重建全文索引（语义检索开启时同步向量）。
func TestRunAppReindex(t *testing.T) {
	recs := map[string][]uuid.UUID{
		"obj_a": {uuid.MustParse("10000000-0000-0000-0000-000000000000"), uuid.MustParse("20000000-0000-0000-0000-000000000000"), uuid.MustParse("30000000-0000-0000-0000-000000000000")},
		"obj_b": {uuid.MustParse("40000000-0000-0000-0000-000000000000")},
	}
	ids := func(_ context.Context, obj string, after uuid.UUID, limit int) ([]uuid.UUID, error) {
		var out []uuid.UUID
		for _, id := range recs[obj] {
			if bytes.Compare(id[:], after[:]) > 0 && len(out) < limit {
				out = append(out, id)
			}
		}
		return out, nil
	}
	idx := &fakeReindexer{}
	n, err := runAppReindex(context.Background(), "crm", []string{"obj_a", "obj_b"}, ids, 2, idx, nil)
	require.NoError(t, err)
	assert.Equal(t, 4, n)
	assert.Equal(t, []string{"crm/obj_a/1", "crm/obj_a/2", "crm/obj_a/3", "crm/obj_b/4"}, idx.got)

	both := &fakeReindexer{}
	_, err = runAppReindex(context.Background(), "crm", []string{"obj_b"}, ids, 2, both, both)
	require.NoError(t, err)
	assert.Equal(t, []string{"crm/obj_b/4", "vec:obj_b/4"}, both.got)
}
