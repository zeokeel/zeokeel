package worktime

import (
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"
)

// MaxCSVRows 是一次导入的最大行数。
const MaxCSVRows = 1000

// DayRow 是 CSV 导入的一行特殊日期。
type DayRow struct {
	Date  string // DateLayout
	Kind  DayKind
	Hours []Span
	Note  string
}

// ParseDaysCSV 解析节假日 CSV（ADR-090）：每行 "日期,类型,时段,说明"，首行可为表头。
// 日期为 2026-10-01 或 2026/10/01；类型为 holiday / workday（或 放假 / 上班）；
// 时段只用于 workday，形如 09:00-12:00;13:00-18:00，省略时用日历默认时段。
func ParseDaysCSV(r io.Reader) ([]DayRow, error) {
	cr := csv.NewReader(r)
	cr.FieldsPerRecord = -1
	cr.TrimLeadingSpace = true
	var out []DayRow
	seen := map[string]int{}
	line := 0
	for {
		rec, err := cr.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		line++
		if err != nil {
			return nil, fmt.Errorf("第 %d 行：%w", line, err)
		}
		for i := range rec {
			rec[i] = strings.TrimSpace(strings.TrimPrefix(rec[i], "\ufeff"))
		}
		if len(rec) == 1 && rec[0] == "" {
			continue
		}
		if line == 1 && (rec[0] == "日期" || strings.EqualFold(rec[0], "date")) {
			continue
		}
		if len(rec) < 2 {
			return nil, fmt.Errorf("第 %d 行：至少需要日期与类型两列", line)
		}
		d, err := time.Parse(DateLayout, strings.ReplaceAll(rec[0], "/", "-"))
		if err != nil {
			return nil, fmt.Errorf("第 %d 行：日期 %q 应为 2026-10-01 格式", line, rec[0])
		}
		row := DayRow{Date: d.Format(DateLayout)}
		switch rec[1] {
		case "holiday", "放假", "休息":
			row.Kind = Holiday
		case "workday", "上班", "调休":
			row.Kind = Workday
		default:
			return nil, fmt.Errorf("第 %d 行：类型 %q 应为 holiday（放假）或 workday（上班）", line, rec[1])
		}
		if len(rec) > 2 && rec[2] != "" {
			if row.Kind != Workday {
				return nil, fmt.Errorf("第 %d 行：放假日不能填写时段", line)
			}
			var pairs [][]string
			for _, p := range strings.Split(rec[2], ";") {
				ab := strings.Split(strings.TrimSpace(p), "-")
				if len(ab) != 2 {
					return nil, fmt.Errorf("第 %d 行：时段 %q 应形如 09:00-12:00;13:00-18:00", line, rec[2])
				}
				pairs = append(pairs, []string{strings.TrimSpace(ab[0]), strings.TrimSpace(ab[1])})
			}
			sp, err := ParseSpans(pairs)
			if err != nil {
				return nil, fmt.Errorf("第 %d 行：%w", line, err)
			}
			row.Hours = sp
		}
		if len(rec) > 3 {
			row.Note = rec[3]
		}
		if prev, ok := seen[row.Date]; ok {
			return nil, fmt.Errorf("第 %d 行：日期 %s 与第 %d 行重复", line, row.Date, prev)
		}
		seen[row.Date] = line
		out = append(out, row)
		if len(out) > MaxCSVRows {
			return nil, fmt.Errorf("第 %d 行：一次最多导入 %d 行", line, MaxCSVRows)
		}
	}
	return out, nil
}
