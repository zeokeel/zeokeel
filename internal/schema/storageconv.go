package schema

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/schema/dsl"
	"github.com/zeokeel/zeokeel/internal/schema/sysdb"
	"github.com/zeokeel/zeokeel/internal/store"
)

// StorageConversion 是一次 DSL 存储版本转换的结果。
type StorageConversion struct {
	Published  bool   // 已发布版本含旧版资源（dryRun 时为 "将转换"）
	VersionNo  int    // 新发布的 DSL 版本号（dryRun 时为 0）
	SnapshotNo int64  // 新快照号（dryRun 时为 0）
	Draft      bool   // 草稿含旧版资源
	Skipped    string // 非空时未转换的原因（有进行中的迁移）
}

// ConvertStoredDSL 把应用已发布版本与草稿中的旧版 DSL 转换为存储版本（zeokeel upgrade，第 5.2.2、15.4 节）。
// 已发布版本作为普通 DSL 版本重新发布：写入新版本（parent = 原版本）、原版本置为 superseded、
// 写入沿用当前物理模型的新快照（reason = publish，不涉及 DDL，不建迁移）、更新 current_state 并 NOTIFY dsl_published；
// 草稿就地转换，原先基于旧发布版本的草稿改为基于新版本。tx 为迁移器事务（会 SET LOCAL ROLE 为应用 migrator）。
// 有进行中的迁移时跳过（Skipped）。已是存储版本时什么也不做。dryRun 只报告。
func ConvertStoredDSL(ctx context.Context, tx pgx.Tx, key string, dryRun bool, now time.Time) (*StorageConversion, error) {
	n, err := store.AppNamesFor(key)
	if err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx, "SET LOCAL ROLE "+pgx.Identifier{n.MigratorRole}.Sanitize()); err != nil {
		return nil, fmt.Errorf("切换到 %s: %w", n.MigratorRole, err)
	}
	st, err := sysdb.LockState(ctx, tx, n)
	if err != nil {
		return nil, err
	}
	res := &StorageConversion{}
	var pub *sysdb.Version
	var pubConv *convertedVersion
	if st.PublishedVersionNo != nil {
		if pub, err = sysdb.GetVersion(ctx, tx, n, *st.PublishedVersionNo); err != nil {
			return nil, err
		}
		if pubConv, err = convertSources(pub.Sources); err != nil {
			return nil, fmt.Errorf("转换已发布版本 %d: %w", *st.PublishedVersionNo, err)
		}
		res.Published = pubConv != nil
	}
	draft, err := sysdb.GetDraft(ctx, tx, n)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return nil, err
	}
	var draftConv *convertedVersion
	if draft != nil {
		if draftConv, err = convertSources(draft.Sources); err != nil {
			return nil, fmt.Errorf("转换草稿: %w", err)
		}
		res.Draft = draftConv != nil
	}
	if !res.Published && !res.Draft {
		return res, nil
	}
	if st.OpenMigrationID != nil {
		res.Skipped = "有进行中的迁移 " + *st.OpenMigrationID
		return res, nil
	}
	if dryRun {
		return res, nil
	}
	sys := pgx.Identifier{n.SysSchema}.Sanitize()
	if pubConv != nil {
		snap, err := sysdb.GetSnapshot(ctx, tx, n, st.SnapshotNo)
		if err != nil {
			return nil, err
		}
		res.VersionNo, res.SnapshotNo = *st.PublishedVersionNo+1, st.SnapshotNo+1
		if _, err := tx.Exec(ctx, `UPDATE `+sys+`.dsl_version SET status = 'superseded' WHERE status = 'published'`); err != nil {
			return nil, err
		}
		sysUser := uuid.MustParse(store.SystemUserID)
		vid := uuid.Must(uuid.NewV7())
		if _, err := tx.Exec(ctx, `INSERT INTO `+sys+`.dsl_version (id, version_no, parent_no, status, content, sources, content_hash,
  created_by, created_at, updated_by, updated_at, published_by, published_at)
VALUES ($1, $2, $3, 'published', $4, $5, $6, $7, $8, $7, $8, $7, $8)`, vid, res.VersionNo, *st.PublishedVersionNo,
			pubConv.content, pubConv.sources, pubConv.hash, sysUser, now); err != nil {
			return nil, fmt.Errorf("写入 DSL 版本: %w", err)
		}
		if err := sysdb.SyncResources(ctx, tx, n, vid); err != nil {
			return nil, err
		}
		if err := sysdb.InsertSnapshot(ctx, tx, n, &sysdb.Snapshot{No: res.SnapshotNo, DSLVersionNo: &res.VersionNo, Reason: "publish",
			Model: snap.Model, CreatedAt: now}); err != nil {
			return nil, err
		}
		if _, err := tx.Exec(ctx, `UPDATE `+sys+`.current_state SET snapshot_no = $1, published_version_no = $2, updated_at = $3`,
			res.SnapshotNo, res.VersionNo, now); err != nil {
			return nil, err
		}
		// 原先基于旧发布版本的草稿：内容等价，改为基于新版本（否则发布时会被判为过期，第 6.6.1 节）。
		if _, err := tx.Exec(ctx, `UPDATE `+sys+`.dsl_version SET parent_no = $1 WHERE status = 'draft' AND parent_no = $2`,
			res.VersionNo, *st.PublishedVersionNo); err != nil {
			return nil, err
		}
	}
	if draftConv != nil {
		var did uuid.UUID
		if err := tx.QueryRow(ctx, `UPDATE `+sys+`.dsl_version SET content = $1, sources = $2, content_hash = $3 WHERE status = 'draft' RETURNING id`,
			draftConv.content, draftConv.sources, draftConv.hash).Scan(&did); err != nil {
			return nil, fmt.Errorf("转换草稿: %w", err)
		}
		if err := sysdb.SyncResources(ctx, tx, n, did); err != nil {
			return nil, err
		}
	}
	if pubConv != nil {
		if err := store.NotifyEvent(ctx, tx, store.Event{Type: store.EventDSLPublished, App: key, Snapshot: res.SnapshotNo}); err != nil {
			return nil, err
		}
	}
	return res, nil
}

type convertedVersion struct {
	content []byte
	sources map[string]string
	hash    string
}

// convertSources 把每个资源的原始文本转换为存储版本，重建规范化内容与哈希；全部已是存储版本时返回 nil。
func convertSources(src map[string]string) (*convertedVersion, error) {
	ids := make([]string, 0, len(src))
	for id := range src {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	out := map[string]string{}
	var docs []*dsl.Document
	changed := false
	for _, id := range ids {
		b, ch, ds := dsl.ConvertVersion([]byte(src[id]), dsl.StorageVersion)
		if ds.HasErrors() {
			return nil, fmt.Errorf("资源 %s: %w", id, ds.Errors())
		}
		changed = changed || ch
		d, ds := dsl.Parse(b)
		if ds.HasErrors() {
			return nil, fmt.Errorf("资源 %s: %w", id, ds.Errors())
		}
		docs = append(docs, d...)
		out[id] = string(b)
	}
	if !changed {
		return nil, nil
	}
	content := dsl.Content(docs)
	if !json.Valid(content) {
		return nil, errors.New("转换后的内容不是合法 JSON")
	}
	sum := sha256.Sum256(content)
	return &convertedVersion{content: content, sources: out, hash: hex.EncodeToString(sum[:])}, nil
}
