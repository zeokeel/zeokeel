package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/data"
	"github.com/zeokeel/zeokeel/internal/data/model"
	"github.com/zeokeel/zeokeel/internal/files"
	"github.com/zeokeel/zeokeel/internal/platform"
	"github.com/zeokeel/zeokeel/internal/schema/bundle"
)

// 应用导出包 v2（.zeokeel.tar.zst，第 15.2 节）的组装与导入：DSL 来自 schema，数据表来自 data，附件来自 files。
// 导出任务（app.export）、数据导入任务（app.import_data）与 CLI 共用 appBundler。

// tableImporter 是 data.Importer 的抽象（测试可替换）。
type tableImporter interface {
	Table(ctx context.Context, t data.BundleTable, r io.Reader) error
	Tx() pgx.Tx
}

// bundleData 由 *data.Service 经 dataBundleAdapter 实现。
type bundleData interface {
	ExportTables(ctx context.Context, app *model.App, open func(data.BundleTable) (io.Writer, error)) error
	ImportTables(ctx context.Context, app *model.App, opts data.ImportOptions, fn func(context.Context, tableImporter) error) error
}

type dataBundleAdapter struct{ s *data.Service }

func (a dataBundleAdapter) ExportTables(ctx context.Context, app *model.App, open func(data.BundleTable) (io.Writer, error)) error {
	return a.s.ExportTables(ctx, app, open)
}

func (a dataBundleAdapter) ImportTables(ctx context.Context, app *model.App, opts data.ImportOptions, fn func(context.Context, tableImporter) error) error {
	return a.s.ImportTables(ctx, app, opts, func(ctx context.Context, im *data.Importer) error { return fn(ctx, im) })
}

// bundleObjects 由 *files.Service 实现。
type bundleObjects interface {
	BundleFiles(ctx context.Context, app string) ([]files.BundleFile, error)
	OpenObject(ctx context.Context, app, sha string) (io.ReadCloser, error)
	PutObject(ctx context.Context, app, sha string, size int64, body io.Reader) error
	InsertFile(ctx context.Context, tx pgx.Tx, app string, f files.BundleFile) error
}

type appBundler struct {
	data  bundleData
	files bundleObjects // 为 nil 时导出不含附件，导入含附件的包时报错
	model func(ctx context.Context, app string) (*model.App, error)
	// dsl 返回应用当前发布版本的 v1 导出包（schema.Service.ExportBundle）。
	dsl func(ctx context.Context, key, name string) (*bundle.Bundle, error)
	// knownUsers 返回本部署存在的用户；为 nil 时视为全部存在。
	knownUsers func(ctx context.Context, ids []uuid.UUID) (map[uuid.UUID]bool, error)
	tempDir    string
}

// importStats 是导入结果。
type importStats struct {
	Tables int   `json:"tables"`
	Rows   int64 `json:"rows"`
	Files  int   `json:"files"`
}

type spooled struct {
	entry bundle.Entry
	path  string
	size  int64
}

// Export 生成应用 key 的 v2 导出包写入 w，返回清单与 v1 视图（只含 DSL，供 content 导入兼容）。
// 先在一个快照中导出数据表，再读取附件元数据（附件晚于数据读取，保证数据引用的文件都在包中）。
func (b appBundler) Export(ctx context.Context, key, name string, w io.Writer) (*bundle.Manifest, *bundle.Bundle, error) {
	v1, err := b.dsl(ctx, key, name)
	if err != nil {
		return nil, nil, err
	}
	app, err := b.model(ctx, key)
	if err != nil {
		return nil, nil, err
	}
	dir, err := os.MkdirTemp(b.tempDir, "zeokeel-bundle-*")
	if err != nil {
		return nil, nil, fmt.Errorf("创建临时目录: %w", err)
	}
	defer os.RemoveAll(dir)

	var tables []*spooled
	var cur *os.File
	closeCur := func() error {
		if cur == nil {
			return nil
		}
		err := cur.Close()
		cur = nil
		return err
	}
	err = b.data.ExportTables(ctx, app, func(t data.BundleTable) (io.Writer, error) {
		if err := closeCur(); err != nil {
			return nil, err
		}
		e := bundle.Entry{Kind: t.Kind, ObjectID: t.ObjectID, FieldID: t.FieldID, Name: t.Name}
		switch t.Kind {
		case data.BundleKindTable:
			e.Path = fmt.Sprintf("tables/%03d-%s.jsonl", len(tables), t.ObjectID)
		case data.BundleKindM2M:
			e.Path = fmt.Sprintf("m2m/%03d-%s-%s.jsonl", len(tables), t.ObjectID, t.FieldID)
		default:
			e.Path = fmt.Sprintf("%s-%03d.jsonl", t.Kind, len(tables))
		}
		f, err := os.Create(filepath.Join(dir, fmt.Sprintf("t%03d", len(tables))))
		if err != nil {
			return nil, fmt.Errorf("创建临时文件: %w", err)
		}
		cur = f
		tables = append(tables, &spooled{entry: e, path: f.Name()})
		return f, nil
	})
	if cerr := closeCur(); err == nil {
		err = cerr
	}
	if err != nil {
		return nil, nil, err
	}
	for _, s := range tables {
		n, rows, err := countLines(s.path)
		if err != nil {
			return nil, nil, err
		}
		s.size, s.entry.Rows = n, rows
	}

	var list []files.BundleFile
	if b.files != nil {
		if list, err = b.files.BundleFiles(ctx, key); err != nil {
			return nil, nil, err
		}
	}
	var fbuf bytes.Buffer
	enc := json.NewEncoder(&fbuf)
	enc.SetEscapeHTML(false)
	blobs := map[string]int64{}
	var shas []string
	for _, f := range list {
		if err := enc.Encode(f); err != nil {
			return nil, nil, err
		}
		if _, ok := blobs[f.SHA256]; !ok {
			blobs[f.SHA256] = f.Size
			shas = append(shas, f.SHA256)
		}
	}
	entries := []bundle.Entry{{Path: "files.jsonl", Kind: bundle.EntryFiles, Rows: int64(len(list))}}
	for _, sha := range shas {
		entries = append(entries, bundle.Entry{Path: "blobs/" + sha, Kind: bundle.EntryBlob, SHA256: sha})
	}
	for _, s := range tables {
		entries = append(entries, s.entry)
	}
	m := bundle.NewManifest(key, name, v1.APIGroup, v1.VersionNo, v1.ExportedAt, entries)

	bw, err := bundle.NewWriter(w)
	if err != nil {
		return nil, nil, err
	}
	if err := bw.WriteHead(m, v1.DSL); err != nil {
		return nil, nil, err
	}
	if err := bw.Add("files.jsonl", int64(fbuf.Len()), &fbuf); err != nil {
		return nil, nil, err
	}
	for _, sha := range shas {
		rc, err := b.files.OpenObject(ctx, key, sha)
		if err != nil {
			return nil, nil, err
		}
		err = bw.Add("blobs/"+sha, blobs[sha], rc)
		rc.Close()
		if err != nil {
			return nil, nil, err
		}
	}
	for _, s := range tables {
		f, err := os.Open(s.path)
		if err != nil {
			return nil, nil, fmt.Errorf("读取临时文件: %w", err)
		}
		err = bw.Add(s.entry.Path, s.size, f)
		f.Close()
		if err != nil {
			return nil, nil, err
		}
	}
	if err := bw.Close(); err != nil {
		return nil, nil, err
	}
	return m, v1, nil
}

func countLines(path string) (size, lines int64, err error) {
	f, err := os.Open(path)
	if err != nil {
		return 0, 0, fmt.Errorf("读取临时文件: %w", err)
	}
	defer f.Close()
	buf := make([]byte, 64<<10)
	for {
		n, err := f.Read(buf)
		size += int64(n)
		lines += int64(bytes.Count(buf[:n], []byte{'\n'}))
		if errors.Is(err, io.EOF) {
			return size, lines, nil
		}
		if err != nil {
			return 0, 0, fmt.Errorf("读取临时文件: %w", err)
		}
	}
}

// Import 把 v2 导出包 r 中的数据与附件导入应用 key（应用已按包中的 DSL 建好且没有数据）。
// 全部数据表与附件元数据在一个迁移器事务中写入，失败时整体回滚（已写入存储的附件对象按内容寻址，可由清理回收）。
func (b appBundler) Import(ctx context.Context, key string, r io.Reader) (*importStats, error) {
	br, err := bundle.NewReader(r)
	if err != nil {
		return nil, err
	}
	defer br.Close()
	m, _, err := br.ReadHead()
	if err != nil {
		return nil, err
	}
	app, err := b.model(ctx, key)
	if err != nil {
		return nil, err
	}
	stats := &importStats{}
	err = b.data.ImportTables(ctx, app, data.ImportOptions{KnownUsers: b.known}, func(ctx context.Context, im tableImporter) error {
		bySHA := map[string][]files.BundleFile{}
		for {
			e, body, err := br.Next()
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				return err
			}
			switch e.Kind {
			case bundle.EntryFiles:
				list, err := decodeBundleFiles(body)
				if err != nil {
					return err
				}
				if len(list) > 0 && b.files == nil {
					return contract.Errorf(contract.CodeUnavailable, "文件存储未启用，无法导入附件")
				}
				if err := b.mapUploaders(ctx, list); err != nil {
					return err
				}
				for _, f := range list {
					bySHA[f.SHA256] = append(bySHA[f.SHA256], f)
				}
			case bundle.EntryBlob:
				fs := bySHA[e.SHA256]
				if len(fs) == 0 {
					return contract.Errorf(contract.CodeValidationFailed, "导出包中的附件内容 %s 没有对应的元数据", e.SHA256)
				}
				if err := b.files.PutObject(ctx, key, e.SHA256, fs[0].Size, body); err != nil {
					return err
				}
				for _, f := range fs {
					if err := b.files.InsertFile(ctx, im.Tx(), key, f); err != nil {
						return err
					}
					stats.Files++
				}
				delete(bySHA, e.SHA256)
			case bundle.EntryTable, bundle.EntryM2M, bundle.EntryCounter:
				cr := &lineCounter{r: body}
				if err := im.Table(ctx, data.BundleTable{Kind: e.Kind, ObjectID: e.ObjectID, FieldID: e.FieldID, Name: e.Name}, cr); err != nil {
					return err
				}
				stats.Tables++
				if e.Kind != bundle.EntryCounter {
					stats.Rows += cr.lines
				}
			default:
				return contract.Errorf(contract.CodeValidationFailed, "导出包条目 %s 的种类 %q 不受支持", e.Path, e.Kind)
			}
		}
		for sha := range bySHA {
			return contract.Errorf(contract.CodeValidationFailed, "导出包缺少附件内容 %s", sha)
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("导入应用 %s（来自 %s）: %w", key, m.App.Key, err)
	}
	return stats, nil
}

func (b appBundler) known(ctx context.Context, ids []uuid.UUID) (map[uuid.UUID]bool, error) {
	if b.knownUsers == nil {
		out := make(map[uuid.UUID]bool, len(ids))
		for _, id := range ids {
			out[id] = true
		}
		return out, nil
	}
	return b.knownUsers(ctx, ids)
}

// mapUploaders 把不存在的上传者映射为 system 用户。
func (b appBundler) mapUploaders(ctx context.Context, list []files.BundleFile) error {
	var ids []uuid.UUID
	seen := map[uuid.UUID]bool{}
	for _, f := range list {
		if !seen[f.UploadedBy] {
			seen[f.UploadedBy] = true
			ids = append(ids, f.UploadedBy)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	known, err := b.known(ctx, ids)
	if err != nil {
		return fmt.Errorf("检查用户: %w", err)
	}
	for i := range list {
		if !known[list[i].UploadedBy] {
			list[i].UploadedBy = contract.SystemUserID
		}
	}
	return nil
}

func decodeBundleFiles(r io.Reader) ([]files.BundleFile, error) {
	var out []files.BundleFile
	br := bufio.NewReader(r)
	for {
		line, err := br.ReadBytes('\n')
		if len(bytes.TrimSpace(line)) > 0 {
			var f files.BundleFile
			if err := json.Unmarshal(line, &f); err != nil {
				return nil, contract.Errorf(contract.CodeValidationFailed, "导出包的附件元数据无效: %v", err)
			}
			out = append(out, f)
		}
		if errors.Is(err, io.EOF) {
			return out, nil
		}
		if err != nil {
			return nil, fmt.Errorf("读取附件元数据: %w", err)
		}
	}
}

// lineCounter 统计读过的行数。
type lineCounter struct {
	r     io.Reader
	lines int64
}

func (c *lineCounter) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.lines += int64(bytes.Count(p[:n], []byte{'\n'}))
	return n, err
}

// ---- app.import_data 任务 ----

const (
	importDataJobKind  = "app.import_data"
	importDataJobQueue = "import"
)

// importDataPayload 是 app.import_data 任务的参数：导出包来自来源应用中归属 CreatedBy 的文件（SourceApp + FileID），
// 或 CLI 暂存在新应用存储中的对象（Blob，导入后删除）。
type importDataPayload struct {
	App       string    `json:"app"`
	CreatedBy uuid.UUID `json:"createdBy"`
	SourceApp string    `json:"sourceApp,omitempty"`
	FileID    string    `json:"fileId,omitempty"`
	Blob      string    `json:"blob,omitempty"`
}

// importDataUniqueKey 让同一应用同时只有一个数据导入任务。
func importDataUniqueKey(app string) string { return importDataJobKind + ":" + app }

func (p importDataPayload) validate() error {
	if strings.TrimSpace(p.App) == "" || (p.Blob == "") == (p.FileID == "") {
		return errors.New("app.import_data 任务参数无效")
	}
	return nil
}

// 导入数据后的检索重建任务（队列 backfill）：逐条执行与 search.index 相同的重建（全文索引，语义检索开启时另同步向量）。
const (
	appReindexJobKind = platform.SearchReindexJobKind // 企业分词词典变化后同样入队（第 13.2.1 节）
	appReindexBatch   = 500
)

// appReindexPayload 是 app.search_reindex 任务的参数。
type appReindexPayload struct {
	App string `json:"app"`
}

// runAppReindex 按对象分页读取全部记录 ID 并逐条重建检索索引，返回处理的记录数。
func runAppReindex(ctx context.Context, app string, objects []string,
	ids func(ctx context.Context, objectID string, after uuid.UUID, limit int) ([]uuid.UUID, error),
	batch int, idx recordIndexer, vec vectorSyncer) (int, error) {
	n := 0
	for _, obj := range objects {
		after := uuid.Nil
		for {
			page, err := ids(ctx, obj, after, batch)
			if err != nil {
				return n, err
			}
			for _, id := range page {
				if err := idx.Reindex(ctx, app, obj, id); err != nil {
					return n, fmt.Errorf("重建检索索引（%s/%s）: %w", obj, id, err)
				}
				if vec != nil {
					if err := vec.Sync(ctx, app, obj, id); err != nil {
						return n, fmt.Errorf("同步向量（%s/%s）: %w", obj, id, err)
					}
				}
				n++
			}
			if len(page) < batch {
				break
			}
			after = page[len(page)-1]
		}
	}
	return n, nil
}
