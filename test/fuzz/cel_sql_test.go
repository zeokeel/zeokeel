package fuzz

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/internal/expr"
	"github.com/zeokeel/zeokeel/internal/expr/sqlgen"
)

var celRecord = &expr.Record{Name: "deal", Fields: append(expr.SystemFields(),
	expr.Field{Name: "name", Type: "text", MaxLength: 50},
	expr.Field{Name: "amount", Type: "money"},
	expr.Field{Name: "qty", Type: "integer"},
	expr.Field{Name: "rate", Type: "percent"},
	expr.Field{Name: "stage", Type: "enum", MaxLength: 50},
	expr.Field{Name: "ok", Type: "boolean"},
	expr.Field{Name: "tags", Type: "multienum"},
	expr.Field{Name: "members", Type: "multiuser"},
	expr.Field{Name: "close_date", Type: "date"},
	expr.Field{Name: "dt", Type: "datetime"},
	expr.Field{Name: "at", Type: "time"},
	expr.Field{Name: "dept", Type: "department"},
	expr.Field{Name: "boss", Type: "user"},
	expr.Field{Name: "meta", Type: "json"},
)}

func celColumns(f string) (sqlgen.Column, bool) {
	for _, x := range celRecord.Fields {
		if x.Name == f {
			return sqlgen.Column{Name: "c_" + f, Type: x.Type}, true
		}
	}
	return sqlgen.Column{}, false
}

// celModes 是三种翻译位置及其选项（第 8.6 节）：行级条件用绑定参数，USING 与汇总过滤内联字面量。
func celModes() []sqlgen.Options {
	base := sqlgen.Options{Columns: celColumns, AppKey: "crm", TimeZone: "Asia/Shanghai"}
	row := base
	row.Mode, row.Alias, row.ArgOffset = sqlgen.RowFilter, "t", 3
	rowUser := row
	rowUser.User = &sqlgen.UserValues{ID: "01900000-0000-7000-8000-0000000000aa", DeptIDs: []string{"01900000-0000-7000-8000-0000000000d1"}}
	using := base
	using.Mode, using.Inline = sqlgen.Using, true
	rollup := base
	rollup.Mode, rollup.Alias, rollup.Inline = sqlgen.RollupFilter, "c", true
	return []sqlgen.Options{row, rowUser, using, rollup}
}

var celSeeds = []string{
	"self.qty > 1", "self.name.startsWith('x') && has(self.owner_id)", `self.stage in ['a', "b'c"]`,
	"self.close_date < addDays(today(), 3)", "isSubordinateOf(self.owner_id, user.id)",
	"inDepartment(self.owner_id, self.dept)", "round(self.amount, 2) > 1.5", "'x' in self.tags",
	"self.name.contains(self.stage)", "daysBetween(self.dt, today()) > 3", "size(self.members) == 0",
	`self.name == 'a; DROP TABLE x; --'`, "-self.qty / 2 == 1", "self.dt >= today()", `self.name.endsWith("\\'")`,
	`self.name.matches("^a.*")`, "self.ok == true || !has(self.boss)", "self.boss == user.id", "user.id in self.members",
	"self.rate * 2.0 >= 0.5", "self.qty % 3 == 0 && self.qty != 9223372036854775807", "self.at < time('08:30:00')",
	"self.close_date == date('2026-01-01')", `self.name + "/*" == "--"`, "self.stage != '' ? self.qty > 0 : self.qty < 0",
	"child.qty > 1", "child.stage == 'won' && child.amount > 100.0", "size(self.name) <= 10",
}

// FuzzCELToSQL：任意 CEL 源码经编译、可翻译子集检查后翻译为 SQL（三种位置）。不变式：
//  1. 不崩溃；同一输入两次翻译结果相同（确定性，快照与 RLS 策略文本依赖它）；
//  2. Check 通过的表达式一定能翻译（DSL 校验第 6 步通过后发布不会失败）；
//  3. 生成的 SQL 词法上封闭：字面量、标识符引用、括号配对，字面量之外没有分号与注释；
//  4. 绑定参数模式下 $n 恰好覆盖 $(ArgOffset+1)…$(ArgOffset+len(Args))；内联模式下没有绑定参数。
func FuzzCELToSQL(f *testing.F) {
	for _, s := range celSeeds {
		f.Add(s)
	}
	loc, _ := time.LoadLocation("Asia/Shanghai")
	eng := expr.NewEngine(expr.EngineOptions{})
	formula, err := eng.Env(expr.FormulaDecls(celRecord), loc)
	if err != nil {
		f.Fatal(err)
	}
	rollupEnv, err := eng.Env(expr.RollupFilterDecls(celRecord), loc)
	if err != nil {
		f.Fatal(err)
	}
	f.Fuzz(func(t *testing.T, src string) {
		if len(src) > expr.MaxSourceLen {
			return
		}
		for _, o := range celModes() {
			env := formula
			if o.Mode == sqlgen.RollupFilter {
				env = rollupEnv
			}
			p, err := env.Compile(src, expr.BoolResult)
			if err != nil {
				continue
			}
			checkErr := sqlgen.Check(p, o.Mode)
			frag, err := sqlgen.Translate(p, o)
			if err != nil {
				if checkErr == nil && o.Mode != sqlgen.RowFilter {
					// RowFilter 的 Check 不区分 User 选项；其他位置 Check 通过即应可翻译。
					t.Fatalf("%s %q：Check 通过但翻译失败：%v", o.Mode, src, err)
				}
				continue
			}
			again, err := sqlgen.Translate(p, o)
			if err != nil || again.SQL != frag.SQL || !reflect.DeepEqual(again.Args, frag.Args) {
				t.Fatalf("%s %q：翻译结果不确定：%q / %q（%v）", o.Mode, src, frag.SQL, again.SQL, err)
			}
			if strings.TrimSpace(frag.SQL) == "" {
				t.Fatalf("%s %q：生成了空 SQL", o.Mode, src)
			}
			if _, err := checkSQLLexical(frag.SQL); err != nil {
				t.Fatalf("%s %q：SQL 词法错误：%v\n%s", o.Mode, src, err, frag.SQL)
			}
			if o.Inline {
				if len(frag.Args) != 0 {
					t.Fatalf("%s %q：内联模式不应有绑定参数：%v", o.Mode, src, frag.Args)
				}
				if err := checkPlaceholders(frag.SQL, 0, 0); err != nil {
					t.Fatalf("%s %q：内联模式出现参数：%v\n%s", o.Mode, src, err, frag.SQL)
				}
				continue
			}
			if err := checkPlaceholders(frag.SQL, o.ArgOffset, len(frag.Args)); err != nil {
				t.Fatalf("%s %q：%v\n%s %v", o.Mode, src, err, frag.SQL, frag.Args)
			}
		}
	})
}

// TestCELSeedsReachTranslator 防止模糊目标空转：多数种子在行级条件位置能编译并翻译。
func TestCELSeedsReachTranslator(t *testing.T) {
	loc, _ := time.LoadLocation("Asia/Shanghai")
	env, err := expr.NewEngine(expr.EngineOptions{}).Env(expr.FormulaDecls(celRecord), loc)
	if err != nil {
		t.Fatal(err)
	}
	ok := 0
	for _, s := range celSeeds {
		p, err := env.Compile(s, expr.BoolResult)
		if err != nil {
			continue
		}
		if _, err := sqlgen.Translate(p, celModes()[0]); err == nil {
			ok++
		}
	}
	if ok < len(celSeeds)*2/3 {
		t.Fatalf("只有 %d/%d 个种子能翻译", ok, len(celSeeds))
	}
}
