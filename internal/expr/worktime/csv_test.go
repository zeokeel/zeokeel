package worktime

import (
	"strings"
	"testing"
)

func TestParseDaysCSV(t *testing.T) {
	src := "\ufeff日期,类型,时段,说明\n" +
		"2026-10-01,holiday,,国庆节\n" +
		"2026-10-02,放假,,\n" +
		"2026-10-10,workday,,调休\n" +
		"2026-10-11,上班,09:00-12:00;13:00-17:00,调休半天\n" +
		"\n" +
		"2026/10/12 , holiday ,,\n"
	rows, err := ParseDaysCSV(strings.NewReader(src))
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 5 {
		t.Fatalf("应解析 5 行：%+v", rows)
	}
	if rows[0].Date != "2026-10-01" || rows[0].Kind != Holiday || rows[0].Note != "国庆节" {
		t.Errorf("%+v", rows[0])
	}
	if rows[1].Kind != Holiday || rows[2].Kind != Workday {
		t.Errorf("中文类型：%+v %+v", rows[1], rows[2])
	}
	if len(rows[3].Hours) != 2 || rows[3].Hours[1] != (Span{780, 1020}) {
		t.Errorf("时段：%+v", rows[3])
	}
	if rows[4].Date != "2026-10-12" {
		t.Errorf("斜杠日期应规范化：%+v", rows[4])
	}
}

func TestParseDaysCSVNoHeader(t *testing.T) {
	rows, err := ParseDaysCSV(strings.NewReader("2027-01-01,holiday\n"))
	if err != nil || len(rows) != 1 {
		t.Fatalf("%v %v", rows, err)
	}
}

func TestParseDaysCSVErrors(t *testing.T) {
	bad := map[string]string{
		"重复日期":    "2026-10-01,holiday\n2026-10-01,workday\n",
		"非法日期":    "2026-13-01,holiday\n",
		"非法类型":    "2026-10-01,vacation\n",
		"非法时段":    "2026-10-11,workday,12:00-09:00\n",
		"放假带时段":   "2026-10-11,holiday,09:00-12:00\n",
		"时段格式":    "2026-10-11,workday,09:00~12:00\n",
		"列数不足":    "2026-10-11\n",
		"超过 1000": strings.Repeat("2026-10-11,holiday\n", 0),
	}
	delete(bad, "超过 1000")
	for name, src := range bad {
		_, err := ParseDaysCSV(strings.NewReader(src))
		if err == nil {
			t.Errorf("%s：应报错", name)
			continue
		}
		if !strings.Contains(err.Error(), "第") {
			t.Errorf("%s：错误应指明行号：%v", name, err)
		}
	}
	var b strings.Builder
	for i := 0; i < MaxCSVRows+1; i++ {
		b.WriteString("2026-01-01,holiday\n")
	}
	if _, err := ParseDaysCSV(strings.NewReader(b.String())); err == nil {
		t.Error("超过行数上限应报错")
	}
}
