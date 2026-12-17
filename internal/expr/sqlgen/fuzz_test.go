package sqlgen

import (
	"regexp"
	"strings"
	"testing"
)

// 生成的 SQL 中允许出现的固定片段（字符串字面量与关键字）。
var safeFragments = []string{
	SessionUserID, SessionDeptIDs,
	`E'\\\\'`, `E'\\%'`, `E'\\_'`, `E'\\'`, `'%'`, `'_'`, `'1 day'`, `'day'`, `'Asia/Shanghai'`, `COLLATE "C"`,
}

var allowedWords = map[string]bool{
	"t": true, "and": true, "or": true, "not": true, "is": true, "null": true, "true": true, "false": true,
	"any": true, "array": true, "like": true, "escape": true, "e": true, "replace": true, "char_length": true,
	"cardinality": true, "nullif": true, "least": true, "greatest": true, "div": true, "app_crm_sys.round_half_even": true, "numeric": true, "int": true,
	"bigint": true, "text": true, "boolean": true, "uuid": true, "time": true, "date": true, "timestamp": true,
	"now": true, "at": true, "zone": true, "interval": true, "date_trunc": true, "in": true, "select": true,
	"from": true, "where": true, "join": true, "on": true, "platform.user_closure": true, "uc": true,
	"platform.user_department": true, "platform.department_closure": true, "ud": true, "dc": true,
	"uc.descendant_id": true, "uc.ancestor_id": true, "uc.depth": true, "ud.user_id": true, "ud.dept_id": true,
	"dc.ancestor_id": true, "dc.descendant_id": true,
}

var reWord = regexp.MustCompile(`[A-Za-z_][A-Za-z0-9_.]*`)

// FuzzTranslate 断言生成的 SQL 只引用快照中的标识符（列回调返回的列）与翻译器固定使用的函数、表，
// 并且调用方输入只通过绑定参数进入 SQL（规格第 16 章）。
func FuzzTranslate(f *testing.F) {
	for _, s := range []string{
		"self.qty > 1", "self.name.startsWith('x') && has(self.owner_id)", "self.stage in ['a', \"b'c\"]",
		"self.close_date < addDays(today(), 3)", "isSubordinateOf(self.owner_id, user.id)",
		"inDepartment(self.owner_id, self.dept)", "round(self.amount, 2) > 1.5", "'x' in self.tags",
		"self.name.contains(self.stage)", "daysBetween(self.dt, today()) > 3", "size(self.members) == 0",
		"self.name == 'a; DROP TABLE x; --'", "-self.qty / 2 == 1", "self.dt >= today()",
	} {
		f.Add(s)
	}
	env, err := engine.Env(exprFormulaDecls(), shanghai)
	if err != nil {
		f.Fatal(err)
	}
	f.Fuzz(func(t *testing.T, src string) {
		p, err := env.Compile(src, boolResult())
		if err != nil {
			return
		}
		frag, err := Translate(p, opts(RowFilter))
		if err != nil {
			return
		}
		sql := frag.SQL
		for _, s := range safeFragments {
			sql = strings.ReplaceAll(sql, s, " ")
		}
		if strings.ContainsAny(sql, "'\";") || strings.Contains(sql, "--") || strings.Contains(sql, "/*") {
			t.Fatalf("%q 生成了未参数化的内容：%s", src, frag.SQL)
		}
		for _, w := range reWord.FindAllString(sql, -1) {
			lw := strings.ToLower(w)
			if allowedWords[lw] {
				continue
			}
			if strings.HasPrefix(lw, "t.c_") {
				if _, ok := columns(strings.TrimPrefix(lw, "t.c_")); ok {
					continue
				}
			}
			t.Fatalf("%q 生成了未知标识符 %q：%s", src, w, frag.SQL)
		}
	})
}
