package printtpl

import (
	"slices"
	"testing"
	"time"
)

func TestMoneyNumberPercent(t *testing.T) {
	for in, want := range map[any]string{"1234567.891": "1,234,567.89", "0": "0.00", 12.5: "12.50", "-1234.005": "-1,234.01", int64(7): "7.00", "": ""} {
		if got := money(in); got != want {
			t.Errorf("money(%v) = %q，期望 %q", in, got, want)
		}
	}
	if got := money(nil); got != "" {
		t.Errorf("money(nil) = %q", got)
	}
	if got := number("1234.5000"); got != "1,234.5" {
		t.Errorf("number = %q", got)
	}
	if got := number("1234.5", 2); got != "1,234.50" {
		t.Errorf("number(2) = %q", got)
	}
	if got := number(3); got != "3" {
		t.Errorf("number(int) = %q", got)
	}
	if got := percent(0.156); got != "15.6%" {
		t.Errorf("percent = %q", got)
	}
	if got := percent("0.5", 1); got != "50.0%" {
		t.Errorf("percent(1) = %q", got)
	}
}

func TestSum(t *testing.T) {
	lines := []Record{{"amount": "12.30"}, {"amount": "1.2"}, {"amount": 0.1}, {"amount": nil}, {}}
	if got := sum(lines, "amount"); got != "13.60" {
		t.Errorf("sum = %q", got)
	}
	if got := sum([]any{map[string]any{"q": 2}, map[string]any{"q": "3"}}, "q"); got != "5" {
		t.Errorf("sum(any) = %q", got)
	}
	if got := sum(nil, "q"); got != "0" {
		t.Errorf("sum(nil) = %q", got)
	}
}

func TestDates(t *testing.T) {
	sh, _ := time.LoadLocation("Asia/Shanghai")
	f := newFuncs(Options{TimeZone: sh})
	date := f["date"].(func(any, ...string) string)
	datetime := f["datetime"].(func(any, ...string) string)
	if got := date("2026-12-31"); got != "2026-12-31" {
		t.Errorf("date = %q", got)
	}
	// UTC 16:30 是上海次日 00:30
	if got := date("2026-12-31T16:30:00Z"); got != "2027-01-01" {
		t.Errorf("date(rfc3339) = %q", got)
	}
	if got := datetime("2026-12-31T16:30:00Z"); got != "2027-01-01 00:30" {
		t.Errorf("datetime = %q", got)
	}
	if got := date(time.Date(2026, 1, 2, 0, 0, 0, 0, sh), "2006年01月02日"); got != "2026年01月02日" {
		t.Errorf("date(layout) = %q", got)
	}
	if got := date(nil); got != "" {
		t.Errorf("date(nil) = %q", got)
	}
	if got := date("not a date"); got != "not a date" {
		t.Errorf("date(bad) = %q", got)
	}
}

func TestLabelDefaultSeqLink(t *testing.T) {
	f := newFuncs(Options{BaseURL: "https://erp.example.com/", App: "purchase", Object: "purchase_order",
		Labels: map[string]map[string]string{"status": {"draft": "草稿"}}})
	label := f["label"].(func(string, any) string)
	if got := label("status", "draft"); got != "草稿" {
		t.Errorf("label = %q", got)
	}
	if got := label("status", "x"); got != "x" {
		t.Errorf("label(未知) = %q", got)
	}
	if got := label("status", nil); got != "" {
		t.Errorf("label(nil) = %q", got)
	}
	def := f["default"].(func(any, any) any)
	if def("无", "") != "无" || def("无", nil) != "无" || def("无", "a") != "a" {
		t.Error("default 行为不对")
	}
	if seq(0) != 1 || seq(4) != 5 {
		t.Error("seq 行为不对")
	}
	link := f["link"].(func(any) string)
	if got := link(Record{"id": "r1"}); got != "https://erp.example.com/a/purchase/objects/purchase_order/r1" {
		t.Errorf("link = %q", got)
	}
	if got := link("r2"); got != "https://erp.example.com/a/purchase/objects/purchase_order/r2" {
		t.Errorf("link(id) = %q", got)
	}
}

func TestFuncNames(t *testing.T) {
	got := FuncNames()
	if len(got) != len(newFuncs(Options{})) || !slices.IsSorted(got) {
		t.Fatalf("FuncNames = %v", got)
	}
}
