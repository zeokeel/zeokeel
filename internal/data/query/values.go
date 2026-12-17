package query

import (
	"encoding/json"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/data/model"
)

const (
	dateLayout = "2006-01-02"
	timeLayout = time.RFC3339
)

var (
	decimalRe = regexp.MustCompile(`^-?\d+(\.\d+)?$`)
	timeRe    = regexp.MustCompile(`^([01]\d|2[0-3]):[0-5]\d:[0-5]\d(\.\d{1,6})?$`)
)

// scalar 把一个 JSON 值按字段的逻辑类型校验并转换为参数（字符串，或 nil 表示 NULL）。
// 特殊值：$me（user）、$my_department（department）、$today（date、datetime）、$this_year（integer）（第 7.2.1 节）。
func (c *compiler) scalar(f *model.Field, t model.LogicalType, v any) (any, error) {
	bad := func(want string) error { return invalid("字段 %s 的值必须是%s", f.Name, want) }
	if s, ok := v.(string); ok {
		switch {
		case s == "$me" && t == model.TypeUser:
			return c.env.User.UserID, nil
		case s == "$my_department" && t == model.TypeDepartment:
			if c.env.User.PrimaryDept == "" {
				return nil, nil
			}
			return c.env.User.PrimaryDept, nil
		case s == "$today" && (t == model.TypeDate || t == model.TypeDatetime):
			now := c.env.Now.In(c.env.loc())
			day := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
			if t == model.TypeDate {
				return day.Format(dateLayout), nil
			}
			return day.Format(timeLayout), nil
		case s == "$this_year" && t == model.TypeInteger:
			// 本年度（应用时区），用于 "年度" 这类整数字段（ADR-088：预算与实际按年度对比）
			return strconv.Itoa(c.env.Now.In(c.env.loc()).Year()), nil
		}
	}
	switch t {
	case model.TypeInteger:
		n, ok := v.(json.Number)
		if !ok {
			return nil, bad("整数")
		}
		if _, err := strconv.ParseInt(n.String(), 10, 64); err != nil {
			return nil, bad("整数")
		}
		return n.String(), nil
	case model.TypeDecimal, model.TypeMoney:
		if n, ok := v.(json.Number); ok && f.JSONNumber && decimalRe.MatchString(n.String()) {
			return n.String(), nil // type: number 推断的 decimal 以数字表示（第 5.5.4 节）
		}
		s, ok := v.(string)
		if !ok || !decimalRe.MatchString(s) {
			return nil, bad("十进制字符串（如 \"123.45\"）")
		}
		return s, nil
	case model.TypePercent:
		n, ok := v.(json.Number)
		if !ok {
			return nil, bad("数字")
		}
		return n.String(), nil
	case model.TypeBoolean:
		b, ok := v.(bool)
		if !ok {
			return nil, bad(" true 或 false")
		}
		return strconv.FormatBool(b), nil
	case model.TypeDate:
		s, ok := v.(string)
		if !ok {
			return nil, bad("日期 YYYY-MM-DD")
		}
		if _, err := time.Parse(dateLayout, s); err != nil {
			return nil, bad("日期 YYYY-MM-DD")
		}
		return s, nil
	case model.TypeDatetime:
		s, ok := v.(string)
		if !ok {
			return nil, bad(" RFC 3339 时间")
		}
		if _, err := time.Parse(time.RFC3339Nano, s); err != nil {
			return nil, bad(" RFC 3339 时间")
		}
		return s, nil
	case model.TypeTime:
		s, ok := v.(string)
		if !ok || !timeRe.MatchString(s) {
			return nil, bad("时间 HH:MM:SS")
		}
		return s, nil
	case model.TypeUser, model.TypeDepartment, model.TypeRef, model.TypeFile, model.TypeID:
		s, ok := v.(string)
		if !ok {
			return nil, bad(" ID（uuid）")
		}
		if _, err := uuid.Parse(s); err != nil {
			return nil, bad(" ID（uuid）")
		}
		return s, nil
	case model.TypeEnum:
		s, ok := v.(string)
		if !ok {
			return nil, bad("字符串")
		}
		if len(f.Enum) > 0 && !slices.Contains(f.Enum, s) {
			return nil, invalid("字段 %s 没有选项 %q", f.Name, s)
		}
		return s, nil
	case model.TypeJSON, model.TypeMultienum, model.TypeMultiuser:
		return nil, invalid("字段 %s 不支持该比较", f.Name)
	}
	s, ok := v.(string)
	if !ok {
		return nil, bad("字符串")
	}
	return s, nil
}

// list 转换数组值；元素按类型 t 校验，元素不能为 NULL。
func (c *compiler) list(f *model.Field, t model.LogicalType, v any, max int) ([]string, error) {
	arr, ok := v.([]any)
	if !ok {
		return nil, invalid("字段 %s 的值必须是数组", f.Name)
	}
	if len(arr) > max {
		return nil, invalid("数组最多 %d 项", max)
	}
	out := make([]string, 0, len(arr))
	for _, x := range arr {
		p, err := c.scalar(f, t, x)
		if err != nil {
			return nil, err
		}
		if p == nil {
			continue
		}
		out = append(out, p.(string))
	}
	return out, nil
}

// relativeRange 返回相对日期在应用时区中的半开区间 [lo, hi)（第 7.2.1 节）。周从周一开始。
func relativeRange(v string, now time.Time) (time.Time, time.Time, error) {
	loc := now.Location()
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, loc)
	day := func(t time.Time, n int) time.Time { return t.AddDate(0, 0, n) }
	weekStart := day(today, -((int(today.Weekday()) + 6) % 7))
	monthStart := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, loc)
	switch v {
	case "today":
		return today, day(today, 1), nil
	case "yesterday":
		return day(today, -1), today, nil
	case "this_week":
		return weekStart, day(weekStart, 7), nil
	case "last_week":
		return day(weekStart, -7), weekStart, nil
	case "this_month":
		return monthStart, monthStart.AddDate(0, 1, 0), nil
	case "last_month":
		return monthStart.AddDate(0, -1, 0), monthStart, nil
	case "this_quarter":
		q := time.Date(now.Year(), time.Month((int(now.Month())-1)/3*3+1), 1, 0, 0, 0, 0, loc)
		return q, q.AddDate(0, 3, 0), nil
	case "this_year":
		y := time.Date(now.Year(), 1, 1, 0, 0, 0, 0, loc)
		return y, y.AddDate(1, 0, 0), nil
	}
	for _, p := range []string{"last_n_days:", "next_n_days:"} {
		if rest, ok := strings.CutPrefix(v, p); ok {
			n, err := strconv.Atoi(rest)
			if err != nil || n < 1 || n > 3660 {
				break
			}
			if p == "last_n_days:" {
				return day(today, -(n - 1)), day(today, 1), nil
			}
			return today, day(today, n), nil
		}
	}
	return time.Time{}, time.Time{}, invalid("relative_date 不支持的取值 %q", v)
}
