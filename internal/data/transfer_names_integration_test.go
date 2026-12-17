package data

import (
	"bytes"
	"context"
	"fmt"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/xuri/excelize/v2"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/data/model"
	"github.com/zeokeel/zeokeel/internal/store"
)

// fakeDirectory 是内存中的组织目录：users / depts 为键 → 匹配到的 ID；labels 为 ID → 可读名称。
type fakeDirectory struct {
	users, depts map[string][]uuid.UUID
	labels       map[uuid.UUID]string
}

func (d fakeDirectory) match(m map[string][]uuid.UUID, keys []string) map[string][]uuid.UUID {
	out := map[string][]uuid.UUID{}
	for _, k := range keys {
		if id, err := uuid.Parse(k); err == nil {
			out[k] = []uuid.UUID{id}
		} else if v, ok := m[k]; ok {
			out[k] = v
		}
	}
	return out
}

func (d fakeDirectory) MatchUsers(_ context.Context, keys []string) (map[string][]uuid.UUID, error) {
	return d.match(d.users, keys), nil
}

func (d fakeDirectory) MatchDepartments(_ context.Context, keys []string) (map[string][]uuid.UUID, error) {
	return d.match(d.depts, keys), nil
}

func (d fakeDirectory) labelsOf(ids []uuid.UUID) map[uuid.UUID]string {
	out := map[uuid.UUID]string{}
	for _, id := range ids {
		if l, ok := d.labels[id]; ok {
			out[id] = l
		}
	}
	return out
}

func (d fakeDirectory) UserLabels(_ context.Context, ids []uuid.UUID) (map[uuid.UUID]string, error) {
	return d.labelsOf(ids), nil
}

func (d fakeDirectory) DepartmentLabels(_ context.Context, ids []uuid.UUID) (map[uuid.UUID]string, error) {
	return d.labelsOf(ids), nil
}

// withPeopleFields 给 deal 增加人员、部门、多人员字段（列与模型）。
func (e *testEnv) withPeopleFields(t *testing.T) {
	t.Helper()
	e.owner(t, `ALTER TABLE app_`+e.key+`.deal ADD COLUMN sales uuid, ADD COLUMN dept uuid, ADD COLUMN members uuid[]`)
	deal := e.app.Object("deal")
	deal.Fields = append(deal.Fields,
		&model.Field{ID: "fld_01JF8Z6X3T8ZK4MNT9Q2W7D020", Name: "sales", Title: "销售", Type: model.TypeUser},
		&model.Field{ID: "fld_01JF8Z6X3T8ZK4MNT9Q2W7D021", Name: "dept", Title: "所属部门", Type: model.TypeDepartment},
		&model.Field{ID: "fld_01JF8Z6X3T8ZK4MNT9Q2W7D022", Name: "members", Title: "成员", Type: model.TypeMultiuser})
	deal.CreateInput, deal.UpdateInput = createSchema(deal), updateSchema(deal)
}

func failuresByRow(out map[string]any) map[int]map[string]any {
	m := map[int]map[string]any{}
	for _, f := range out["failed"].([]any) {
		x := f.(map[string]any)
		m[int(x["row"].(float64))] = x
	}
	return m
}

// 导入按名称 / 业务编号解析人员、部门、关联；找不到或有歧义时逐行报错（第 7.12.1 节，ADR-053）。
func TestImportResolvesNames(t *testing.T) {
	e := newTestEnv(t)
	fs := &memFiles{}
	e.svc.d.Files = fs
	e.withPeopleFields(t)
	u1, u2, u3, d1, d2 := uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New()
	e.svc.d.Directory = fakeDirectory{
		users: map[string][]uuid.UUID{"张三": {u1}, "李四": {u2, u3}, "王五": {u2}},
		depts: map[string][]uuid.UUID{"销售部/华东": {d1}, "华东": {d1, d2}},
	}
	e.app.Object("customer").UniqueKeys = []string{"level"} // 唯一业务字段（测试中借用 level 列）
	c1 := e.seed(t, "customer", salesA, rec{"name": "c1"})
	c2 := e.seed(t, "customer", salesA, rec{"name": "c2", "level": "B"})
	e.seed(t, "customer", salesA, rec{"name": "dup", "level": "A"})
	e.seed(t, "customer", salesA, rec{"name": "dup"})
	e.seed(t, "customer", salesB, rec{"name": "hidden"}) // salesA 不可读

	csv := "\uFEFF名称,客户,相关客户,销售,所属部门,成员\n" +
		"ok1,c1,c1;B,张三,销售部/华东,张三；" + u3.String() + "\n" + // 第 2 行：全部解析成功（B 按唯一业务字段匹配 c2）
		"bad-user,c1,,李四,,\n" + // 第 3 行：人员重名
		"bad-ref,dup,,,,\n" + // 第 4 行：关联标题重名
		"missing-ref,hidden,,,,\n" + // 第 5 行：不可读即找不到
		"bad-dept,c1,,,华东,\n" + // 第 6 行：部门重名
		"bad-multi,A,c1;没有,赵六,,\n" // 第 7 行：A 按业务字段匹配 dup1；多值中一个找不到 + 人员找不到
	in := fs.put(salesA, "deals.csv", []byte(csv))
	res := e.mustInvoke(t, salesA, "deal", "import", `{"file_id":"`+in.String()+`"}`)
	out, err := e.runJob(t, res["jobId"].(string), nil)
	if err != nil || out["succeeded"] != 1.0 || len(out["failed"].([]any)) != 5 {
		t.Fatalf("precheck: %v %v", out, err)
	}
	fails := failuresByRow(out)
	want := map[int][]string{
		3: {"sales", "FieldValueAmbiguous", "有 2 位人员都叫 “李四”，请改填用户名或邮箱"},
		4: {"customer", "FieldValueAmbiguous", "有 2 条客户的名称都是 “dup”，请改填等级"},
		5: {"customer", "FieldValueNotFound", "找不到客户 “hidden”，请填写客户的名称或等级"},
		6: {"dept", "FieldValueAmbiguous", "有 2 个部门都叫 “华东”，请填写带上级的路径（如 “销售部/华东”）"},
	}
	for row, w := range want {
		f := fails[row]
		if f == nil || f["code"] != "validation_failed" {
			t.Fatalf("第 %d 行: %v", row, f)
		}
		fe := f["fieldErrors"].([]any)
		if len(fe) != 1 {
			t.Fatalf("第 %d 行: %v", row, fe)
		}
		x := fe[0].(map[string]any)
		if x["field"] != w[0] || x["reason"] != w[1] || x["message"] != w[2] {
			t.Errorf("第 %d 行: %v，期望 %v", row, x, w)
		}
		if !strings.Contains(f["message"].(string), w[2]) {
			t.Errorf("第 %d 行 message 应包含字段错误: %v", row, f["message"])
		}
	}
	if fe := fails[7]["fieldErrors"].([]any); len(fe) != 2 ||
		fe[0].(map[string]any)["message"] != "找不到客户 “没有”，请填写客户的名称或等级" ||
		fe[1].(map[string]any)["message"] != "找不到人员 “赵六”，请填写系统中的用户名、姓名或邮箱" {
		t.Errorf("第 7 行: %v", fe)
	}
	// 执行：成功行写入解析后的 ID
	res = e.mustInvoke(t, salesA, "deal", "import", `{"file_id":"`+in.String()+`","mode":"execute"}`)
	if out, err = e.runJob(t, res["jobId"].(string), nil); err != nil || out["created"] != 1.0 {
		t.Fatalf("execute: %v %v", out, err)
	}
	got := e.sysRows(t, `SELECT to_jsonb(d) FROM app_`+e.key+`.deal d WHERE name = 'ok1'`)
	if len(got) != 1 || got[0]["customer"] != c1.String() || got[0]["sales"] != u1.String() || got[0]["dept"] != d1.String() ||
		fmt.Sprint(got[0]["members"]) != fmt.Sprint([]any{u1.String(), u3.String()}) {
		t.Fatalf("%v", got)
	}
	if n := len(e.sysRows(t, `SELECT to_jsonb(m) FROM app_`+e.key+`.m2m_deal_contacts m WHERE target_id IN ($1, $2)`, c1, c2)); n != 2 {
		t.Fatalf("相关客户: %d", n)
	}
}

// 导出默认输出可读名称，导出的文件可原样导入（第 7.12.2 节，ADR-053）；raw_ids 时输出 ID。
func TestExportReadableNamesRoundTrip(t *testing.T) {
	e := newTestEnv(t)
	if err := store.InTx(context.Background(), e.env.Runtime, store.TxOptions{Role: store.RolePlatformRW}, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `DELETE FROM platform.quota_usage WHERE user_id = $1 AND kind = 'export_rows'`, salesA)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	fs := &memFiles{}
	e.svc.d.Files = fs
	e.withPeopleFields(t)
	u1, u2, d1 := uuid.New(), uuid.New(), uuid.New()
	e.svc.d.Directory = fakeDirectory{
		users:  map[string][]uuid.UUID{"张三": {u1}, "李四（ls）": {u2}},
		depts:  map[string][]uuid.UUID{"销售部/华东": {d1}},
		labels: map[uuid.UUID]string{u1: "张三", u2: "李四（ls）", d1: "销售部/华东"},
	}
	e.app.Object("customer").UniqueKeys = []string{"level"}
	c1 := e.seed(t, "customer", salesA, rec{"name": "c1"})
	dupA := e.seed(t, "customer", salesA, rec{"name": "dup", "level": "A"})
	dupX := e.seed(t, "customer", salesA, rec{"name": "dup"})
	deal := e.seed(t, "deal", salesA, rec{"name": "导出", "customer": c1, "sales": u1, "dept": d1, "members": []uuid.UUID{u1, u2}})
	e.seed(t, "deal", salesA, rec{"name": "导出2", "customer": dupA})
	e.seed(t, "deal", salesA, rec{"name": "导出3", "customer": dupX})
	e.migrator(t, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO app_`+e.key+`.m2m_deal_contacts VALUES ($1, $2), ($1, $3)`, deal, c1, dupA)
		return err
	})
	fields := `["name","customer","contacts","sales","dept","members"]`
	res := e.mustInvoke(t, salesA, "deal", "export", `{"fields":`+fields+`,"sort":[{"field":"name"}]}`)
	out, err := e.runJob(t, res["jobId"].(string), nil)
	if err != nil {
		t.Fatal(err)
	}
	data := fs.files[uuid.MustParse(out["fileId"].(string))].data
	rows := readCSV(t, data)
	contacts := strings.Split(rows[1][2], ";")
	sort.Strings(contacts)
	if len(rows) != 4 || rows[1][1] != "c1" || !slices.Equal(contacts, []string{"A", "c1"}) || rows[1][3] != "张三" ||
		rows[1][4] != "销售部/华东" || rows[1][5] != "张三;李四（ls）" || rows[2][1] != "A" || rows[3][1] != dupX.String() {
		t.Fatalf("%q", rows)
	}
	// 原样导入（预检）全部通过
	in := fs.put(salesA, "back.csv", data)
	res = e.mustInvoke(t, salesA, "deal", "import", `{"file_id":"`+in.String()+`"}`)
	if out, err = e.runJob(t, res["jobId"].(string), nil); err != nil || out["succeeded"] != 3.0 {
		t.Fatalf("往返: %v %v", out, err)
	}
	// raw_ids：一律输出 ID
	res = e.mustInvoke(t, salesA, "deal", "export", `{"fields":["name","customer","sales"],"sort":[{"field":"name"}],"raw_ids":true}`)
	if out, err = e.runJob(t, res["jobId"].(string), nil); err != nil {
		t.Fatal(err)
	}
	rows = readCSV(t, fs.files[uuid.MustParse(out["fileId"].(string))].data)
	if rows[1][1] != c1.String() || rows[1][2] != u1.String() {
		t.Fatalf("raw_ids: %q", rows)
	}
}

// 导入模板（mode: template，ADR-054）：不需要 file_id，生成只有表头的 XLSX（可导入字段的标题），只有本人可下载。
func TestImportTemplate(t *testing.T) {
	e := newTestEnv(t)
	fs := &memFiles{}
	e.svc.d.Files = fs
	if _, err := e.invoke(t, salesA, "deal", "import", `{"mode":"precheck"}`); codeOf(err) != contract.CodeInvalidInput {
		t.Fatalf("precheck 必须给 file_id: %v", err)
	}
	res := e.mustInvoke(t, salesA, "deal", "import", `{"mode":"template"}`)
	out, err := e.runJob(t, res["jobId"].(string), nil)
	if err != nil || out["name"] != "交易-导入模板.xlsx" {
		t.Fatalf("%v %v", out, err)
	}
	f := fs.files[uuid.MustParse(out["fileId"].(string))]
	if f.owner != salesA || f.mime != mimeXLSX {
		t.Fatalf("%+v", f)
	}
	x, err := excelize.OpenReader(bytes.NewReader(f.data))
	if err != nil {
		t.Fatal(err)
	}
	rows, err := x.GetRows(x.GetSheetName(0))
	if err != nil || len(rows) != 1 || strings.Join(rows[0], "|") != "名称|金额|理由|客户|相关客户" {
		t.Fatalf("%q %v", rows, err)
	}
	// 没有 create 权限：forbidden
	e.svc.d.Decider = fakeDecider{noRead: map[string]bool{salesB.String(): true}}
	if _, err := e.invoke(t, salesB, "deal", "import", `{"mode":"template"}`); codeOf(err) != contract.CodeForbidden {
		t.Fatalf("%v", err)
	}
}
