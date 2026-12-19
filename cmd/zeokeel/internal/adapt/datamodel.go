package adapt

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"time"

	"github.com/zeokeel/zeokeel/internal/authz"
	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/data/model"
	"github.com/zeokeel/zeokeel/internal/expr"
	"github.com/zeokeel/zeokeel/internal/schema"
	"github.com/zeokeel/zeokeel/internal/schema/dsl"
	"github.com/zeokeel/zeokeel/internal/schema/naming"
	"github.com/zeokeel/zeokeel/internal/schema/physical"
	"github.com/zeokeel/zeokeel/internal/snapshot"
)

// 本包注册到快照的产物键（第 3.8 节）。
const (
	ArtifactPolicy    = "authz.policy" // *authz.Policy
	ArtifactDataModel = "data.model"   // *model.App
)

// schemaArtifacts 取 schema 编译器的产物（须在 schema.Service.Compilers() 之后执行）。
func schemaArtifacts(b *snapshot.Build) (*dsl.App, *physical.Model, error) {
	app, err := snapshot.ArtifactOf[*dsl.App](b, schema.ArtifactDSL)
	if err != nil {
		return nil, nil, err
	}
	m, err := snapshot.ArtifactOf[*physical.Model](b, schema.ArtifactModel)
	if err != nil {
		return nil, nil, err
	}
	return app, m, nil
}

// AuthzCompiler 是 authz 注册到快照的编译器：产物 *authz.Policy（键 ArtifactPolicy）。
type AuthzCompiler struct {
	Engine *expr.Engine
}

// Key 实现 snapshot.Compiler。
func (AuthzCompiler) Key() string { return ArtifactPolicy }

// Compile 实现 snapshot.Compiler。
func (c AuthzCompiler) Compile(_ context.Context, b *snapshot.Build) (any, error) {
	app, err := snapshot.ArtifactOf[*dsl.App](b, schema.ArtifactDSL)
	if err != nil {
		return nil, err
	}
	in := AuthzInput(app)
	in.Env = b.Env // 测试环境：表与角色使用 <sk>（第 6.20 节）
	p, err := authz.Compile(authz.CompileInput{App: in, Engine: c.Engine})
	if err != nil {
		return nil, fmt.Errorf("编译应用 %s 的权限: %w", b.App, err)
	}
	return p, nil
}

// DataModelCompiler 是 data 注册到快照的编译器：产物 *model.App（键 ArtifactDataModel）。
type DataModelCompiler struct {
	APIGroup     string
	DeploymentID string
	// Sources 读取外部对象来源表的列类型（第 10.9.6 节）；没有外部对象时可为空。
	Sources SourceTypeReader
	// Crypto 返回应用加密字段的编解码器（第 5.5.10 节）；没有加密字段时可为空。
	Crypto func(app string) (model.FieldCrypto, error)
}

// SourceTypeReader 读取外部对象来源表的主键类型与各列类型（pg_type.typname，adopt.SourceTypes）。
type SourceTypeReader interface {
	SourceTypes(ctx context.Context, schema, table string) (keyType string, columns map[string]string, err error)
}

// DataModelOptions 是 BuildDataModel 的参数。
type DataModelOptions struct {
	SnapshotNo   int64
	APIGroup     string
	DeploymentID string
	Sources      SourceTypeReader
	Crypto       func(app string) (model.FieldCrypto, error)
}

// Key 实现 snapshot.Compiler。
func (DataModelCompiler) Key() string { return ArtifactDataModel }

// Compile 实现 snapshot.Compiler。
func (c DataModelCompiler) Compile(ctx context.Context, b *snapshot.Build) (any, error) {
	app, m, err := schemaArtifacts(b)
	if err != nil {
		return nil, err
	}
	out, err := BuildDataModel(ctx, app, m, DataModelOptions{SnapshotNo: b.No, APIGroup: c.APIGroup, DeploymentID: c.DeploymentID,
		Sources: c.Sources, Crypto: c.Crypto})
	if err != nil {
		return nil, err
	}
	out.Key, out.Env = b.App, b.Env
	return out, nil
}

// DataModel 把已校验的 DSL 与物理模型转换为数据管道的应用模型（第 7 章）。
// Aliases 取自物理模型列的别名（columnAliases）；EstimatedRows 由加载时读取。
func DataModel(app *dsl.App, m *physical.Model, snapshotNo int64, apiGroup, deploymentID string) (*model.App, error) {
	return BuildDataModel(context.Background(), app, m, DataModelOptions{SnapshotNo: snapshotNo, APIGroup: apiGroup, DeploymentID: deploymentID})
}

// BuildDataModel 同 DataModel，并为外部对象填写 model.External（来源表结构经 o.Sources 读取，第 10.9.6 节）、
// 为加密字段设置 Encrypted 与编解码器（o.Crypto，第 5.5.10 节）。
func BuildDataModel(ctx context.Context, app *dsl.App, m *physical.Model, o DataModelOptions) (*model.App, error) {
	out := &model.App{Key: app.Key, SnapshotNo: o.SnapshotNo, APIGroup: o.APIGroup, DeploymentID: o.DeploymentID}
	historyDefault := true
	if app.Application != nil {
		out.TimeZone = app.Application.Spec.Timezone
		out.Calendar = app.Application.Spec.Calendar
		out.TrashDays = app.Application.Spec.TrashDaysOrDefault()
		historyDefault = app.Application.Spec.HistoryEnabled()
	}
	var codec model.FieldCrypto
	fieldCrypto := func() (model.FieldCrypto, error) {
		if codec != nil {
			return codec, nil
		}
		if o.Crypto == nil {
			return nil, fmt.Errorf("应用 %s 含加密字段，但没有提供编解码器", app.Key)
		}
		c, err := o.Crypto(app.Key)
		if err != nil {
			return nil, fmt.Errorf("应用 %s 的加密字段编解码器: %w", app.Key, err)
		}
		codec = c
		return c, nil
	}
	for _, ob := range app.Objects {
		mo, err := dataObject(ctx, app, ob, m, historyDefault, o, fieldCrypto)
		if err != nil {
			return nil, fmt.Errorf("对象 %s: %w", ob.Metadata.Name, err)
		}
		out.Objects = append(out.Objects, mo)
	}
	if err := linkDocuments(app, out); err != nil {
		return nil, err
	}
	out.PrintTemplates = printTemplates(app) // datamodel_print.go
	return out, nil
}

// externalOf 返回外部对象的来源描述；不是外部对象时返回 nil。
func externalOf(ctx context.Context, app *dsl.App, o *dsl.Object, opts DataModelOptions) (*model.External, error) {
	ext, ok, err := dsl.ExternalOf(o, app.Group())
	if !ok {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if opts.Sources == nil {
		return nil, fmt.Errorf("外部对象需要读取来源表 %s.%s 的结构，但没有提供读取器", ext.Schema, ext.Table)
	}
	keyType, cols, err := opts.Sources.SourceTypes(ctx, ext.Schema, ext.Table)
	if err != nil {
		return nil, fmt.Errorf("读取来源表 %s.%s: %w", ext.Schema, ext.Table, err)
	}
	return &model.External{Connection: ext.Connection, Schema: ext.Schema, Table: ext.Table, Key: ext.Key, KeyType: keyType, Columns: cols}, nil
}

func dataObject(ctx context.Context, app *dsl.App, o *dsl.Object, m *physical.Model, historyDefault bool, opts DataModelOptions,
	fieldCrypto func() (model.FieldCrypto, error)) (*model.Object, error) {
	ext, err := externalOf(ctx, app, o, opts)
	if err != nil {
		return nil, err
	}
	tbl := m.Tables[o.Metadata.ID]
	if tbl == nil && ext == nil {
		return nil, fmt.Errorf("物理模型中没有表（%s）", o.Metadata.ID)
	}
	if tbl == nil {
		tbl = &physical.Table{} // 外部对象没有平台表（第 10.9.6 节）
	}
	sp := &o.Spec
	mo := &model.Object{
		ID: o.Metadata.ID, Name: o.Metadata.Name, Title: o.Metadata.Title, Description: o.Metadata.Description,
		TitleField: sp.TitleField, History: historyDefault, CalcRev: tbl.CalcRev, Tier: contract.Tier(sp.ObjectTier()),
		External: ext,
	}
	if sp.History != nil {
		mo.History = *sp.History
	}
	if c := sp.Company; c != nil { // 组织内多公司（ADR-095）
		mo.Company = &model.CompanyField{Field: c.Field, DefaultPrimary: c.Default != "none"}
	}
	for _, ix := range sp.Indexes {
		mo.Indexes = append(mo.Indexes, ix.Fields)
		if ix.Unique && len(ix.Fields) == 1 && !slices.Contains(mo.UniqueKeys, ix.Fields[0]) {
			mo.UniqueKeys = append(mo.UniqueKeys, ix.Fields[0])
		}
	}
	mo.SearchFields = o.SearchFields() // 未声明 search 时以标题与自动编号字段兜底（ADR-103）
	if sp.Capabilities != nil {
		mo.Disabled = sp.Capabilities.Disabled
	}
	if sp.MCP != nil {
		mo.Descriptions = sp.MCP.Descriptions
	}
	if s := sp.Schema; s != nil {
		mo.Required = s.Required
		mo.Validations = validations(s.XValidations)
		for _, c := range sp.Constraints {
			mo.Constraints = append(mo.Constraints, model.Validation{Rule: c.Rule, Message: c.Message,
				MessageExpression: c.MessageExpression, Reason: "Constraint", FieldPath: c.Name})
		}
		for _, p := range s.Properties {
			f, err := dataField(app.Key, o, p, tbl, m)
			if err != nil {
				return nil, fmt.Errorf("字段 %s: %w", p.Name, err)
			}
			if p.Schema.IsEncrypted() {
				c, err := fieldCrypto()
				if err != nil {
					return nil, fmt.Errorf("字段 %s: %w", p.Name, err)
				}
				f.Encrypted, f.Crypto = true, c
			}
			mo.Fields = append(mo.Fields, f)
		}
		mo.Aliases = columnAliases(tbl, mo.Fields, time.Now())
	}
	if sm := sp.StateMachine; sm != nil {
		ms := &model.StateMachine{Field: sm.Field, Initial: sm.Initial}
		for _, t := range sm.Transitions {
			mt := &model.Transition{ID: t.ID, Name: t.Name, Title: t.Title, From: t.From, To: t.To, Guard: t.Guard,
				GuardMessage: t.GuardMessage, RequiredFields: t.RequiredFields, Roles: t.Roles}
			if t.Approval != nil {
				mt.Approval, mt.ApprovalWhen = t.Approval.Name, t.Approval.When
			}
			if t.Input != nil {
				b, err := json.Marshal(t.Input)
				if err != nil {
					return nil, fmt.Errorf("流转 %s 的 input: %w", t.Name, err)
				}
				mt.Input = b
			}
			ms.Transitions = append(ms.Transitions, mt)
		}
		mo.StateMachine = ms
	}
	ci, err := dsl.CreateInputSchema(o, nil)
	if err != nil {
		return nil, fmt.Errorf("创建输入 Schema: %w", err)
	}
	ui, err := dsl.UpdateInputSchema(o, nil)
	if err != nil {
		return nil, fmt.Errorf("更新输入 Schema: %w", err)
	}
	var ro json.RawMessage
	if ext != nil {
		ro, err = dsl.ExternalRecordOutputSchema(o)
	} else {
		ro, err = dsl.RecordOutputSchema(o)
	}
	if err != nil {
		return nil, fmt.Errorf("记录 outputSchema: %w", err)
	}
	mo.CreateInput, mo.UpdateInput, mo.RecordOutput = ci.JSON, ui.JSON, ro
	return mo, nil
}

func dataField(key string, o *dsl.Object, p dsl.Property, tbl *physical.Table, m *physical.Model) (*model.Field, error) {
	s := p.Schema
	lt, _ := s.LogicalType()
	f := &model.Field{
		ID: s.XID, Name: p.Name, Title: s.Title, Type: model.LogicalType(lt), Enum: s.EnumValues(), Default: s.Default,
		Formula: s.XFormula, Sensitive: s.IsSensitive(), ReadOnly: s.IsReadOnly(), Validations: validations(s.XValidations),
	}
	if col := tbl.ColumnByField(s.XID); col != nil {
		f.NotNull = col.NotNull
		f.Backfilling = col.Transition == physical.TransitionBackfilling
	}
	if mt := m.M2M[s.XID]; mt != nil {
		f.M2MTable = mt.Name
	}
	if s.MaxLength != nil {
		f.MaxLength = *s.MaxLength
	}
	if s.MaxItems != nil {
		f.MaxItems = *s.MaxItems
	}
	if lt == dsl.TypeDecimal || lt == dsl.TypeMoney {
		_, f.Scale = s.PrecisionScale()
		f.JSONNumber = s.Type == "number"
	}
	if r := s.XRef; r != nil {
		f.Ref = &model.Ref{Object: r.Object, OnDelete: r.OnDelete}
		if r.CrossApp(key) {
			f.Ref.App = r.App // 跨应用引用（第 5.5.3 节）
		}
	}
	if a := s.XAutonumber; a != nil {
		f.Autonumber = &model.Autonumber{Format: a.Format, Reset: a.Reset}
	}
	if lk := s.XLookup; lk != nil {
		f.Lookup = &model.Lookup{Ref: lk.Ref, Field: lk.Field, Editable: lk.IsEditable()}
	}
	if fs := s.XFile; fs != nil {
		f.Accept = fs.Accept
		if fs.MaxCount != nil {
			f.MaxCount = *fs.MaxCount
		}
		n, err := parseSize(fs.MaxSize)
		if err != nil {
			return nil, err
		}
		f.MaxSize = n
	}
	if ru := s.XRollup; ru != nil {
		rel, ok := o.Spec.Relations[ru.Relation]
		if !ok {
			return nil, fmt.Errorf("汇总引用了不存在的关系 %s", ru.Relation)
		}
		fn, err := naming.RollupFunctionName(o.Metadata.ID, s.XID)
		if err != nil {
			return nil, err
		}
		f.Rollup = &model.Rollup{Child: rel.Object, ChildRef: rel.Field, Aggregate: ru.Aggregate, Field: ru.Field,
			FilterFields: childFields(ru.Filter), Filter: ru.Filter, Function: fn}
	}
	return f, nil
}

func validations(rs []dsl.ValidationRule) []model.Validation {
	var out []model.Validation
	for _, r := range rs {
		out = append(out, model.Validation{Rule: r.Rule, Message: r.Message, MessageExpression: r.MessageExpression,
			Reason: r.Reason, FieldPath: r.FieldPath, OptionalOldSelf: r.OptionalOldSelf != nil && *r.OptionalOldSelf, When: r.When})
	}
	return out
}

var reChildField = regexp.MustCompile(`\bchild\.([A-Za-z_][A-Za-z0-9_]*)`)

// childFields 返回汇总 filter 中引用的 child.<字段>（排序、去重）。
func childFields(filter string) []string {
	seen := map[string]bool{}
	var out []string
	for _, m := range reChildField.FindAllStringSubmatch(filter, -1) {
		if !seen[m[1]] {
			seen[m[1]] = true
			out = append(out, m[1])
		}
	}
	sort.Strings(out)
	return out
}

var reSize = regexp.MustCompile(`^([1-9][0-9]*)(B|KB|MB|GB|KiB|MiB|GiB)$`)

// bounded: 只读常量表，初始化后不再写入。
var sizeUnits = map[string]int64{"B": 1, "KB": 1e3, "MB": 1e6, "GB": 1e9, "KiB": 1 << 10, "MiB": 1 << 20, "GiB": 1 << 30}

// parseSize 解析 x-zeokeel-file.maxSize（如 20MiB）为字节数；空串为 0（缺省）。
func parseSize(s string) (int64, error) {
	if s == "" {
		return 0, nil
	}
	m := reSize.FindStringSubmatch(s)
	if m == nil {
		return 0, fmt.Errorf("maxSize %q 格式非法", s)
	}
	n, err := strconv.ParseInt(m[1], 10, 64)
	if err != nil {
		return 0, fmt.Errorf("maxSize %q: %w", s, err)
	}
	return n * sizeUnits[m[2]], nil
}

// columnAliases 返回别名保留期内的旧字段名 → 新字段名（第 6.5 节第 5 条：别名只存在于物理模型的快照元数据，
// 注册表据此在第 ④ 步归一化旧名）。期满的别名由 "别名期满清理" 写新快照去掉；这里按 now 过滤已过期的。
func columnAliases(tbl *physical.Table, fields []*model.Field, now time.Time) map[string]string {
	byID := make(map[string]string, len(fields))
	for _, f := range fields {
		byID[f.ID] = f.Name
	}
	var out map[string]string
	for _, c := range tbl.Columns {
		name, ok := byID[c.FieldID]
		if !ok {
			continue
		}
		for _, a := range c.ActiveAliases(now) {
			if a.Name == name {
				continue
			}
			if out == nil {
				out = map[string]string{}
			}
			out[a.Name] = name
		}
	}
	return out
}
