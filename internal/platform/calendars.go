package platform

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/expr/worktime"
	"github.com/zeokeel/zeokeel/internal/store"
)

// 工作日历（ADR-090）：platform.calendar 与 platform.calendar_day。应用按名称引用（Application.spec.calendar、
// 工作日函数、对象 sla 的 calendar）；修改后发出 cache_invalidate（cache = calendar），各实例刷新日历缓存。

// CacheCalendar 是日历缓存失效事件的 cache 名。
const CacheCalendar = "calendar"

// 内置日历名。
const (
	CalendarDefault = "default"
	CalendarAlways  = "always"
)

type calendarOut struct {
	ID        uuid.UUID  `json:"id"`
	Name      string     `json:"name"`
	Title     string     `json:"title"`
	Timezone  string     `json:"timezone"`
	Weekdays  []int      `json:"weekdays"`
	Hours     [][]string `json:"hours"`
	Builtin   bool       `json:"builtin"`
	DayCount  int        `json:"dayCount"`
	UpdatedAt time.Time  `json:"updatedAt"`
}

type calendarDayOut struct {
	Date  string     `json:"date"`
	Kind  string     `json:"kind"`
	Hours [][]string `json:"hours,omitempty"`
	Note  string     `json:"note,omitempty"`
}

const (
	calNameS     = `{"type":"string","pattern":"^[a-z][a-z0-9_]{0,39}$","description":"日历名（应用中按此引用），小写字母开头"}`
	calTitleS    = `{"type":"string","minLength":1,"maxLength":100}`
	calTZS       = `{"type":"string","maxLength":64,"description":"IANA 时区名；空串表示服务器时区"}`
	calWeekdaysS = `{"type":"array","maxItems":7,"uniqueItems":true,"items":{"type":"integer","minimum":1,"maximum":7},"description":"工作日：1 = 周一 … 7 = 周日"}`
	calHoursS    = `{"type":"array","maxItems":12,"items":{"type":"array","minItems":2,"maxItems":2,"items":{"type":"string","pattern":"^[0-2][0-9]:[0-5][0-9]$"}},` +
		`"description":"每日工作时段，如 [[\"09:00\",\"12:00\"],[\"13:00\",\"18:00\"]]，按时间先后、互不重叠"}`
	calDateS = `{"type":"string","format":"date"}`
)

const calendarProps = `"id":{"type":"string","format":"uuid"},"name":{"type":"string"},"title":{"type":"string"},"timezone":{"type":"string"},` +
	`"weekdays":{"type":"array","items":{"type":"integer"}},"hours":{"type":"array","items":{"type":"array","items":{"type":"string"}}},` +
	`"builtin":{"type":"boolean"},"dayCount":{"type":"integer","minimum":0},"updatedAt":{"type":"string","format":"date-time"}`

var calendarOutSchema = outSchema(calendarProps, "id", "name", "title", "timezone", "weekdays", "hours", "builtin")

const calendarDaySchema = `{"type":"object","properties":{"date":{"type":"string","format":"date"},"kind":{"type":"string","enum":["holiday","workday"]},` +
	`"hours":{"type":"array","items":{"type":"array","items":{"type":"string"}}},"note":{"type":"string"}},"required":["date","kind"]}`

func (s *Service) calendarSpecs() []contract.CapabilitySpec {
	list := querySpec("platform.calendar.list", "工作日历列表", "列出平台工作日历（内置 default、always 与自建日历）：时区、工作日、每日工作时段与特殊日期数。",
		"", outSchema(`"items":{"type":"array","items":`+calendarOutSchema+`}`, "items"), s.calendarList, ex("全部日历", `{}`, ""))
	get := querySpec("platform.calendar.get", "查看工作日历", "读取日历设置与特殊日期（放假、调休上班）；可按年份筛选特殊日期。",
		prop("name", calNameS)+","+prop("year", `{"type":"integer","minimum":1970,"maximum":2200}`),
		outSchema(calendarProps+`,"days":{"type":"array","items":`+calendarDaySchema+`}`, "id", "name", "days"), s.calendarGet,
		ex("默认日历 2026 年", `{"name":"default","year":2026}`, ""))
	get.Input = json.RawMessage(objSchema(prop("name", calNameS)+","+prop("year", `{"type":"integer","minimum":1970,"maximum":2200}`), "name"))
	create := mutationSpec("platform.calendar.create", "新建工作日历", "新建工作日历。应用的工作日函数与服务时限（SLA）按日历名引用。",
		contract.RiskMedium, false, prop("name", calNameS)+","+prop("title", calTitleS)+","+prop("timezone", calTZS)+","+
			prop("weekdays", calWeekdaysS)+","+prop("hours", calHoursS),
		calendarOutSchema, []string{"name", "title"}, s.calendarCreate,
		ex("客服中心（周一到周六 08:00–20:00）", `{"name":"support","title":"客服中心","timezone":"Asia/Shanghai","weekdays":[1,2,3,4,5,6],"hours":[["08:00","20:00"]]}`, ""))
	update := mutationSpec("platform.calendar.update", "修改工作日历", "修改日历标题、时区、工作日或每日工作时段。进行中的服务时限随即在后台按新日历重算截止时间；已保存的公式结果不回算。",
		contract.RiskMedium, true, prop("name", calNameS)+","+prop("title", calTitleS)+","+prop("timezone", calTZS)+","+
			prop("weekdays", calWeekdaysS)+","+prop("hours", calHoursS),
		calendarOutSchema, []string{"name"}, s.calendarUpdate,
		ex("改为午休制", `{"name":"default","hours":[["09:00","12:00"],["13:00","18:00"]]}`, ""))
	del := mutationSpec("platform.calendar.delete", "删除工作日历", "删除自建日历及其特殊日期；内置日历不能删除。仍引用该日历的应用在计算工作日时会出错。",
		contract.RiskHigh, true, prop("name", calNameS), outSchema(`"name":{"type":"string"}`, "name"), []string{"name"}, s.calendarDelete,
		ex("删除客服日历", `{"name":"support"}`, ""))
	dayItem := `{"type":"object","properties":{"date":` + calDateS + `,"kind":{"type":"string","enum":["holiday","workday"]},"hours":` + calHoursS +
		`,"note":{"type":"string","maxLength":100}},"required":["date","kind"],"additionalProperties":false}`
	setDays := mutationSpec("platform.calendar.set_days", "设置特殊日期", "批量设置或删除日历的特殊日期：holiday 为放假，workday 为调休上班（可指定当日时段）。",
		contract.RiskMedium, true, prop("name", calNameS)+","+prop("days", `{"type":"array","maxItems":1000,"items":`+dayItem+`}`)+","+
			prop("remove", `{"type":"array","maxItems":1000,"items":`+calDateS+`}`),
		outSchema(`"name":{"type":"string"},"updated":{"type":"integer"},"removed":{"type":"integer"}`, "name", "updated", "removed"),
		[]string{"name"}, s.calendarSetDays,
		ex("国庆放假与调休", `{"name":"default","days":[{"date":"2026-10-01","kind":"holiday","note":"国庆节"},{"date":"2026-10-10","kind":"workday","note":"调休"}]}`, ""))
	imp := mutationSpec("platform.calendar.import", "导入节假日", "从 CSV 文本导入特殊日期：每行 \"日期,类型,时段,说明\"，类型为 holiday（放假）或 workday（上班）。"+
		"给出 replaceYear 时先清空该年的特殊日期。",
		contract.RiskMedium, true, prop("name", calNameS)+","+prop("csv", `{"type":"string","minLength":1,"maxLength":100000}`)+","+
			prop("replaceYear", `{"type":"integer","minimum":1970,"maximum":2200}`),
		outSchema(`"name":{"type":"string"},"imported":{"type":"integer"}`, "name", "imported"), []string{"name", "csv"}, s.calendarImport,
		ex("导入 2027 年节假日", `{"name":"default","replaceYear":2027,"csv":"日期,类型,时段,说明\n2027-01-01,holiday,,元旦\n"}`, ""))
	return []contract.CapabilitySpec{list, get, create, update, del, setDays, imp}
}

//go:embed calendars.sql
var calendarSQLText string

var calendarSQL = parseNamedSQL(calendarSQLText)

func calendarQ(name string) string { return namedQ(calendarSQL, "calendars.sql", name) }

func scanCalendar(row pgx.Row) (*calendarOut, error) {
	var c calendarOut
	var wd []int16
	var hours []byte
	if err := row.Scan(&c.ID, &c.Name, &c.Title, &c.Timezone, &wd, &hours, &c.Builtin, &c.UpdatedAt, &c.DayCount); err != nil {
		return nil, err
	}
	c.Weekdays = make([]int, len(wd))
	for i, d := range wd {
		c.Weekdays[i] = int(d)
	}
	if err := json.Unmarshal(hours, &c.Hours); err != nil {
		return nil, fmt.Errorf("日历 %s 的时段: %w", c.Name, err)
	}
	if c.Hours == nil {
		c.Hours = [][]string{}
	}
	return &c, nil
}

func loadCalendar(ctx context.Context, tx pgx.Tx, name string, lock bool) (*calendarOut, error) {
	q := calendarQ("calendar_get")
	if lock {
		q = calendarQ("calendar_get_for_update")
	}
	c, err := scanCalendar(tx.QueryRow(ctx, q, name))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, contract.Errorf(contract.CodeNotFound, "工作日历 %s 不存在", name)
	}
	return c, err
}

func calendarChanged(ctx context.Context, tx pgx.Tx, name string) error {
	return store.NotifyEvent(ctx, tx, store.Event{Type: store.EventCacheInvalidate, Cache: CacheCalendar, Key: name})
}

// calendarModified 是已有日历的时段或特殊日期被修改：缓存失效，并通知 CalendarChanged（重算进行中的服务时限）。
func (s *Service) calendarModified(ctx context.Context, tx pgx.Tx, name string) error {
	if err := calendarChanged(ctx, tx, name); err != nil {
		return err
	}
	if s.d.CalendarChanged == nil {
		return nil
	}
	return s.d.CalendarChanged(ctx, tx, name)
}

func (s *Service) calendarList(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	items := []*calendarOut{}
	err := s.read(ctx, c, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, calendarQ("calendar_list"))
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			cal, err := scanCalendar(rows)
			if err != nil {
				return err
			}
			items = append(items, cal)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	return result(map[string]any{"items": items}), nil
}

func (s *Service) calendarGet(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		Name string `json:"name"`
		Year int    `json:"year"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	var out map[string]any
	err := s.read(ctx, c, func(ctx context.Context, tx pgx.Tx) error {
		cal, err := loadCalendar(ctx, tx, in.Name, false)
		if err != nil {
			return err
		}
		days, err := calendarDays(ctx, tx, cal.ID, in.Year)
		if err != nil {
			return err
		}
		b, _ := json.Marshal(cal)
		_ = json.Unmarshal(b, &out)
		out["days"] = days
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result(out), nil
}

func calendarDays(ctx context.Context, tx pgx.Tx, id uuid.UUID, year int) ([]calendarDayOut, error) {
	rows, err := tx.Query(ctx, calendarQ("calendar_days"), id, year)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	days := []calendarDayOut{}
	for rows.Next() {
		var d calendarDayOut
		var day time.Time
		var hours []byte
		if err := rows.Scan(&day, &d.Kind, &hours, &d.Note); err != nil {
			return nil, err
		}
		d.Date = day.Format(worktime.DateLayout)
		if len(hours) > 0 && string(hours) != "null" {
			if err := json.Unmarshal(hours, &d.Hours); err != nil {
				return nil, err
			}
		}
		days = append(days, d)
	}
	return days, rows.Err()
}

// calendarSettings 是 create / update 的可选设置。
type calendarSettings struct {
	Title    *string    `json:"title"`
	Timezone *string    `json:"timezone"`
	Weekdays []int      `json:"weekdays"`
	Hours    [][]string `json:"hours"`
}

// check 校验设置并返回规范化的 weekdays（int16）与 hours（JSON）；未给出的项为 nil。
func (in calendarSettings) check() ([]int16, []byte, error) {
	if in.Timezone != nil && *in.Timezone != "" {
		if _, err := time.LoadLocation(*in.Timezone); err != nil || *in.Timezone == "Local" {
			return nil, nil, validation("timezone", reasonInvalid, fmt.Sprintf("时区 %q 无效（示例：Asia/Shanghai）", *in.Timezone))
		}
	}
	var wd []int16
	if in.Weekdays != nil {
		wd = make([]int16, 0, len(in.Weekdays))
		for _, d := range worktime.WeekdaysFromISO(in.Weekdays).ISO() {
			wd = append(wd, int16(d))
		}
	}
	var hours []byte
	if in.Hours != nil {
		sp, err := worktime.ParseSpans(in.Hours)
		if err != nil {
			return nil, nil, validation("hours", reasonInvalid, err.Error())
		}
		hours, _ = json.Marshal(worktime.FormatSpans(sp))
	}
	return wd, hours, nil
}

func (s *Service) calendarCreate(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		Name string `json:"name"`
		calendarSettings
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	wd, hours, err := in.check()
	if err != nil {
		return nil, err
	}
	if wd == nil {
		wd = []int16{1, 2, 3, 4, 5}
	}
	if hours == nil {
		hours = []byte(`[["09:00","18:00"]]`)
	}
	tz := ""
	if in.Timezone != nil {
		tz = *in.Timezone
	}
	return s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		id, now := s.d.NewID(), s.d.Now()
		if _, err := tx.Exec(ctx, calendarQ("calendar_insert"), id, in.Name, *in.Title, tz, wd, hours, c.Principal.UserID, now); err != nil {
			var pe *pgconn.PgError
			if errors.As(err, &pe) && pe.Code == "23505" {
				return nil, validation("name", reasonDuplicate, "日历名已存在")
			}
			return nil, err
		}
		if err := calendarChanged(ctx, tx, in.Name); err != nil {
			return nil, err
		}
		cal, err := loadCalendar(ctx, tx, in.Name, false)
		if err != nil {
			return nil, err
		}
		return &outcome{Value: cal, Ident: map[string]any{"id": id, "name": in.Name}}, nil
	})
}

// lockEditable 锁定日历；always 为固定的 7×24 日历，不能修改。
func lockEditable(ctx context.Context, tx pgx.Tx, name string) (*calendarOut, error) {
	cal, err := loadCalendar(ctx, tx, name, true)
	if err != nil {
		return nil, err
	}
	if cal.Builtin && cal.Name == CalendarAlways {
		return nil, contract.Errorf(contract.CodeConflict, "内置日历 always（7×24）不能修改")
	}
	return cal, nil
}

func (s *Service) calendarUpdate(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		Name string `json:"name"`
		calendarSettings
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	wd, hours, err := in.check()
	if err != nil {
		return nil, err
	}
	return s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		cal, err := lockEditable(ctx, tx, in.Name)
		if err != nil {
			return nil, err
		}
		if _, err := tx.Exec(ctx, calendarQ("calendar_update"), cal.ID, in.Title, in.Timezone, wd, hours, c.Principal.UserID, s.d.Now()); err != nil {
			return nil, err
		}
		if err := s.calendarModified(ctx, tx, in.Name); err != nil {
			return nil, err
		}
		out, err := loadCalendar(ctx, tx, in.Name, false)
		if err != nil {
			return nil, err
		}
		return &outcome{Value: out, Ident: map[string]any{"id": cal.ID, "name": in.Name}}, nil
	})
}

func (s *Service) calendarDelete(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		Name string `json:"name"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	return s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		cal, err := loadCalendar(ctx, tx, in.Name, true)
		if err != nil {
			return nil, err
		}
		if cal.Builtin {
			return nil, contract.Errorf(contract.CodeConflict, "内置日历 %s 不能删除", in.Name)
		}
		if _, err := tx.Exec(ctx, calendarQ("calendar_delete"), cal.ID); err != nil {
			return nil, err
		}
		if err := calendarChanged(ctx, tx, in.Name); err != nil {
			return nil, err
		}
		return &outcome{Value: map[string]any{"name": in.Name}}, nil
	})
}

func (s *Service) calendarSetDays(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		Name string `json:"name"`
		Days []struct {
			Date  string     `json:"date"`
			Kind  string     `json:"kind"`
			Hours [][]string `json:"hours"`
			Note  string     `json:"note"`
		} `json:"days"`
		Remove []string `json:"remove"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	rows := make([]worktime.DayRow, 0, len(in.Days))
	seen := map[string]bool{}
	for i, d := range in.Days {
		day, err := time.Parse(worktime.DateLayout, d.Date)
		if err != nil {
			return nil, validation(fmt.Sprintf("days/%d/date", i), reasonInvalid, "日期格式应为 2026-10-01")
		}
		if seen[d.Date] {
			return nil, validation(fmt.Sprintf("days/%d/date", i), reasonDuplicate, "日期 "+d.Date+" 重复")
		}
		seen[d.Date] = true
		r := worktime.DayRow{Date: day.Format(worktime.DateLayout), Kind: worktime.DayKind(d.Kind), Note: d.Note}
		if len(d.Hours) > 0 {
			if r.Kind != worktime.Workday {
				return nil, validation(fmt.Sprintf("days/%d/hours", i), reasonInvalid, "放假日不能填写时段")
			}
			sp, err := worktime.ParseSpans(d.Hours)
			if err != nil {
				return nil, validation(fmt.Sprintf("days/%d/hours", i), reasonInvalid, err.Error())
			}
			r.Hours = sp
		}
		rows = append(rows, r)
	}
	removeDates := make([]time.Time, 0, len(in.Remove))
	for i, d := range in.Remove {
		day, err := time.Parse(worktime.DateLayout, d)
		if err != nil {
			return nil, validation(fmt.Sprintf("remove/%d", i), reasonInvalid, "日期格式应为 2026-10-01")
		}
		removeDates = append(removeDates, day)
	}
	return s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		cal, err := lockEditable(ctx, tx, in.Name)
		if err != nil {
			return nil, err
		}
		removed := int64(0)
		if len(removeDates) > 0 {
			tag, err := tx.Exec(ctx, calendarQ("calendar_day_delete"), cal.ID, removeDates)
			if err != nil {
				return nil, err
			}
			removed = tag.RowsAffected()
		}
		if err := upsertDays(ctx, tx, cal.ID, rows); err != nil {
			return nil, err
		}
		if err := s.touchCalendar(ctx, tx, c, cal); err != nil {
			return nil, err
		}
		return &outcome{Value: map[string]any{"name": in.Name, "updated": len(rows), "removed": removed}}, nil
	})
}

func (s *Service) touchCalendar(ctx context.Context, tx pgx.Tx, c *contract.Call, cal *calendarOut) error {
	if _, err := tx.Exec(ctx, calendarQ("calendar_touch"), cal.ID, c.Principal.UserID, s.d.Now()); err != nil {
		return err
	}
	return s.calendarModified(ctx, tx, cal.Name)
}

func upsertDays(ctx context.Context, tx pgx.Tx, id uuid.UUID, rows []worktime.DayRow) error {
	for _, r := range rows {
		var hours []byte
		if len(r.Hours) > 0 {
			hours, _ = json.Marshal(worktime.FormatSpans(r.Hours))
		}
		if _, err := tx.Exec(ctx, calendarQ("calendar_day_upsert"), id, r.Date, string(r.Kind), hours, r.Note); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) calendarImport(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		Name        string `json:"name"`
		CSV         string `json:"csv"`
		ReplaceYear int    `json:"replaceYear"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	rows, err := worktime.ParseDaysCSV(strings.NewReader(in.CSV))
	if err != nil {
		return nil, validation("csv", reasonInvalid, err.Error())
	}
	return s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		cal, err := lockEditable(ctx, tx, in.Name)
		if err != nil {
			return nil, err
		}
		if in.ReplaceYear > 0 {
			if _, err := tx.Exec(ctx, calendarQ("calendar_day_delete_year"), cal.ID, in.ReplaceYear); err != nil {
				return nil, err
			}
		}
		if err := upsertDays(ctx, tx, cal.ID, rows); err != nil {
			return nil, err
		}
		if err := s.touchCalendar(ctx, tx, c, cal); err != nil {
			return nil, err
		}
		return &outcome{Value: map[string]any{"name": in.Name, "imported": len(rows)},
			AuditArgs: json.RawMessage(fmt.Sprintf(`{"name":%q,"rows":%d,"replaceYear":%d}`, in.Name, len(rows), in.ReplaceYear))}, nil
	})
}

// LoadCalendars 读取全部日历及其特殊日期，转换为 worktime 日历（供 cmd/zeokeel 的日历缓存）；
// 时区为空的日历使用 serverLoc。
func (s *Service) LoadCalendars(ctx context.Context, serverLoc *time.Location) (map[string]*worktime.Calendar, error) {
	if serverLoc == nil {
		serverLoc = time.UTC
	}
	out := map[string]*worktime.Calendar{}
	byID := map[uuid.UUID]*worktime.Calendar{}
	err := s.platformRead(ctx, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, calendarQ("calendar_list"))
		if err != nil {
			return err
		}
		var cals []*calendarOut
		for rows.Next() {
			c, err := scanCalendar(rows)
			if err != nil {
				rows.Close()
				return err
			}
			cals = append(cals, c)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		for _, c := range cals {
			loc := serverLoc
			if c.Timezone != "" {
				if l, err := time.LoadLocation(c.Timezone); err == nil {
					loc = l
				}
			}
			sp, err := worktime.ParseSpans(c.Hours)
			if err != nil {
				return fmt.Errorf("日历 %s 的时段: %w", c.Name, err)
			}
			wc := &worktime.Calendar{Name: c.Name, Loc: loc, Weekdays: worktime.WeekdaysFromISO(c.Weekdays), Hours: sp, Days: map[string]worktime.Day{}}
			out[c.Name], byID[c.ID] = wc, wc
		}
		drows, err := tx.Query(ctx, calendarQ("calendar_all_days"))
		if err != nil {
			return err
		}
		defer drows.Close()
		for drows.Next() {
			var id uuid.UUID
			var day time.Time
			var kind string
			var hours []byte
			if err := drows.Scan(&id, &day, &kind, &hours); err != nil {
				return err
			}
			wc := byID[id]
			if wc == nil {
				continue
			}
			d := worktime.Day{Kind: worktime.DayKind(kind)}
			if len(hours) > 0 && string(hours) != "null" {
				var raw [][]string
				if err := json.Unmarshal(hours, &raw); err == nil {
					d.Hours, _ = worktime.ParseSpans(raw)
				}
			}
			wc.Days[day.Format(worktime.DateLayout)] = d
		}
		return drows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("读取工作日历: %w", err)
	}
	return out, nil
}
