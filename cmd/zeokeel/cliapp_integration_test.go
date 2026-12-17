package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zeokeel/zeokeel/internal/config"
	"github.com/zeokeel/zeokeel/internal/files"
	"github.com/zeokeel/zeokeel/internal/schema"
	"github.com/zeokeel/zeokeel/internal/schema/bundle"
	"github.com/zeokeel/zeokeel/internal/schema/dsl"
	"github.com/zeokeel/zeokeel/internal/store"
)

// cliSchema 返回连接测试部署的 schema 服务与关闭函数（测试中代替 worker 执行建库任务）。
func cliSchema(t *testing.T, d *testDeploy) *schema.Service {
	t.Helper()
	ctx := context.Background()
	cfg, err := config.Load(config.Options{File: d.configPath, Environ: []string{}})
	require.NoError(t, err)
	pools, err := openConfigPools(ctx, cfg, "cli-test")
	require.NoError(t, err)
	t.Cleanup(pools.Close)
	return schema.New(schema.Deps{Runtime: pools.Runtime, Migrator: pools.Migrator, LockConn: pools.ConnectMigratorLock, APIGroup: testAPIGroup, Features: dsl.FeaturesAll})
}

// provisionCRM 登记应用 key 并以 crm 模板直接执行建库（第 6.19.1 节）。
func provisionCRM(t *testing.T, d *testDeploy, key string) {
	t.Helper()
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, d.superDSN)
	require.NoError(t, err)
	defer conn.Close(ctx)
	_, err = conn.Exec(ctx, `INSERT INTO platform.app (id, key, name, status, storage_mode, created_by, created_at)
VALUES ($1, $2, $3, 'provisioning', 'schema', $4, now())`, uuid.Must(uuid.NewV7()), key, key+" 名称", store.SystemUserID)
	require.NoError(t, err)
	src, err := templateSource("crm", key, testAPIGroup)
	require.NoError(t, err)
	require.NoError(t, cliSchema(t, d).Provision(ctx, key, uuid.MustParse(store.SystemUserID), string(src)))
}

func TestDSLSchemaCommand(t *testing.T) {
	d := sharedDeploy(t)
	out := filepath.Join(t.TempDir(), "schemas")
	stdout, err := runCmd(t, cliDeps(), "dsl", "schema", "--config", d.configPath, "--out", out)
	require.NoError(t, err, stdout)
	b, err := os.ReadFile(filepath.Join(out, "application.schema.json"))
	require.NoError(t, err)
	assert.Contains(t, string(b), testAPIGroup, "按本部署的 API 组名生成")
}

func TestDSLExport_AppExportImport(t *testing.T) {
	d := sharedDeploy(t)
	ctx := context.Background()
	src, dst := uniqueKey("cliexp"), uniqueKey("climp")
	provisionCRM(t, d, src)

	// dsl export：目录格式，原始文本（含稳定 ID），可再次离线校验。
	dir := filepath.Join(t.TempDir(), "dsl")
	stdout, err := runCmd(t, cliDeps(), "dsl", "export", src, "--config", d.configPath, "--out", dir)
	require.NoError(t, err, stdout)
	app, err := os.ReadFile(filepath.Join(dir, "application.yaml"))
	require.NoError(t, err)
	assert.Contains(t, string(app), "id: app_")
	assert.Contains(t, string(app), "name: "+src)
	_, err = os.Stat(filepath.Join(dir, "objects", "customer.yaml"))
	require.NoError(t, err)
	stdout, err = runCmd(t, nil, "dsl", "validate", dir, "--api-group", testAPIGroup)
	require.NoError(t, err, stdout)

	_, err = runCmd(t, cliDeps(), "dsl", "export", "nosuchapp", "--config", d.configPath, "--out", filepath.Join(t.TempDir(), "x"))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "nosuchapp")

	// v1 导出包（只含 DSL）仍可导入。
	v1, err := cliSchema(t, d).ExportBundle(ctx, src, src+" 名称")
	require.NoError(t, err)
	raw, err := bundle.Encode(v1)
	require.NoError(t, err)
	pkg := filepath.Join(t.TempDir(), "cliexp.zeokeel.json")
	require.NoError(t, os.WriteFile(pkg, raw, 0o600))

	// app import：登记新应用并入队建库任务（由 worker 执行，这里直接执行任务）。
	stdout, err = runCmd(t, cliDeps(), "app", "import", pkg, "--key", dst, "--admin", d.adminUser, "--config", d.configPath)
	require.NoError(t, err, stdout)
	assert.Contains(t, stdout, dst)
	var payload []byte
	var status string
	conn, err := pgx.Connect(ctx, d.superDSN)
	require.NoError(t, err)
	defer conn.Close(ctx)
	require.NoError(t, conn.QueryRow(ctx, `SELECT a.status, j.payload FROM platform.app a JOIN platform.job j ON j.app_key = a.key
WHERE a.key = $2 AND j.kind = $1`, schema.ProvisionJobKind, dst).Scan(&status, &payload))
	assert.Equal(t, "provisioning", status)
	var p schema.ProvisionPayload
	require.NoError(t, json.Unmarshal(payload, &p))
	assert.Contains(t, p.Template, "name: "+dst, "应用 key 已改写")
	require.NoError(t, cliSchema(t, d).HandleProvisionJob(ctx, payload))
	require.NoError(t, conn.QueryRow(ctx, `SELECT status FROM platform.app WHERE key = $1`, dst).Scan(&status))
	assert.Equal(t, "active", status)

	// 导入的应用与来源应用的 DSL 资源一致（稳定 ID 保留）。
	dir2 := filepath.Join(t.TempDir(), "dsl2")
	_, err = runCmd(t, cliDeps(), "dsl", "export", dst, "--config", d.configPath, "--out", dir2)
	require.NoError(t, err)
	c1, _ := os.ReadFile(filepath.Join(dir, "objects", "customer.yaml"))
	c2, _ := os.ReadFile(filepath.Join(dir2, "objects", "customer.yaml"))
	assert.Equal(t, string(c1), string(c2))

	// 省略 --key 时用导出包中的 key：已被使用时报错。
	_, err = runCmd(t, cliDeps(), "app", "import", pkg, "--admin", d.adminUser, "--config", d.configPath)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "已被使用")

	// 无效导出包。
	bad := filepath.Join(t.TempDir(), "bad.json")
	require.NoError(t, os.WriteFile(bad, []byte(`{"format":"nope"}`), 0o600))
	_, err = runCmd(t, cliDeps(), "app", "import", bad, "--key", uniqueKey("clibad"), "--admin", d.adminUser, "--config", d.configPath)
	require.Error(t, err)
	assert.True(t, strings.Contains(err.Error(), "格式") || strings.Contains(err.Error(), "format"), err.Error())
}

// app import 的 v2 导出包：以只含 DSL 的兼容包执行 platform.app.import（登记应用、入队建库），把导出包暂存到新应用的
// 附件存储，并入队 app.import_data（建库完成后由 worker 导入数据与附件）。
func TestAppImportV2_StagesBundle(t *testing.T) {
	d := sharedDeploy(t)
	ctx := context.Background()
	src, dst, noAdmin, badAdmin := uniqueKey("cliv2src"), uniqueKey("cliv2dst"), uniqueKey("cliv2y"), uniqueKey("cliv2x")
	provisionCRM(t, d, src)
	v1, err := cliSchema(t, d).ExportBundle(ctx, src, "来源")
	require.NoError(t, err)
	var buf bytes.Buffer
	w, err := bundle.NewWriter(&buf)
	require.NoError(t, err)
	require.NoError(t, w.WriteHead(bundle.NewManifest(src, "来源", testAPIGroup, v1.VersionNo, time.Now(), nil), v1.DSL))
	require.NoError(t, w.Close())
	pkg := filepath.Join(t.TempDir(), "src.zeokeel.tar.zst")
	require.NoError(t, os.WriteFile(pkg, buf.Bytes(), 0o600))

	// 必须指定 --admin：否则导入的应用没有管理员，没人能访问。
	_, err = runCmd(t, cliDeps(), "app", "import", pkg, "--key", noAdmin, "--config", d.configPath)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "--admin")

	// --admin 指定的用户成为新应用的管理员（建库任务以其身份执行）；不存在时报错，不登记应用。
	_, err = runCmd(t, cliDeps(), "app", "import", pkg, "--key", badAdmin, "--admin", "nosuchuser", "--config", d.configPath)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "nosuchuser")

	stdout, err := runCmd(t, cliDeps(), "app", "import", pkg, "--key", dst, "--admin", d.adminUser, "--config", d.configPath)
	require.NoError(t, err, stdout)
	conn, err := pgx.Connect(ctx, d.superDSN)
	require.NoError(t, err)
	defer conn.Close(ctx)
	var n int
	require.NoError(t, conn.QueryRow(ctx, `SELECT count(*) FROM platform.app WHERE key IN ($1, $2)`, badAdmin, noAdmin).Scan(&n))
	assert.Zero(t, n)
	var name string
	require.NoError(t, conn.QueryRow(ctx, `SELECT name FROM platform.app WHERE key = $1`, dst).Scan(&name))
	assert.Equal(t, "来源", name)
	var payload []byte
	require.NoError(t, conn.QueryRow(ctx, `SELECT payload FROM platform.job WHERE kind = $1 AND app_key = $2`, importDataJobKind, dst).Scan(&payload))
	var p importDataPayload
	require.NoError(t, json.Unmarshal(payload, &p))
	assert.Equal(t, dst, p.App)
	assert.Equal(t, shaHex(buf.Bytes()), p.Blob)
	st, err := files.NewLocalStore(filepath.Join(d.dir, "files"))
	require.NoError(t, err)
	rc, err := st.Open(ctx, files.ObjectKey{App: dst, SHA256: p.Blob})
	require.NoError(t, err, "导出包暂存在新应用的附件存储中")
	staged, _ := io.ReadAll(rc)
	rc.Close()
	assert.Equal(t, buf.Bytes(), staged)
	assert.Contains(t, stdout, dst)
}

// app export：执行 platform.app.export，等待导出任务完成后把结果文件（v2 导出包）从附件存储复制到 --out 并校验哈希。
func TestAppExport_WaitsForJobAndCopiesFile(t *testing.T) {
	d := sharedDeploy(t)
	ctx := context.Background()
	key := uniqueKey("cliexp2")
	provisionCRM(t, d, key)
	content := []byte("pretend this is a tar.zst")
	sum := shaHex(content)
	st, err := files.NewLocalStore(filepath.Join(d.dir, "files"))
	require.NoError(t, err)
	require.NoError(t, st.Put(ctx, files.ObjectKey{App: key, SHA256: sum}, bytes.NewReader(content), int64(len(content))))

	conn, err := pgx.Connect(ctx, d.superDSN)
	require.NoError(t, err)
	defer conn.Close(ctx)
	// 模拟 worker：导出任务出现后写入成功结果。
	done := make(chan error, 1)
	go func() {
		deadline := time.Now().Add(30 * time.Second)
		for time.Now().Before(deadline) {
			res, _ := json.Marshal(map[string]any{"format": bundle.FormatV2, "fileId": key + "/" + uuid.NewString(), "sha256": sum, "bytes": len(content)})
			tag, err := conn.Exec(ctx, `UPDATE platform.job SET status = 'succeeded', result = $1, finished_at = now()
WHERE kind = $2 AND app_key = $3 AND status = 'queued'`, res, schema.ExportJobKind, key)
			if err != nil {
				done <- err
				return
			}
			if tag.RowsAffected() > 0 {
				done <- nil
				return
			}
			time.Sleep(200 * time.Millisecond)
		}
		done <- errors.New("没有出现导出任务")
	}()
	out := filepath.Join(t.TempDir(), "cliexp2.zeokeel.tar.zst")
	stdout, err := runCmd(t, cliDeps(), "app", "export", key, "--config", d.configPath, "--out", out)
	require.NoError(t, <-done)
	require.NoError(t, err, stdout)
	got, err := os.ReadFile(out)
	require.NoError(t, err)
	assert.Equal(t, content, got)
}
