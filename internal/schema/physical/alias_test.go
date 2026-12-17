package physical_test

import (
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/internal/schema/physical"
	st "github.com/zeokeel/zeokeel/internal/schema/schematest"
)

func compileWith(t *testing.T, src string, prev *physical.Model, now time.Time) *physical.Model {
	t.Helper()
	app := st.App(t, src)
	m, err := physical.Compile(app, physical.Options{Key: st.Key, Content: st.Content(t, src), Policies: &st.Policies{}, Prev: prev, Now: now})
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// 改名：旧名作为别名保留 retention.aliasDays 天（第 00 章术语、第 6.5 节第 3 条）；期满后不再沿用；改回原名时去掉该别名。
func TestCompileRenameAliases(t *testing.T) {
	now := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	v1 := st.Join(st.Application, st.Customer)
	m1 := compileWith(t, v1, nil, now)
	if len(m1.Tables[st.CustomerID].Aliases) != 0 {
		t.Fatal("新表不应有别名")
	}
	v2 := st.Replace(st.Replace(v1, "name: customer\n", "name: client\n"), "      name: {", "      title2: {")
	v2 = st.Replace(v2, "titleField: name", "titleField: title2")
	v2 = st.Replace(v2, "required: [name]", "required: [title2]")
	m2 := compileWith(t, v2, m1, now)
	tb := m2.Tables[st.CustomerID]
	want := now.Add(30 * 24 * time.Hour)
	if len(tb.Aliases) != 1 || tb.Aliases[0].Name != "customer" || !tb.Aliases[0].Until.Equal(want) {
		t.Fatalf("表别名 = %+v", tb.Aliases)
	}
	c := tb.ColumnByField(st.CustNameID)
	if c.Name != "title2" || len(c.Aliases) != 1 || c.Aliases[0].Name != "name" || !c.Aliases[0].Until.Equal(want) {
		t.Fatalf("列别名 = %+v", c)
	}
	if got := tb.ActiveAliases(now.Add(time.Hour)); len(got) != 1 || tb.ActiveAliases(want) != nil {
		t.Fatalf("ActiveAliases = %v", got)
	}
	// 再次发布（未改名）：沿用未过期的别名。
	m3 := compileWith(t, v2, m2, now.Add(24*time.Hour))
	if len(m3.Tables[st.CustomerID].Aliases) != 1 {
		t.Fatal("未过期的别名应沿用")
	}
	// 期满后清理。
	m4 := compileWith(t, v2, m3, want.Add(time.Second))
	if len(m4.Tables[st.CustomerID].Aliases) != 0 || len(m4.Tables[st.CustomerID].ColumnByField(st.CustNameID).Aliases) != 0 {
		t.Fatal("过期的别名应去掉")
	}
	// 改回原名：别名去掉，新的旧名成为别名。
	m5 := compileWith(t, v1, m3, now.Add(48*time.Hour))
	tb5 := m5.Tables[st.CustomerID]
	if len(tb5.Aliases) != 1 || tb5.Aliases[0].Name != "client" {
		t.Fatalf("改回原名后的别名 = %+v", tb5.Aliases)
	}
	// aliasDays: 0 不保留别名。
	v0 := st.Replace(v2, "  timezone: Asia/Shanghai\n", "  timezone: Asia/Shanghai\n  retention: {aliasDays: 0}\n")
	m6 := compileWith(t, v0, m1, now)
	if len(m6.Tables[st.CustomerID].Aliases) != 0 {
		t.Fatal("aliasDays = 0 时不保留别名")
	}
}

// 新增或修改公式字段：CalcRev + 1，列为 backfilling（第 6.3、6.6.2、6.11.1 节）；新表不需要回填。
func TestCompileCalcRev(t *testing.T) {
	now := time.Now()
	v1 := st.Join(st.Application, st.Customer)
	m1 := compileWith(t, v1, nil, now)
	f := "      score: {type: integer, title: 分, readOnly: true, x-zeokeel-formula: \"1\", x-zeokeel-id: " + st.CustPhoneID + "}\n"
	v2 := v1 + f
	newTable := compileWith(t, v2, nil, now)
	if newTable.Tables[st.CustomerID].CalcRev != 0 || newTable.Tables[st.CustomerID].ColumnByField(st.CustPhoneID).Transition != physical.TransitionActive {
		t.Fatal("新表不需要回填")
	}
	m2 := compileWith(t, v2, m1, now)
	tb := m2.Tables[st.CustomerID]
	if tb.CalcRev != 1 || tb.ColumnByField(st.CustPhoneID).Transition != physical.TransitionBackfilling {
		t.Fatalf("新增公式: rev=%d %+v", tb.CalcRev, tb.ColumnByField(st.CustPhoneID))
	}
	// 定义未变：沿用。
	m2.Tables[st.CustomerID].ColumnByField(st.CustPhoneID).Transition = physical.TransitionActive
	m3 := compileWith(t, v2, m2, now)
	if m3.Tables[st.CustomerID].CalcRev != 1 || m3.Tables[st.CustomerID].ColumnByField(st.CustPhoneID).Transition != physical.TransitionActive {
		t.Fatal("定义未变时不应改变")
	}
	// 修改公式。
	m4 := compileWith(t, st.Replace(v2, `x-zeokeel-formula: "1"`, `x-zeokeel-formula: "2"`), m3, now)
	if m4.Tables[st.CustomerID].CalcRev != 2 || m4.Tables[st.CustomerID].ColumnByField(st.CustPhoneID).Transition != physical.TransitionBackfilling {
		t.Fatal("修改公式应 CalcRev + 1")
	}
}

// 缩短 retention.aliasDays：已有别名的截止时间收紧到 "本次发布时间 + 新天数"；改为 0 时本次发布即去掉全部别名（第 6.5 节）。
func TestCompileAliasDaysShortened(t *testing.T) {
	now := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	v1 := st.Join(st.Application, st.Customer)
	m1 := compileWith(t, v1, nil, now)
	v2 := st.Replace(v1, "name: customer\n", "name: client\n")
	m2 := compileWith(t, v2, m1, now)
	later := now.Add(24 * time.Hour)
	v7 := st.Replace(v2, "  timezone: Asia/Shanghai\n", "  timezone: Asia/Shanghai\n  retention: {aliasDays: 7}\n")
	m3 := compileWith(t, v7, m2, later)
	if as := m3.Tables[st.CustomerID].Aliases; len(as) != 1 || !as[0].Until.Equal(later.Add(7*24*time.Hour)) {
		t.Fatalf("缩短后的别名 = %+v", as)
	}
	v0 := st.Replace(v2, "  timezone: Asia/Shanghai\n", "  timezone: Asia/Shanghai\n  retention: {aliasDays: 0}\n")
	if as := compileWith(t, v0, m2, later).Tables[st.CustomerID].Aliases; len(as) != 0 {
		t.Fatalf("aliasDays = 0 时应去掉全部别名: %+v", as)
	}
	// 延长不影响已有别名的截止时间。
	v90 := st.Replace(v2, "  timezone: Asia/Shanghai\n", "  timezone: Asia/Shanghai\n  retention: {aliasDays: 90}\n")
	if as := compileWith(t, v90, m2, later).Tables[st.CustomerID].Aliases; len(as) != 1 || !as[0].Until.Equal(now.Add(30*24*time.Hour)) {
		t.Fatalf("延长后的别名 = %+v", as)
	}
}

// DropExpiredAliases 去掉 now 时已期满的表别名与列别名，返回去掉的个数（别名期满清理，第 6.5 节）。
func TestDropExpiredAliases(t *testing.T) {
	now := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	m := &physical.Model{Tables: map[string]*physical.Table{"o": {Name: "t",
		Aliases: []physical.Alias{{Name: "a", Until: now}, {Name: "b", Until: now.Add(time.Hour)}},
		Columns: []*physical.Column{{Name: "c", Aliases: []physical.Alias{{Name: "d", Until: now.Add(-time.Hour)}}}}}},
		M2M: map[string]*physical.Table{"m": {Name: "m", Aliases: []physical.Alias{{Name: "x", Until: now}}}}}
	if n := m.DropExpiredAliases(now); n != 3 {
		t.Fatalf("去掉 = %d", n)
	}
	if len(m.Tables["o"].Aliases) != 1 || m.Tables["o"].Columns[0].Aliases != nil || m.M2M["m"].Aliases != nil {
		t.Fatalf("剩余 = %+v", m.Tables["o"])
	}
	if n := m.DropExpiredAliases(now); n != 0 {
		t.Fatalf("再次 = %d", n)
	}
}
