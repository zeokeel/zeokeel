package dsl

import (
	"slices"
	"strings"
	"testing"
)

func TestApplicationDefaults(t *testing.T) {
	var s ApplicationSpec
	if !s.HistoryEnabled() || s.MCPExposure() != "progressive" || s.AliasDaysOrDefault() != 30 || s.TrashDaysOrDefault() != 30 {
		t.Fatal("默认值")
	}
	f, seven, zero := false, 7, 0
	s = ApplicationSpec{RecordHistory: &Toggle{Enabled: &f}, MCP: &AppMCP{Exposure: "full"},
		Retention: &Retention{TrashDays: &seven, AliasDays: &zero}}
	if s.HistoryEnabled() || s.MCPExposure() != "full" || s.AliasDaysOrDefault() != 0 || s.TrashDaysOrDefault() != 7 {
		t.Fatal("显式值")
	}
}

func TestRiskRank(t *testing.T) {
	if !(RiskRank(RiskLow) < RiskRank(RiskMedium) && RiskRank(RiskMedium) < RiskRank(RiskHigh) &&
		RiskRank(RiskHigh) < RiskRank(RiskCritical)) || RiskRank("x") != 0 {
		t.Fatal("RiskRank")
	}
}

func TestDiagnosticsHelpers(t *testing.T) {
	ds := Diagnostics{
		{Severity: SeverityWarning, Step: 4, Message: "w"},
		{Severity: SeverityError, Step: 2, Doc: 1, Line: 3, Column: 2, Kind: KindObject, Name: "o", Path: "/spec", Message: "e"},
	}
	if !ds.HasErrors() || len(ds.Errors()) != 1 || len(ds.Warnings()) != 1 {
		t.Fatal("过滤")
	}
	ds.Sort()
	if ds[0].Step != 2 {
		t.Fatal("排序")
	}
	if ds[0].String() != "3:2 Object/o /spec: e" || !strings.Contains(ds.Error(), "警告：w") {
		t.Fatalf("%q / %q", ds[0].String(), ds.Error())
	}
	if (Diagnostics{{Severity: SeverityWarning}}).HasErrors() {
		t.Fatal("警告不是错误")
	}
}

func TestDocumentAccessors(t *testing.T) {
	docs, _ := Parse([]byte(m1App))
	if docs[0].ID() != "app_01JF8Z6X3T8ZK4MNT9Q2W7E400" || docs[0].APIVersion() != "paas.example.com/v1" {
		t.Fatal("访问器")
	}
	if !TypeMoney.Known() || LogicalType("x").Known() {
		t.Fatal("Known")
	}
	if ToolNameOf("dsl.draft.save") != "dsl_draft_save" {
		t.Fatal("ToolNameOf")
	}
	o := docs[2].Resource.(*Object)
	if o.Field("nope") != nil || o.Field("name").IsSensitive() || o.Field("name").IsComputed() {
		t.Fatal("字段辅助")
	}
	if got := strings.Join(o.Field("stage").EnumValues(), ","); got != "lead,won,lost" {
		t.Fatal(got)
	}
	if len(PlatformEventTypes("paas.example.com")) != 9 || !slices.Contains(PlatformEventTypes("a.b"), "b.a.inbound.received") || PlatformEventTypes("a.b")[0] != "b.a.record.created" {
		t.Fatal("PlatformEventTypes")
	}
	if SchemaFileName(KindObject) != "object.schema.json" {
		t.Fatal("SchemaFileName")
	}
}

func TestDocumentPosRootFallback(t *testing.T) {
	d := &Document{StartLine: 5, pos: map[string]Pos{}}
	if p := d.Pos("/a/b"); p.Line != 5 || p.Column != 1 {
		t.Fatal(p)
	}
}
