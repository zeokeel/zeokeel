package data

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/data/model"
	"github.com/zeokeel/zeokeel/internal/data/query"
	"github.com/zeokeel/zeokeel/internal/store"
)

// 应用导出包 v2 的整表导出与导入（第 15.2 节 zeokeel app export / import、platform.app.export / import）。
// 以 zeokeel_app_<key>_migrator（BYPASSRLS、row_security off）执行：导出读取全部行（含软删除），导入保留记录 ID
// 与系统列。数据格式为 JSON Lines（COPY … TO STDOUT (FORMAT json)，第 2 章 PG 19 特性），列名即物理列名。

// 导出包中数据表的种类。
const (
	BundleKindTable   = "table"   // 对象的业务表
	BundleKindM2M     = "m2m"     // multiref 中间表
	BundleKindCounter = "counter" // 自动编号计数器（app_<key>_sys.counter）
)

// BundleTable 描述导出包中的一张数据表。
type BundleTable struct {
	Kind     string
	ObjectID string // 对象稳定 ID（table、m2m）
	FieldID  string // multiref 字段稳定 ID（m2m）
	Name     string // 对象名（table）、字段名（m2m）或 "counter"
}

const (
	bundleBatch     = 500
	bidxPrefix      = "_bidx_"
	importRefsTable = "zeokeel_import_refs"
)

// orderedObjects 返回非外部对象，按引用关系排序：被引用的对象在前（同等条件下保持 DSL 顺序）；有环时按 DSL 顺序打断。
func orderedObjects(app *model.App) []*model.Object {
	var objs []*model.Object
	for _, o := range app.Objects {
		if !o.IsExternal() {
			objs = append(objs, o)
		}
	}
	placed := map[string]bool{}
	var out []*model.Object
	for len(out) < len(objs) {
		progress := false
		for _, o := range objs {
			if placed[o.Name] {
				continue
			}
			ready := true
			for _, f := range o.Fields {
				if f.Type == model.TypeRef && f.Ref != nil && !f.Ref.CrossApp() && f.Ref.Object != o.Name && !placed[f.Ref.Object] && app.Object(f.Ref.Object) != nil &&
					!app.Object(f.Ref.Object).IsExternal() {
					ready = false
					break
				}
			}
			if ready {
				placed[o.Name] = true
				out = append(out, o)
				progress = true
			}
		}
		if !progress { // 环：取第一个未放置的对象
			for _, o := range objs {
				if !placed[o.Name] {
					placed[o.Name] = true
					out = append(out, o)
					break
				}
			}
		}
	}
	return out
}

// BundleTables 返回导出包中的数据表及顺序：按引用排序的对象表、multiref 中间表、自动编号计数器。
func BundleTables(app *model.App) ([]BundleTable, error) {
	objs := orderedObjects(app)
	var out []BundleTable
	for _, o := range objs {
		out = append(out, BundleTable{Kind: BundleKindTable, ObjectID: o.ID, Name: o.Name})
	}
	for _, o := range objs {
		for _, f := range o.Fields {
			if f.Type == model.TypeMultiref && f.M2MTable != "" {
				out = append(out, BundleTable{Kind: BundleKindM2M, ObjectID: o.ID, FieldID: f.ID, Name: f.Name})
			}
		}
	}
	return append(out, BundleTable{Kind: BundleKindCounter, Name: "counter"}), nil
}

func (s *Service) requireMigrator() error {
	if s.d.Migrator == nil {
		return contract.Errorf(contract.CodeUnavailable, "未配置迁移器连接，无法导出导入应用数据")
	}
	return nil
}

func m2mField(app *model.App, t BundleTable) (*model.Object, *model.Field, error) {
	o := app.ObjectByID(t.ObjectID)
	if o != nil {
		for _, f := range o.Fields {
			if f.ID == t.FieldID && f.Type == model.TypeMultiref && f.M2MTable != "" {
				return o, f, nil
			}
		}
	}
	return nil, nil, contract.Errorf(contract.CodeValidationFailed, "导出包中的 multiref 字段 %s（%s）在目标应用中不存在", t.Name, t.FieldID)
}

// ExportTables 在一个可重复读的只读事务中按 BundleTables 的顺序导出全部数据表：每张表调用 open 取得写入目标，
// 写入 JSON Lines。对象表的加密字段解密为明文，不导出盲索引列（导入时按目标应用重算）。
func (s *Service) ExportTables(ctx context.Context, app *model.App, open func(t BundleTable) (io.Writer, error)) error {
	if err := s.requireMigrator(); err != nil {
		return err
	}
	names, err := store.AppNamesFor(app.Ref())
	if err != nil {
		return err
	}
	tables, err := BundleTables(app)
	if err != nil {
		return err
	}
	return store.MigratorTx(ctx, s.d.Migrator, store.MigratorTxOptions{Role: names.MigratorRole}, func(ctx context.Context, tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SET TRANSACTION ISOLATION LEVEL REPEATABLE READ, READ ONLY`); err != nil {
			return fmt.Errorf("设置导出事务: %w", err)
		}
		for _, t := range tables {
			var q string
			var transform func(map[string]any) error
			switch t.Kind {
			case BundleKindTable:
				o := app.ObjectByID(t.ObjectID)
				q = "SELECT * FROM " + query.Ident(app.Schema(), o.Name) + " ORDER BY id"
				transform = func(m map[string]any) error { return openRow(o, m) }
			case BundleKindM2M:
				_, f, err := m2mField(app, t)
				if err != nil {
					return err
				}
				q = "SELECT source_id, target_id FROM " + query.Ident(app.Schema(), f.M2MTable) + " ORDER BY source_id, target_id"
			case BundleKindCounter:
				q = "SELECT field_id, scope_key, next_value FROM " + query.Ident(app.SysSchema(), "counter") + " ORDER BY field_id, scope_key"
			}
			w, err := open(t)
			if err != nil {
				return err
			}
			lw := &lineWriter{w: w, fn: transform}
			if _, err := tx.Conn().PgConn().CopyTo(ctx, lw, "COPY ("+q+") TO STDOUT (FORMAT json)"); err != nil {
				return fmt.Errorf("导出 %s: %w", t.Name, err)
			}
			if err := lw.flush(); err != nil {
				return fmt.Errorf("导出 %s: %w", t.Name, err)
			}
		}
		return nil
	})
}

// openRow 解密加密字段并去掉盲索引列。
func openRow(o *model.Object, m map[string]any) error {
	for k := range m {
		if strings.HasPrefix(k, bidxPrefix) {
			delete(m, k)
		}
	}
	for _, f := range o.Fields {
		if !f.Encrypted || m[f.Name] == nil {
			continue
		}
		if f.Crypto == nil {
			return contract.Errorf(contract.CodeInternal, "加密字段 %s 未配置数据密钥", f.Name)
		}
		v, err := f.Crypto.Open(m[f.Name])
		if err != nil {
			return fmt.Errorf("解密字段 %s: %w", f.Name, err)
		}
		m[f.Name] = v
	}
	return nil
}

// lineWriter 逐行处理 COPY 输出的 JSON Lines；fn 为 nil 时原样写出。
type lineWriter struct {
	w   io.Writer
	fn  func(map[string]any) error
	buf []byte
}

func (l *lineWriter) Write(p []byte) (int, error) {
	l.buf = append(l.buf, p...)
	for {
		i := bytes.IndexByte(l.buf, '\n')
		if i < 0 {
			return len(p), nil
		}
		if err := l.line(l.buf[:i]); err != nil {
			return 0, err
		}
		l.buf = l.buf[i+1:]
	}
}

func (l *lineWriter) flush() error {
	if len(bytes.TrimSpace(l.buf)) > 0 {
		if err := l.line(l.buf); err != nil {
			return err
		}
	}
	l.buf = nil
	return nil
}

func (l *lineWriter) line(b []byte) error {
	if l.fn == nil {
		_, err := l.w.Write(append(append([]byte(nil), b...), '\n'))
		return err
	}
	m, err := decodeRow(b)
	if err != nil {
		return err
	}
	if err := l.fn(m); err != nil {
		return err
	}
	return encodeRow(l.w, m)
}

func decodeRow(b []byte) (map[string]any, error) {
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	var m map[string]any
	if err := d.Decode(&m); err != nil {
		return nil, contract.Errorf(contract.CodeValidationFailed, "导出包中的数据行不是 JSON 对象: %v", err)
	}
	return m, nil
}

func encodeRow(w io.Writer, m map[string]any) error {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	return enc.Encode(m)
}

// ImportOptions 是 ImportTables 的选项。
type ImportOptions struct {
	// KnownUsers 返回 ids 中哪些用户在本部署存在；不存在的用户映射为 system 用户（跨部署导入）。为空时视为全部存在。
	KnownUsers func(ctx context.Context, ids []uuid.UUID) (map[uuid.UUID]bool, error)
}

// Importer 在 ImportTables 的事务中逐表导入数据。
type Importer struct {
	app      *model.App
	names    store.AppNames
	tx       pgx.Tx
	opts     ImportOptions
	known    map[uuid.UUID]bool
	done     map[string]bool
	deferred map[[2]string]bool // （对象名，字段名）：写入后回填的引用
}

// Tx 返回导入事务（zeokeel_app_<key>_migrator）：调用方可在同一事务中导入附件元数据。
func (im *Importer) Tx() pgx.Tx { return im.tx }

// ImportTables 在一个迁移器事务中导入应用数据：先确认全部对象表为空（否则 conflict），再调用 fn
// 按导出包顺序调用 Importer.Table，最后回填延后写入的引用。任一步失败整体回滚。
func (s *Service) ImportTables(ctx context.Context, app *model.App, opts ImportOptions, fn func(ctx context.Context, im *Importer) error) error {
	if err := s.requireMigrator(); err != nil {
		return err
	}
	names, err := store.AppNamesFor(app.Ref())
	if err != nil {
		return err
	}
	return store.MigratorTx(ctx, s.d.Migrator, store.MigratorTxOptions{Role: names.MigratorRole}, func(ctx context.Context, tx pgx.Tx) error {
		for _, o := range orderedObjects(app) {
			var has bool
			if err := tx.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM "+query.Ident(app.Schema(), o.Name)+")").Scan(&has); err != nil {
				return fmt.Errorf("检查 %s: %w", o.Name, err)
			}
			if has {
				return contract.Errorf(contract.CodeConflict, "应用 %s 的对象 %s 已有数据，只能导入到新建的空应用", app.Key, o.Name)
			}
		}
		im := &Importer{app: app, names: names, tx: tx, opts: opts, known: map[uuid.UUID]bool{contract.SystemUserID: true},
			done: map[string]bool{}, deferred: map[[2]string]bool{}}
		if err := fn(ctx, im); err != nil {
			return err
		}
		return im.finish(ctx)
	})
}

// Table 导入一张表（r 为 ExportTables 写出的 JSON Lines）。
func (im *Importer) Table(ctx context.Context, t BundleTable, r io.Reader) error {
	switch t.Kind {
	case BundleKindTable:
		o := im.app.ObjectByID(t.ObjectID)
		if o == nil {
			return contract.Errorf(contract.CodeValidationFailed, "导出包中的对象 %s（%s）在目标应用中不存在", t.Name, t.ObjectID)
		}
		if o.IsExternal() {
			return nil
		}
		err := im.copyRows(ctx, im.app.Schema(), o.Name, r, func(rows []map[string]any) ([]map[string]any, error) {
			return im.prepare(ctx, o, rows)
		}, o, "")
		im.done[o.Name] = true
		return err
	case BundleKindM2M:
		_, f, err := m2mField(im.app, t)
		if err != nil {
			return err
		}
		return im.copyRows(ctx, im.app.Schema(), f.M2MTable, r, nil, nil, "")
	case BundleKindCounter:
		return im.copyRows(ctx, im.app.SysSchema(), "counter", r, nil, nil,
			" ON CONFLICT (field_id, scope_key) DO UPDATE SET next_value = greatest(counter.next_value, EXCLUDED.next_value)")
	}
	return contract.Errorf(contract.CodeValidationFailed, "未知的数据表种类 %q", t.Kind)
}

// columns 返回表的可写列（不含已删除列、生成列与盲索引列；盲索引由 sealedPayload 追加）。
func (im *Importer) columns(ctx context.Context, schema, table string) ([]string, error) {
	rows, err := im.tx.Query(ctx, `SELECT attname FROM pg_attribute WHERE attrelid = $1::regclass AND attnum > 0
AND NOT attisdropped AND attgenerated = '' ORDER BY attnum`, query.Ident(schema, table))
	if err != nil {
		return nil, fmt.Errorf("读取 %s 的列: %w", table, err)
	}
	cols, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, fmt.Errorf("读取 %s 的列: %w", table, err)
	}
	return slices.DeleteFunc(cols, func(c string) bool { return strings.HasPrefix(c, bidxPrefix) }), nil
}

// copyRows 按批读入 JSON Lines，经 prep 处理后以 jsonb_populate_recordset 写入表。
func (im *Importer) copyRows(ctx context.Context, schema, table string, r io.Reader,
	prep func([]map[string]any) ([]map[string]any, error), o *model.Object, suffix string) error {
	cols, err := im.columns(ctx, schema, table)
	if err != nil {
		return err
	}
	tbl := query.Ident(schema, table)
	br := bufio.NewReader(r)
	var batch []map[string]any
	write := func() error {
		if len(batch) == 0 {
			return nil
		}
		rows := batch
		batch = nil
		if prep != nil {
			var err error
			if rows, err = prep(rows); err != nil {
				return err
			}
		}
		all := cols
		var buf bytes.Buffer
		buf.WriteByte('[')
		for i, m := range rows {
			if i > 0 {
				buf.WriteByte(',')
			}
			var b []byte
			if o != nil {
				all, b, err = sealedPayload(o, cols, m)
			} else {
				b, err = json.Marshal(m)
			}
			if err != nil {
				return err
			}
			buf.Write(b)
		}
		buf.WriteByte(']')
		list := query.Ident(all[0])
		for _, c := range all[1:] {
			list += ", " + query.Ident(c)
		}
		if _, err := im.tx.Exec(ctx, "INSERT INTO "+tbl+" ("+list+") SELECT "+list+" FROM jsonb_populate_recordset(NULL::"+tbl+", $1::jsonb)"+suffix,
			buf.String()); err != nil {
			return fmt.Errorf("导入 %s: %w", table, err)
		}
		return nil
	}
	for {
		line, err := br.ReadBytes('\n')
		if len(bytes.TrimSpace(line)) > 0 {
			m, derr := decodeRow(line)
			if derr != nil {
				return derr
			}
			batch = append(batch, m)
			if len(batch) >= bundleBatch {
				if err := write(); err != nil {
					return err
				}
			}
		}
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return fmt.Errorf("读取 %s 的数据: %w", table, err)
		}
	}
	return write()
}

// userColumns 返回对象中保存用户 ID 的列：系统列与 user / multiuser 字段。
func userColumns(o *model.Object) (single, multi []string) {
	single = []string{"created_by", "updated_by", "owner_id", "deleted_by"}
	for _, f := range o.Fields {
		switch f.Type {
		case model.TypeUser:
			single = append(single, f.Name)
		case model.TypeMultiuser:
			multi = append(multi, f.Name)
		}
	}
	return single, multi
}

// prepare 映射不存在的用户、把需要延后的引用改为 NULL 并登记回填。
func (im *Importer) prepare(ctx context.Context, o *model.Object, rows []map[string]any) ([]map[string]any, error) {
	single, multi := userColumns(o)
	var ask []uuid.UUID
	seen := map[uuid.UUID]bool{}
	note := func(v any) {
		s, ok := v.(string)
		if !ok {
			return
		}
		if id, err := uuid.Parse(s); err == nil && !seen[id] {
			if _, ok := im.known[id]; !ok {
				seen[id] = true
				ask = append(ask, id)
			}
		}
	}
	for _, m := range rows {
		for _, c := range single {
			note(m[c])
		}
		for _, c := range multi {
			if arr, ok := m[c].([]any); ok {
				for _, v := range arr {
					note(v)
				}
			}
		}
	}
	if len(ask) > 0 {
		known := map[uuid.UUID]bool{}
		if im.opts.KnownUsers != nil {
			var err error
			if known, err = im.opts.KnownUsers(ctx, ask); err != nil {
				return nil, fmt.Errorf("检查用户: %w", err)
			}
		} else {
			for _, id := range ask {
				known[id] = true
			}
		}
		for _, id := range ask {
			im.known[id] = known[id]
		}
	}
	mapID := func(v any) any {
		s, ok := v.(string)
		if !ok {
			return v
		}
		if id, err := uuid.Parse(s); err == nil && !im.known[id] {
			return contract.SystemUserID.String()
		}
		return v
	}
	var refs [][4]any
	for _, m := range rows {
		for _, c := range single {
			if m[c] != nil {
				m[c] = mapID(m[c])
			}
		}
		for _, c := range multi {
			if arr, ok := m[c].([]any); ok {
				out := make([]any, 0, len(arr))
				for _, v := range arr {
					if nv := mapID(v); !slices.Contains(out, nv) {
						out = append(out, nv)
					}
				}
				m[c] = out
			}
		}
		for _, f := range o.Fields {
			if f.Type != model.TypeRef || f.Ref == nil || f.Ref.CrossApp() || m[f.Name] == nil {
				continue // 跨应用引用原样导入（不建 FK，第 5.5.3 节）
			}
			target := im.app.Object(f.Ref.Object)
			if target == nil || target.IsExternal() || (im.done[f.Ref.Object] && f.Ref.Object != o.Name) {
				continue
			}
			if f.NotNull {
				return nil, contract.Errorf(contract.CodeValidationFailed, "必填引用 %s.%s 的目标对象 %s 尚未导入（导出包顺序错误或存在必填引用环）",
					o.Name, f.Name, f.Ref.Object)
			}
			refs = append(refs, [4]any{o.Name, f.Name, m["id"], m[f.Name]})
			im.deferred[[2]string{o.Name, f.Name}] = true
			m[f.Name] = nil
		}
	}
	if len(refs) > 0 {
		if _, err := im.tx.Exec(ctx, `CREATE TEMP TABLE IF NOT EXISTS `+importRefsTable+
			` (obj text NOT NULL, col text NOT NULL, id uuid NOT NULL, target uuid NOT NULL) ON COMMIT DROP`); err != nil {
			return nil, fmt.Errorf("创建引用回填表: %w", err)
		}
		b, err := json.Marshal(refs)
		if err != nil {
			return nil, err
		}
		if _, err := im.tx.Exec(ctx, `INSERT INTO `+importRefsTable+` (obj, col, id, target)
SELECT r->>0, r->>1, (r->>2)::uuid, (r->>3)::uuid FROM jsonb_array_elements($1::jsonb) r`, string(b)); err != nil {
			return nil, fmt.Errorf("登记引用回填: %w", err)
		}
	}
	return rows, nil
}

// finish 回填延后写入的引用。
func (im *Importer) finish(ctx context.Context) error {
	keys := make([][2]string, 0, len(im.deferred))
	for k := range im.deferred {
		keys = append(keys, k)
	}
	slices.SortFunc(keys, func(a, b [2]string) int { return strings.Compare(a[0]+"."+a[1], b[0]+"."+b[1]) })
	for _, k := range keys {
		tbl := query.Ident(im.app.Schema(), k[0])
		if _, err := im.tx.Exec(ctx, "UPDATE "+tbl+" t SET "+query.Ident(k[1])+" = r.target FROM "+importRefsTable+
			" r WHERE r.obj = $1 AND r.col = $2 AND r.id = t.id", k[0], k[1]); err != nil {
			return fmt.Errorf("回填引用 %s.%s: %w", k[0], k[1], err)
		}
	}
	return nil
}

// RecordIDs 按 ID 顺序返回对象中 ID 大于 after 的至多 limit 个记录 ID（含回收站中的记录，以应用 migrator 只读读取），
// 供导入数据后逐条重建检索索引。
func (s *Service) RecordIDs(ctx context.Context, app *model.App, objectID string, after uuid.UUID, limit int) ([]uuid.UUID, error) {
	if err := s.requireMigrator(); err != nil {
		return nil, err
	}
	o := app.ObjectByID(objectID)
	if o == nil {
		return nil, fmt.Errorf("应用 %s 没有对象 %s", app.Key, objectID)
	}
	names, err := store.AppNamesFor(app.Ref())
	if err != nil {
		return nil, err
	}
	var ids []uuid.UUID
	err = store.MigratorTx(ctx, s.d.Migrator, store.MigratorTxOptions{Role: names.MigratorRole}, func(ctx context.Context, tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SET TRANSACTION READ ONLY`); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, "SELECT id FROM "+query.Ident(app.Schema(), o.Name)+" WHERE id > $1 ORDER BY id LIMIT $2", after, limit)
		if err != nil {
			return fmt.Errorf("读取 %s 的记录 ID: %w", o.Name, err)
		}
		ids, err = pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
		return err
	})
	return ids, err
}
