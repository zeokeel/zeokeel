package naming

import (
	"strings"
	"testing"
)

const (
	objID = "obj_01JF8Z6X3T8ZK4MNT9Q2W7E4R5"
	fldID = "fld_01JF8Z7A00000000A1B2C3D4E5"
	idxID = "idx_01JF8Z9A00000000F6G7H8J9K0"
	migID = "mig_01JG2K8M4N6P8R0T2V4X6Z8B1C"
)

func TestNewIDHasPrefixAndIsValid(t *testing.T) {
	for _, p := range AllPrefixes {
		id := NewID(p)
		if !strings.HasPrefix(id, p) || len(id) != len(p)+26 {
			t.Fatalf("NewID(%q) = %q", p, id)
		}
		if err := CheckID(id, p); err != nil {
			t.Fatalf("CheckID(%q): %v", id, err)
		}
	}
	a, b := NewID(PrefixField), NewID(PrefixField)
	if a == b {
		t.Fatal("两次生成的 ID 相同")
	}
}

func TestCheckID(t *testing.T) {
	cases := []struct {
		id, prefix string
		ok         bool
	}{
		{objID, PrefixObject, true},
		{objID, PrefixField, false},
		{"obj_01jf8z6x3t8zk4mnt9q2w7e4r5", PrefixObject, false}, // 小写
		{"obj_01JF8Z6X3T8ZK4MNT9Q2W7E4R", PrefixObject, false},  // 25 位
		{"obj_01JF8Z6X3T8ZK4MNT9Q2W7E4RU", PrefixObject, false}, // U 不在 Crockford 字母表
		{"obj_81JF8Z6X3T8ZK4MNT9Q2W7E4R5", PrefixObject, false}, // 溢出
		{AdminRoleID, PrefixRole, false},                        // 保留常量不得被 DSL 使用
		{"xyz_01JF8Z6X3T8ZK4MNT9Q2W7E4R5", "", false},
	}
	for _, c := range cases {
		err := CheckID(c.id, c.prefix)
		if (err == nil) != c.ok {
			t.Errorf("CheckID(%q,%q) = %v, want ok=%v", c.id, c.prefix, err, c.ok)
		}
	}
	if err := CheckID(objID, ""); err != nil {
		t.Errorf("任意已知前缀应通过: %v", err)
	}
}

func TestShortCode(t *testing.T) {
	got, err := ShortCode(objID)
	if err != nil || got != "t9q2w7e4r5" {
		t.Fatalf("ShortCode = %q, %v", got, err)
	}
	got, _ = ShortCode(migID)
	if got != "2v4x6z8b1c" {
		t.Fatalf("迁移短码 = %q", got)
	}
	if _, err := ShortCode(AdminRoleID); err == nil {
		t.Fatal("rol_admin 没有短码")
	}
	if _, err := ShortCode("bad"); err == nil {
		t.Fatal("非法 ID 应报错")
	}
}

func TestCheckAPIName(t *testing.T) {
	ok := []string{"a", "opportunity_line", "a1", "x9_y2", strings.Repeat("a", 48)}
	bad := []string{"", "A", "1a", "_a", "a_", "a__b", "a-b", strings.Repeat("a", 49), "中文"}
	for _, n := range ok {
		if err := CheckAPIName(n); err != nil {
			t.Errorf("%q: %v", n, err)
		}
	}
	for _, n := range bad {
		if err := CheckAPIName(n); err == nil {
			t.Errorf("%q 应非法", n)
		}
	}
}

func TestCheckAppKey(t *testing.T) {
	for _, k := range []string{"crm", "oa", "a1234567890123456789012x"} {
		if err := CheckAppKey(k); err != nil {
			t.Errorf("%q: %v", k, err)
		}
	}
	for _, k := range []string{"c", "Crm", "1crm", "crm_x", "a12345678901234567890123x", "platform", "admin", "bi"} {
		if err := CheckAppKey(k); err == nil {
			t.Errorf("%q 应非法", k)
		}
	}
}

func TestReservedNames(t *testing.T) {
	if !IsReservedDomainName("approval") || IsReservedDomainName("customer") {
		t.Fatal("领域保留名")
	}
	if !IsGeneratedVerb("bulk_transition") || IsGeneratedVerb("win") {
		t.Fatal("生成动词")
	}
	for _, n := range []string{"id", "created_at", "row_version", "deleted_by", "_calc_rev", "xmin", "tableoid", "_x"} {
		if !IsReservedFieldName(n) {
			t.Errorf("%q 应为保留字段名", n)
		}
	}
	if IsReservedFieldName("name") {
		t.Fatal("name 不是保留名")
	}
	if len(SystemColumns) != 10 {
		t.Fatalf("系统列应为 10 个（含 _calc_rev），实际 %d", len(SystemColumns))
	}
}

func TestDerivedNames(t *testing.T) {
	cases := []struct {
		name string
		got  func() (string, error)
		want string
	}{
		{"pk", func() (string, error) { return PrimaryKeyName(objID) }, "pk_t9q2w7e4r5"},
		{"sys_owner", func() (string, error) { return SysIndexName(objID, SysIndexOwner) }, "ix_t9q2w7e4r5_sys_owner"},
		{"sys_upd", func() (string, error) { return SysIndexName(objID, SysIndexUpdated) }, "ix_t9q2w7e4r5_sys_upd"},
		{"sys_crt", func() (string, error) { return SysIndexName(objID, SysIndexCreated) }, "ix_t9q2w7e4r5_sys_crt"},
		{"index", func() (string, error) { return IndexName(objID, idxID, false) }, "ix_t9q2w7e4r5_f6g7h8j9k0"},
		{"unique", func() (string, error) { return IndexName(objID, idxID, true) }, "ux_t9q2w7e4r5_f6g7h8j9k0"},
		{"fkidx", func() (string, error) { return FKIndexName(objID, fldID) }, "ix_t9q2w7e4r5_a1b2c3d4e5"},
		{"gin", func() (string, error) { return GINIndexName(objID, fldID) }, "gx_t9q2w7e4r5_a1b2c3d4e5"},
		{"autonum", func() (string, error) { return AutonumberIndexName(objID, fldID) }, "ux_t9q2w7e4r5_a1b2c3d4e5"},
		{"fk", func() (string, error) { return ForeignKeyName(objID, fldID) }, "fk_t9q2w7e4r5_a1b2c3d4e5"},
		{"nn", func() (string, error) { return NotNullName(objID, fldID) }, "nn_t9q2w7e4r5_a1b2c3d4e5"},
		{"rls", func() (string, error) { return RLSPolicyName(objID) }, "rls_t9q2w7e4r5"},
		{"tg", func() (string, error) { return TransitionTriggerName(objID, migID) }, "tg_t9q2w7e4r5_2v4x6z8b1c"},
		{"rollup", func() (string, error) { return RollupFunctionName(objID, fldID) }, "rollup_t9q2w7e4r5_a1b2c3d4e5"},
		{"m2m", func() (string, error) { return M2MTableName(objID, fldID) }, "m2m_t9q2w7e4r5_a1b2c3d4e5"},
		{"trash", func() (string, error) { return TrashColumnName(fldID) }, "_trash_a1b2c3d4e5"},
		{"bidx", func() (string, error) { return BlindIndexColumnName(fldID) }, "_bidx_a1b2c3d4e5"},
		{"bidx index", func() (string, error) { return BlindIndexName(objID, fldID) }, "bx_t9q2w7e4r5_a1b2c3d4e5"},
		{"bak", func() (string, error) { return BackupTableName(migID, objID) }, "bak_2v4x6z8b1c_t9q2w7e4r5"},
		{"mig", func() (string, error) { return MigColumnName(fldID, migID) }, "_mig_a1b2c3d4e5_2v4x6z8b1c"},
	}
	for _, c := range cases {
		got, err := c.got()
		if err != nil || got != c.want {
			t.Errorf("%s = %q, %v; want %q", c.name, got, err, c.want)
		}
	}
	if _, err := PrimaryKeyName("bad"); err == nil {
		t.Error("非法 ID 应报错")
	}
	if _, err := FKIndexName(objID, "bad"); err == nil {
		t.Error("非法字段 ID 应报错")
	}
}

func TestAutoIndexIDs(t *testing.T) {
	if AutoID(AutoPK, objID) != "auto:pk:"+objID || AutoID(AutoGIN, fldID) != "auto:gin:"+fldID {
		t.Fatal("AutoID")
	}
	for _, k := range []AutoKind{AutoPK, AutoSysOwner, AutoSysUpdated, AutoSysCreated, AutoFK, AutoGIN, AutoAutonumber} {
		if !strings.HasPrefix(AutoID(k, "x"), "auto:") {
			t.Fatal(k)
		}
	}
}

func TestTableColumnSchemaNames(t *testing.T) {
	if TableName("opportunity") != "opportunity" || ColumnName("amount") != "amount" {
		t.Fatal("表名、列名 = api_name")
	}
	if AppSchema("crm") != "app_crm" || SysSchema("crm") != "app_crm_sys" || TrashSchema("crm") != "app_crm_trash" || BISchema("crm") != "app_crm_bi" {
		t.Fatal("schema 名")
	}
	if SysColumnFieldID("id") != "sys:id" {
		t.Fatal("系统列 FieldID")
	}
}

func TestBIViewNames(t *testing.T) {
	if BIViewName("opportunity") != "opportunity" {
		t.Fatal("BI 视图名")
	}
	n, err := BIM2MViewName("opportunity", "tags")
	if err != nil || n != "opportunity__tags" {
		t.Fatalf("%q %v", n, err)
	}
	if _, err := BIM2MViewName(strings.Repeat("a", 40), strings.Repeat("b", 22)); err == nil {
		t.Fatal("64 字节应报错")
	}
	if _, err := BIM2MViewName(strings.Repeat("a", 40), strings.Repeat("b", 21)); err != nil {
		t.Fatal("63 字节应通过")
	}
}

func TestReverseGroup(t *testing.T) {
	if ReverseGroup("paas.example.com") != "com.example.paas" {
		t.Fatal("ReverseGroup")
	}
}

func TestCheckAPIGroup(t *testing.T) {
	for _, g := range []string{"paas.example.com", "a.b", "x-1.y"} {
		if err := CheckAPIGroup(g); err != nil {
			t.Errorf("%q: %v", g, err)
		}
	}
	for _, g := range []string{"", "example", "Paas.example.com", "a_b.com", strings.Repeat("a", 62) + ".b", "a..b", ".a.b", "a.b.",
		"-a.example.com", "a-.example.com"} {
		if err := CheckAPIGroup(g); err == nil {
			t.Errorf("%q 应非法", g)
		}
	}
	if err := CheckAPIGroup("-a.example.com"); err == nil || !strings.Contains(err.Error(), "API 组名") {
		t.Errorf("错误消息应含「API 组名」: %v", err)
	}
	if err := CheckAppKey("platform"); err == nil || !strings.Contains(err.Error(), "应用 key") {
		t.Errorf("错误消息应含「应用 key」: %v", err)
	}
}

func TestIsSystemColumn(t *testing.T) {
	if !IsSystemColumn("owner_id") || IsSystemColumn("xmin") {
		t.Fatal("IsSystemColumn")
	}
}
