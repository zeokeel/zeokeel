package schema_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zeokeel/zeokeel/internal/schema"
	"github.com/zeokeel/zeokeel/internal/schema/sysdb"
	"github.com/zeokeel/zeokeel/internal/store"
	"github.com/zeokeel/zeokeel/internal/store/storetest"
)

const oldRoleSrc = `apiVersion: zeokeel.com/v1alpha1  # 旧版本
kind: Role
metadata:
  name: sales
  id: rol_01JF8Z6X3T8ZK4MNT9Q2W7E4R5
spec: {}
`

// TestConvertStoredDSL：zeokeel upgrade 把已发布与草稿中的旧版 DSL 转换为存储版本，并作为普通 DSL 版本发布
// （新快照沿用物理模型、current_state 指向新版本；草稿基于新版本）。第 5.2.2、15.4 节。重复执行无副作用；dryRun 不修改。
func TestConvertStoredDSL(t *testing.T) {
	if testing.Short() {
		t.Skip("集成测试")
	}
	env := storetest.New(t)
	key := env.NewApp(t)
	n, _ := store.AppNamesFor(key)
	ctx := context.Background()
	now := time.Date(2026, 12, 11, 0, 0, 0, 0, time.UTC)
	tx := func(fn func(ctx context.Context, tx pgx.Tx) error) {
		t.Helper()
		require.NoError(t, store.MigratorTx(ctx, env.Migrator, store.MigratorTxOptions{Role: store.RoleMigrator}, fn))
	}
	tx(func(ctx context.Context, tx pgx.Tx) error {
		if err := sysdb.CreateSystemTables(ctx, tx, key, now); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "SET LOCAL ROLE "+n.MigratorRole); err != nil {
			return err
		}
		content := `{"resources":[{"apiVersion":"zeokeel.com/v1alpha1","kind":"Role","metadata":{"name":"sales","id":"rol_01JF8Z6X3T8ZK4MNT9Q2W7E4R5"},"spec":{}}]}`
		src, _ := json.Marshal(map[string]string{"rol_01JF8Z6X3T8ZK4MNT9Q2W7E4R5": oldRoleSrc})
		for _, row := range []struct {
			no     any
			status string
		}{{1, "published"}, {nil, "draft"}} {
			if _, err := tx.Exec(ctx, `INSERT INTO `+n.SysSchema+`.dsl_version (id, version_no, parent_no, status, content, sources, content_hash,
  created_by, created_at, updated_by, updated_at) VALUES ($1, $2, $3, $4, $5, $6, 'h', $7, $8, $7, $8)`,
				uuid.New(), row.no, map[bool]any{true: nil, false: 1}[row.status == "published"], row.status, content, src, store.SystemUserID, now); err != nil {
				return err
			}
		}
		_, err := tx.Exec(ctx, `UPDATE `+n.SysSchema+`.current_state SET published_version_no = 1`)
		return err
	})

	convert := func(dry bool) *schema.StorageConversion {
		var res *schema.StorageConversion
		tx(func(ctx context.Context, tx pgx.Tx) error {
			var err error
			res, err = schema.ConvertStoredDSL(ctx, tx, key, dry, now)
			return err
		})
		return res
	}
	state := func() (snap int64, ver int) {
		tx(func(ctx context.Context, tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, "SET LOCAL ROLE "+n.MigratorRole); err != nil {
				return err
			}
			return tx.QueryRow(ctx, `SELECT snapshot_no, published_version_no FROM `+n.SysSchema+`.current_state`).Scan(&snap, &ver)
		})
		return
	}

	res := convert(true)
	assert.True(t, res.Published && res.Draft, "%+v", res)
	snap, ver := state()
	assert.Equal(t, int64(0), snap, "dryRun 不修改")
	assert.Equal(t, 1, ver)

	res = convert(false)
	assert.Equal(t, &schema.StorageConversion{Published: true, VersionNo: 2, SnapshotNo: 1, Draft: true}, res)
	snap, ver = state()
	assert.Equal(t, int64(1), snap)
	assert.Equal(t, 2, ver)

	tx(func(ctx context.Context, tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SET LOCAL ROLE "+n.MigratorRole); err != nil {
			return err
		}
		old, err := sysdb.GetVersion(ctx, tx, n, 1)
		require.NoError(t, err)
		assert.Equal(t, "superseded", old.Status)
		for _, v := range []*sysdb.Version{must(sysdb.GetVersion(ctx, tx, n, 2)), must(sysdb.GetDraft(ctx, tx, n))} {
			src := v.Sources["rol_01JF8Z6X3T8ZK4MNT9Q2W7E4R5"]
			assert.Contains(t, src, "apiVersion: zeokeel.com/v1  # 旧版本\n")
			assert.Contains(t, string(v.Content), `"zeokeel.com/v1"`)
			assert.False(t, strings.Contains(string(v.Content), "v1alpha1"))
			assert.Len(t, v.ContentHash, 64)
		}
		// 逐资源行随转换同步（ADR-511）。
		var stale int
		require.NoError(t, tx.QueryRow(ctx, `SELECT count(*) FROM `+n.SysSchema+`.dsl_version
  WHERE status IN ('draft', 'published') AND resources_hash IS DISTINCT FROM md5(sources::text)`).Scan(&stale))
		assert.Equal(t, 0, stale, "转换后逐资源行应与 sources 一致")
		pub := must(sysdb.GetVersion(ctx, tx, n, 2))
		assert.Equal(t, "published", pub.Status)
		assert.Equal(t, 1, *pub.ParentNo)
		d := must(sysdb.GetDraft(ctx, tx, n))
		assert.Equal(t, 2, *d.ParentNo, "草稿改为基于新版本")
		assert.Equal(t, pub.ContentHash, d.ContentHash)
		s, err := sysdb.GetSnapshot(ctx, tx, n, 1)
		require.NoError(t, err)
		assert.Equal(t, "publish", s.Reason)
		assert.Equal(t, 2, *s.DSLVersionNo)
		s0, err := sysdb.GetSnapshot(ctx, tx, n, 0)
		require.NoError(t, err)
		assert.JSONEq(t, string(s0.Model), string(s.Model), "物理模型不变")
		return nil
	})

	// 重复执行无副作用
	assert.Equal(t, &schema.StorageConversion{}, convert(false))
	snap, ver = state()
	assert.Equal(t, int64(1), snap)
	assert.Equal(t, 2, ver)
}

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}
