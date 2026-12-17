package main

import (
	"reflect"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/dsl/templates"
	"github.com/zeokeel/zeokeel/internal/data/sample"
)

// 模板示例数据（第 14.8.1 节）转换为生成器的记录：'@<_id>' → sample.Ref，相对时间按应用时区换算，"$me" 保留。
func TestSampleRecords(t *testing.T) {
	loc, _ := time.LoadLocation("Asia/Shanghai")
	now := time.Date(2026, 12, 10, 20, 0, 0, 0, time.UTC) // 上海已是 12-11
	in := map[string][]templates.Sample{"contact": {{ID: "c1", Fields: map[string]any{
		"name": "张三", "since": "$today-3", "met_at": "$now+2h", "owner": "$me", "customer": "@acme",
		"tags": []any{"@a", "@b"}, "score": 3,
	}}}}
	out, err := sampleRecords(in, now, loc)
	if err != nil {
		t.Fatal(err)
	}
	got := out["contact"][0]
	want := map[string]any{"name": "张三", "since": "2026-12-08", "met_at": "2026-12-11T06:00:00+08:00", "owner": "$me",
		"customer": sample.Ref("acme"), "tags": []any{sample.Ref("a"), sample.Ref("b")}, "score": 3}
	if got.ID != "c1" || !reflect.DeepEqual(got.Fields, want) {
		t.Fatalf("%#v", got)
	}
	if _, err := sampleRecords(map[string][]templates.Sample{"x": {{Fields: map[string]any{"d": "$today+x"}}}}, now, loc); err == nil {
		t.Fatal("非法相对时间应报错")
	}
}

// 内置模板（origin = template:<名>）的示例数据；其他来源或模板不存在时没有示例数据。
func TestTemplateSamplesForOrigin(t *testing.T) {
	now := time.Now()
	recs, err := templateSamples("template:crm", now, time.UTC)
	if err != nil || len(recs["customer"]) == 0 {
		t.Fatalf("%v %v", len(recs), err)
	}
	for _, origin := range []string{"blank", "ai", "template:nope", ""} {
		recs, err := templateSamples(origin, now, time.UTC)
		if err != nil || recs != nil {
			t.Fatalf("%s: %v %v", origin, recs, err)
		}
	}
}
