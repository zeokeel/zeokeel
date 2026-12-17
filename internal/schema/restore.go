package schema

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/goccy/go-yaml"
	"github.com/goccy/go-yaml/parser"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/schema/diff"
	"github.com/zeokeel/zeokeel/internal/schema/dsl"
	"github.com/zeokeel/zeokeel/internal/schema/physical"
	"github.com/zeokeel/zeokeel/internal/schema/plan"
	"github.com/zeokeel/zeokeel/internal/schema/sysdb"
	"github.com/zeokeel/zeokeel/internal/store"
)

// RestoreTrash 从回收站恢复字段或对象（<app>.trash.restore，P1，第 6.12 节），作为一次迁移（kind = trash_restore）执行：
//   - 把登记中保存的 DSL 片段插回当前发布的 DSL，校验（原名必须仍然可用，否则 conflict）并编译目标模型；
//   - 字段：以 "列仍在、名为 _trash_<字段短码>、没有约束" 为当前结构计算差异，得到改名回原名（switch）与约束、默认值、
//     索引、外键的重建（含预检：悬空引用、空值；原来 notNull 且没有默认值时，删除期间新增的行为 NULL 会使预检阻止）；
//   - 对象：expand 最前把表移回业务 schema，再重建它自己的外键；同一次删除（同一迁移）进入回收站、指向该对象的
//     引用字段一并恢复（所在对象仍存在且原名未被占用的；其余需分别恢复）；
//   - 发布含恢复内容的新 DSL 版本，登记置为 restored。
//
// 已有迁移进行中时返回 conflict；登记不存在或不在回收站中时 not_found。
func (s *Service) RestoreTrash(ctx context.Context, key string, actor uuid.UUID, id uuid.UUID) (*PublishResult, error) {
	var out *PublishResult
	err := s.rw(ctx, key, actor, func(ctx context.Context, tx pgx.Tx, n store.AppNames) error {
		if err := openMigration(ctx, tx, n); err != nil {
			return err
		}
		items, err := listTrash(ctx, tx, n, `status = 'trashed' AND kind IN ('column', 'table') AND id = $1`, id)
		if err != nil {
			return err
		}
		if len(items) == 0 {
			return contract.Errorf(contract.CodeNotFound, "回收站登记 %s 不存在或已不在回收站中", id)
		}
		it := items[0]
		if it.Kind == "column" && it.Table == "" {
			return contract.Errorf(contract.CodeConflict, "字段 %s 所在的对象已删除，请先恢复对象", it.OriginalName)
		}
		def, err := trashDefinition(ctx, tx, n, id)
		if err != nil {
			return err
		}
		st, cur, err := currentModel(ctx, tx, n)
		if err != nil {
			return err
		}
		if st.PublishedVersionNo == nil || len(def) == 0 {
			return contract.Errorf(contract.CodeConflict, "回收站登记 %s 没有可恢复的定义", id)
		}
		v, err := sysdb.GetVersion(ctx, tx, n, *st.PublishedVersionNo)
		if err != nil {
			return err
		}
		ris := []restoreItem{{it, def}}
		if it.Kind == "table" {
			refs, err := incomingRefs(ctx, tx, n, cur, it, def)
			if err != nil {
				return err
			}
			ris = append(ris, refs...)
		}
		src, err := restoredSource(v, ris)
		if err != nil {
			return err
		}
		docs, ds := dsl.Parse([]byte(src))
		if ds.HasErrors() {
			return diagError("恢复后的 DSL 语法错误", ds)
		}
		r, err := s.validateDocs(ctx, tx, n, key, docs, ds)
		if err != nil {
			return err
		}
		if !r.OK() {
			e := contract.Errorf(contract.CodeConflict, "不能恢复 %s（原名不可用或定义与当前 DSL 冲突）：%s", it.OriginalName, r.Diagnostics.Errors().Error())
			e.Details = map[string]any{"diagnostics": r.Diagnostics}
			return e
		}
		content := dsl.Content(docs)
		sources, err := dsl.Sources(docs)
		if err != nil {
			return err
		}
		curApp := dsl.ValidateSource([]byte(JoinSources(v.Content, v.Sources)), s.options(key)).App
		target, err := physical.Compile(r.App, physical.Options{Key: key, Content: content, Policies: s.d.Policies, Prev: cur, Now: s.d.Now(), Expr: s.eng})
		if err != nil {
			return fmt.Errorf("编译物理模型: %w", err)
		}
		biPlan, err := biRebuild(key, r.App, cur, target)
		if err != nil {
			return err
		}
		base, err := restoreBase(cur, target, ris)
		if err != nil {
			return err
		}
		ops := diff.Diff(diff.Input{Cur: base, Target: target, CurApp: curApp, TargetApp: r.App})
		for i := range ops {
			// 一并恢复的引用字段指向移回的表：预检时表还在回收站，不做悬空检查；外键 NOT VALID 添加后照常校验。
			if it.Kind == "table" && ops[i].Kind == diff.AddForeignKey && ops[i].ObjectID != it.ObjectID &&
				ops[i].FK != nil && ops[i].FK.RefTable == it.OriginalName {
				ops[i].NewColumn = true
			}
			if it.Kind == "table" && ops[i].Kind == diff.AddForeignKey && ops[i].ObjectID == it.ObjectID {
				ops[i].NewTable = true // 移回的表：外键在 expand 中直接添加并校验（ADD CONSTRAINT 扫描存量行）
			}
		}
		stats, err := tableStats(ctx, tx, n)
		if err != nil {
			return err
		}
		p, err := plan.Build(ops, target, plan.Options{Key: key, Timezone: r.App.Application.Spec.Timezone, Stats: stats,
			MigrationID: s.d.NewMigrationID(), TrashDays: r.App.Application.Spec.TrashDaysOrDefault(),
			Restore: &plan.RestoreItem{ID: it.ID.String(), Kind: it.Kind, TrashName: it.TrashName}, RestoreAlso: restoreAlso(ris[1:]), BI: biPlan})
		if err != nil {
			return err
		}
		if len(p.Blocked) > 0 {
			return contract.Errorf(contract.CodeConflict, "恢复计划被阻止：%s", strings.Join(p.Blocked, "；"))
		}
		sum := sha256.Sum256(content)
		p.Publish = &plan.Content{Content: content, Sources: sources, ContentHash: hex.EncodeToString(sum[:])}
		p.Notes = append(p.Notes, fmt.Sprintf("从回收站恢复%s %s；删除期间新增的行在恢复的列中为空", kindLabel(it.Kind), it.OriginalName))
		for _, c := range ris[1:] {
			p.Notes = append(p.Notes, fmt.Sprintf("一并恢复同一次删除的引用字段 %s.%s", c.it.Table, c.it.OriginalName))
		}
		out, err = s.insertMigration(ctx, tx, n, key, "trash_restore", st, p, actor)
		return err
	})
	return out, err
}

func kindLabel(kind string) string {
	if kind == "table" {
		return "对象"
	}
	return "字段"
}

// restoreItem 是一个待恢复的回收站登记与其保存的定义。
type restoreItem struct {
	it  TrashItem
	def json.RawMessage
}

func restoreAlso(items []restoreItem) []plan.RestoreItem {
	var out []plan.RestoreItem
	for _, c := range items {
		out = append(out, plan.RestoreItem{ID: c.it.ID.String(), Kind: c.it.Kind, TrashName: c.it.TrashName})
	}
	return out
}

func trashDefinition(ctx context.Context, tx pgx.Tx, n store.AppNames, id uuid.UUID) (json.RawMessage, error) {
	var def json.RawMessage
	err := tx.QueryRow(ctx, `SELECT definition FROM `+pgx.Identifier{n.SysSchema, "trash"}.Sanitize()+` WHERE id = $1`, id).Scan(&def)
	return def, err
}

// incomingRefs 返回随对象 it 一并恢复的引用字段（第 6.12 节）：与对象同一迁移进入回收站、x-zeokeel-ref 指向该对象、
// 所在对象仍存在且原名未被当前字段占用的字段登记。
func incomingRefs(ctx context.Context, tx pgx.Tx, n store.AppNames, cur *physical.Model, it TrashItem, def json.RawMessage) ([]restoreItem, error) {
	var d struct{ Source string }
	if err := json.Unmarshal(def, &d); err != nil {
		return nil, err
	}
	var meta struct {
		Metadata struct{ Name string } `yaml:"metadata"`
	}
	if err := yaml.Unmarshal([]byte(d.Source), &meta); err != nil || meta.Metadata.Name == "" {
		return nil, contract.Errorf(contract.CodeConflict, "回收站登记缺少对象的源文本")
	}
	cols, err := listTrash(ctx, tx, n, `status = 'trashed' AND kind = 'column' AND migration_id = $1`, it.MigrationID)
	if err != nil {
		return nil, err
	}
	var out []restoreItem
	for _, c := range cols {
		t := cur.Tables[c.ObjectID]
		if c.Table == "" || t == nil || hasColumn(t, c.OriginalName) {
			continue
		}
		cdef, err := trashDefinition(ctx, tx, n, c.ID)
		if err != nil {
			return nil, err
		}
		var f struct {
			Schema struct {
				Ref struct{ Object, App string } `json:"x-zeokeel-ref"`
			} `json:"schema"`
		}
		// 跨应用引用（app 为其他应用 key）指向的是其他应用的同名对象，不计入（第 5.5.3 节）。
		if json.Unmarshal(cdef, &f) == nil && f.Schema.Ref.Object == meta.Metadata.Name && (f.Schema.Ref.App == "" || f.Schema.Ref.App == n.Key) {
			out = append(out, restoreItem{c, cdef})
		}
	}
	return out, nil
}

func hasColumn(t *physical.Table, name string) bool {
	for _, c := range t.Columns {
		if c.Name == name {
			return true
		}
	}
	return false
}

// restoredSource 返回把登记的定义依次插回已发布 DSL 后的源文本。
func restoredSource(v *sysdb.Version, items []restoreItem) (string, error) {
	sources := map[string]string{}
	for k, s := range v.Sources {
		sources[k] = s
	}
	extra := ""
	for _, ri := range items {
		it, def := ri.it, ri.def
		if it.Kind == "table" {
			var d struct{ Source string }
			if err := json.Unmarshal(def, &d); err != nil || d.Source == "" {
				return "", contract.Errorf(contract.CodeConflict, "回收站登记缺少对象的源文本")
			}
			extra += "---\n" + strings.TrimRight(d.Source, "\n") + "\n"
			continue
		}
		var d struct {
			Field  string         `json:"field"`
			Schema map[string]any `json:"schema"`
		}
		if err := json.Unmarshal(def, &d); err != nil || d.Field == "" {
			return "", contract.Errorf(contract.CodeConflict, "回收站登记缺少字段定义")
		}
		osrc, ok := sources[it.ObjectID]
		if !ok {
			return "", contract.Errorf(contract.CodeConflict, "字段 %s 所在的对象已不在当前 DSL 中", it.OriginalName)
		}
		ns, err := insertField(osrc, d.Field, d.Schema)
		if err != nil {
			return "", err
		}
		sources[it.ObjectID] = ns
	}
	return JoinSources(v.Content, sources) + extra, nil
}

// restoreBase 返回计算恢复差异的 "当前结构"：字段恢复时表中多出名为回收站名、没有约束的列；
// 对象恢复时多出该表（移回后的结构：没有外键，索引与策略随表保留）。
func restoreBase(cur, target *physical.Model, items []restoreItem) (*physical.Model, error) {
	b, err := json.Marshal(cur)
	if err != nil {
		return nil, err
	}
	base, err := physical.Unmarshal(b)
	if err != nil {
		return nil, err
	}
	for _, ri := range items {
		it := ri.it
		tt := target.Tables[it.ObjectID]
		if tt == nil {
			return nil, contract.Errorf(contract.CodeConflict, "恢复后的模型中没有对象 %s", it.ObjectID)
		}
		if it.Kind == "table" {
			tb, _ := json.Marshal(tt)
			var c physical.Table
			if err := json.Unmarshal(tb, &c); err != nil {
				return nil, err
			}
			c.ForeignKeys = []*physical.ForeignKey{}
			base.Tables[it.ObjectID] = &c
			continue
		}
		tc := tt.ColumnByField(*it.FieldID)
		bt := base.Tables[it.ObjectID]
		if tc == nil || bt == nil {
			return nil, contract.Errorf(contract.CodeConflict, "恢复后的模型中没有字段 %s", it.OriginalName)
		}
		bt.Columns = append(bt.Columns, &physical.Column{FieldID: tc.FieldID, Name: it.TrashName, PGType: tc.PGType,
			Transition: physical.TransitionActive, CalcDef: tc.CalcDef})
	}
	return base, nil
}

// insertField 把字段 name 的定义 def（JSON Schema 片段）插回对象源文本 src 的 spec.schema.properties（trash.restore，第 6.12 节），
// 其余内容与注释保持不变。
func insertField(src, name string, def map[string]any) (string, error) {
	f, err := parser.ParseBytes([]byte(src), parser.ParseComments)
	if err != nil {
		return "", fmt.Errorf("解析对象源文本: %w", err)
	}
	p, err := yaml.PathString("$.spec.schema.properties")
	if err != nil {
		return "", err
	}
	if _, err := p.FilterFile(f); err != nil {
		return "", fmt.Errorf("对象源文本中没有 spec.schema.properties: %w", err)
	}
	snippet, err := yaml.Marshal(map[string]any{name: def})
	if err != nil {
		return "", err
	}
	if err := p.MergeFromReader(f, bytes.NewReader(snippet)); err != nil {
		return "", fmt.Errorf("插入字段 %s: %w", name, err)
	}
	return f.String() + "\n", nil
}
