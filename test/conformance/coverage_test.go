package conformance

import (
	"regexp"
	"strings"
	"testing"
)

// logicalTypes 是第 5.5.4 节的全部逻辑类型。
var logicalTypes = []string{
	"text", "longtext", "richtext", "integer", "decimal", "money", "percent", "boolean", "date", "datetime",
	"time", "enum", "multienum", "user", "multiuser", "department", "ref", "multiref", "file", "multifile",
	"email", "phone", "url", "json", "autonumber",
}

// TestCELCaseCoverage 检查用例集覆盖第 5.5、5.15、8.6 节要求的范围（第 17.1 节）：
// 每个平台函数、每种逻辑类型、每种变量集合、optionalOldSelf、三种 SQL 翻译位置。
func TestCELCaseCoverage(t *testing.T) {
	f := loadFixtures(t)
	cases := loadCases(t)
	if len(cases) < minCases {
		t.Errorf("用例数 %d 少于 %d", len(cases), minCases)
	}

	// 平台函数（第 5.15.2 节）：Go 求值用例与行级条件 SQL 用例
	fns := map[string]struct{ eval, sqlRow int }{}
	for _, fn := range []string{"today", "daysBetween", "addDays", "round", "hasRole", "isSubordinateOf", "inDepartment"} {
		re := regexp.MustCompile(`\b` + fn + `\(`)
		var c struct{ eval, sqlRow int }
		for _, x := range cases {
			if re.MatchString(x.Expr) {
				c.eval++
				if x.SQL == "row" && !x.SQLReject {
					c.sqlRow++
				}
			}
		}
		fns[fn] = c
	}
	for fn, c := range fns {
		if c.eval < 10 {
			t.Errorf("函数 %s 的用例 %d 条，少于 10", fn, c.eval)
		}
		if fn != "hasRole" && c.sqlRow < 4 {
			t.Errorf("函数 %s 的行级条件 SQL 用例 %d 条，少于 4", fn, c.sqlRow)
		}
	}

	// 逻辑类型（第 5.5.4 节）：每种类型都有字段，且至少 3 条用例引用该类型的字段
	for _, lt := range logicalTypes {
		n := 0
		declared := false
		for _, x := range cases {
			obj := or(x.Object, f.Defaults.Object)
			for _, fld := range f.records[obj].Fields {
				if fld.Type != lt {
					continue
				}
				declared = true
				if x.Field == fld.Name || regexp.MustCompile(`\.`+fld.Name+`\b`).MatchString(x.Expr) {
					n++
					break
				}
			}
		}
		if !declared {
			t.Errorf("夹具中没有 %s 类型的字段", lt)
		}
		if n < 3 {
			t.Errorf("逻辑类型 %s 的用例 %d 条，少于 3", lt, n)
		}
	}

	// 变量集合与 optionalOldSelf（第 5.5.5 节）
	envs := map[string]int{}
	for _, x := range cases {
		envs[or(x.Env, f.Defaults.Env)]++
	}
	for _, e := range []string{"record", "condition", "rule", "ruleOptional", "field", "fieldOptional", "rollup", "dyn", "workflow"} {
		min := 5
		if e == "ruleOptional" || e == "fieldOptional" {
			min = 12
		}
		if envs[e] < min {
			t.Errorf("env %s 的用例 %d 条，少于 %d", e, envs[e], min)
		}
	}

	// SQL 翻译位置（第 8.6 节）
	type cnt struct{ ok, reject int }
	modes := map[string]*cnt{"row": {}, "rollup": {}, "using": {}}
	for _, x := range cases {
		if x.SQL == "" {
			continue
		}
		if x.SQLReject {
			modes[x.SQL].reject++
		} else {
			modes[x.SQL].ok++
		}
	}
	for m, c := range modes {
		if c.ok < 30 || c.reject < 10 {
			t.Errorf("SQL 位置 %s：可翻译用例 %d 条（需 ≥ 30），拒绝用例 %d 条（需 ≥ 10）", m, c.ok, c.reject)
		}
	}

	// 边界值：多个时区、长字符串成本
	tzs := map[string]bool{}
	cost := 0
	for _, x := range cases {
		tzs[or(x.TZ, f.Defaults.TZ)] = true
		if strings.HasPrefix(x.Name, "cost.") {
			cost++
		}
	}
	if len(tzs) < 6 {
		t.Errorf("用例涉及的时区 %d 个，少于 6", len(tzs))
	}
	if cost < 8 {
		t.Errorf("成本用例（cost.*）%d 条，少于 8", cost)
	}
}
