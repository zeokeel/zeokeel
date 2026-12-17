package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/platform"
	"github.com/zeokeel/zeokeel/internal/schema"
	"github.com/zeokeel/zeokeel/internal/schema/bundle"
)

const bundleDSL = "apiVersion: old.example.com/v1\nkind: Application\nmetadata:\n  name: crm\n  id: app_01JF8Z6X3T8ZK4MNT9Q2W7E400\nspec:\n  displayName: CRM\n"

func testBundle(t *testing.T) string {
	raw, err := bundle.Encode(bundle.New("crm", "CRM", "old.example.com", 1, bundleDSL, time.Now()))
	require.NoError(t, err)
	return string(raw)
}

type fakeBundleFiles struct {
	app     string
	id      uuid.UUID
	user    uuid.UUID
	content string
}

func (f *fakeBundleFiles) Open(_ context.Context, app string, id, user uuid.UUID) (io.ReadCloser, error) {
	if app != f.app || id != f.id || user != f.user {
		return nil, contract.Errorf(contract.CodeNotFound, "文件不存在或不可读")
	}
	return io.NopCloser(strings.NewReader(f.content)), nil
}

func TestImportBundleSource(t *testing.T) {
	user := uuid.New()
	fid := uuid.New()
	fs := &fakeBundleFiles{app: "crm", id: fid, user: user, content: testBundle(t)}
	l := appLifecycle{apiGroup: "new.example.com", files: func() bundleFiles { return fs }}
	app := platform.AppRecord{ID: uuid.New(), Key: "crmcopy"}

	src, more, err := l.importSource(context.Background(), app, platform.ImportSource{Content: testBundle(t)}, user)
	require.NoError(t, err)
	assert.Nil(t, more, "v1 导出包没有数据")
	assert.Contains(t, src, "apiVersion: new.example.com/v1")
	assert.Contains(t, src, "name: crmcopy")

	src, more, err = l.importSource(context.Background(), app, platform.ImportSource{FileID: "crm/" + fid.String()}, user)
	require.NoError(t, err, "fileId 为 <应用 key>/<文件 ID>（导出任务结果中的 fileId）")
	assert.Contains(t, src, "name: crmcopy")
	assert.Nil(t, more)

	// v2 导出包（.zeokeel.tar.zst）：DSL 改写后建库，数据由 app.import_data 任务从同一文件导入。
	fs.content = testBundleV2(t)
	src, more, err = l.importSource(context.Background(), app, platform.ImportSource{FileID: "crm/" + fid.String()}, user)
	require.NoError(t, err)
	assert.Contains(t, src, "apiVersion: new.example.com/v1")
	assert.Contains(t, src, "name: crmcopy")
	require.NotNil(t, more)
	assert.Equal(t, importDataPayload{App: "crmcopy", CreatedBy: user, SourceApp: "crm", FileID: fid.String()}, *more)
	fs.content = testBundle(t)

	for _, s := range []platform.ImportSource{{Content: "{}"}, {FileID: "nope"}, {FileID: "crm/" + uuid.NewString()}} {
		_, _, err := l.importSource(context.Background(), app, s, user)
		code := contract.AsError(err).Code
		assert.Contains(t, []contract.Code{contract.CodeValidationFailed, contract.CodeNotFound}, code, "%+v: %v", s, err)
	}
	_, _, err = appLifecycle{apiGroup: "g.example.com"}.importSource(context.Background(), app, platform.ImportSource{FileID: "crm/" + fid.String()}, user)
	assert.Equal(t, contract.CodeUnavailable, contract.AsError(err).Code, "没有文件存储时按文件导入不可用")
}

func testBundleV2(t *testing.T) string {
	var buf bytes.Buffer
	w, err := bundle.NewWriter(&buf)
	require.NoError(t, err)
	require.NoError(t, w.WriteHead(bundle.NewManifest("crm", "CRM", "old.example.com", 1, time.Now(), nil), bundleDSL))
	require.NoError(t, w.Close())
	return buf.String()
}

func TestExportJobResultV2(t *testing.T) {
	m := bundle.NewManifest("crm", "CRM", "g.example.com", 2, time.Now(), nil)
	v1 := bundle.New("crm", "CRM", "g.example.com", 2, bundleDSL, time.Now())
	var out map[string]any
	require.NoError(t, json.Unmarshal(exportJobResultV2(m, v1, 1234, "crm/f1", "abc"), &out))
	assert.Equal(t, bundle.FormatV2, out["format"])
	assert.Equal(t, "crm/f1", out["fileId"])
	assert.Equal(t, "abc", out["sha256"])
	assert.EqualValues(t, 1234, out["bytes"])
	assert.EqualValues(t, 2, out["versionNo"])
	raw, _ := bundle.Encode(v1)
	assert.Equal(t, string(raw), out["content"], "content 为只含 DSL 的 v1 兼容包")
}

func TestExportJobResult(t *testing.T) {
	b := bundle.New("crm", "CRM", "g.example.com", 2, bundleDSL, time.Now())
	raw, _ := bundle.Encode(b)
	var out map[string]any
	require.NoError(t, json.Unmarshal(exportJobResult(b, raw, "crm/f1"), &out))
	assert.Equal(t, bundle.Format, out["format"])
	assert.Equal(t, "crm/f1", out["fileId"])
	assert.Equal(t, string(raw), out["content"], "小导出包随结果返回，可直接用于 platform.app.import 的 content")
	assert.EqualValues(t, len(raw), out["bytes"])
	big := make([]byte, maxInlineExportBytes+1)
	out = map[string]any{}
	require.NoError(t, json.Unmarshal(exportJobResult(b, big, ""), &out))
	assert.NotContains(t, out, "content", "超过任务结果上限时只给 fileId")
}

// fakeDraftImporter 记录升级导入交给 schema 的 DSL。
type fakeDraftImporter struct {
	key     string
	src     string
	replace bool
}

func (f *fakeDraftImporter) ImportDraft(_ context.Context, key string, src []byte, _ uuid.UUID, replace bool) (*schema.ReleaseResult, error) {
	f.key, f.src, f.replace = key, string(src), replace
	return &schema.ReleaseResult{Draft: &schema.SaveResult{ContentHash: "h"}, TrashDays: 30}, nil
}

// 升级导入（ADR-097）：导出包改写为本部署组名与目标应用 key 后交给 schema 存为草稿；v2 导出包的数据不导入。
func TestImportDraftBridge(t *testing.T) {
	user, fid := uuid.New(), uuid.New()
	fs := &fakeBundleFiles{app: "crm", id: fid, user: user, content: testBundleV2(t)}
	fd := &fakeDraftImporter{}
	l := appLifecycle{apiGroup: "new.example.com", files: func() bundleFiles { return fs }, drafts: func() draftImporter { return fd }}
	app := platform.AppRecord{ID: uuid.New(), Key: "crmprod"}

	out, err := l.ImportDraft(context.Background(), app, platform.ImportSource{Content: testBundle(t)}, user, true)
	require.NoError(t, err)
	assert.Equal(t, 30, out.(*schema.ReleaseResult).TrashDays)
	assert.Equal(t, "crmprod", fd.key)
	assert.True(t, fd.replace)
	assert.Contains(t, fd.src, "apiVersion: new.example.com/v1")
	assert.Contains(t, fd.src, "name: crmprod")

	_, err = l.ImportDraft(context.Background(), app, platform.ImportSource{FileID: "crm/" + fid.String()}, user, false)
	require.NoError(t, err, "v2 导出包只取 DSL")
	assert.Contains(t, fd.src, "name: crmprod")

	_, err = appLifecycle{apiGroup: "g"}.ImportDraft(context.Background(), app, platform.ImportSource{Content: testBundle(t)}, user, false)
	assert.Equal(t, contract.CodeUnavailable, contract.AsError(err).Code, "未注入 schema 时不可用")
}
