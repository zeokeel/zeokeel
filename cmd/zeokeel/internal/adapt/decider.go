package adapt

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/zeokeel/zeokeel/internal/authz"
	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/data/model"
	"github.com/zeokeel/zeokeel/internal/expr/sqlgen"
)

// DataDecider 实现 data.Decider（data → authz 注入边，第 7.3、7.5、8.8 节）。
//
// 条目的行谓词只含 rows(e)；读取时的共享谓词（第 8.9 节）由 data 的查询编译器自行 OR 上，
// 因此这里不加入。
type DataDecider struct {
	// Policies 按应用 key 返回当前快照的权限编译产物。
	Policies func(app string) (*authz.Policy, bool)
	Subjects authz.SubjectSource
}

func (d *DataDecider) policy(app string) (*authz.Policy, error) {
	p, ok := d.Policies(app)
	if !ok || p == nil {
		return nil, fmt.Errorf("应用 %s 没有已加载的权限快照", app)
	}
	return p, nil
}

// Subject 实现 data.Decider。
func (d *DataDecider) Subject(ctx context.Context, app string, pr *contract.Principal) (*model.Subject, error) {
	p, err := d.policy(app)
	if err != nil {
		return nil, err
	}
	s, err := d.Subjects.Subject(ctx, app, pr.UserID)
	if err != nil {
		return nil, fmt.Errorf("读取用户在应用 %s 中的角色: %w", app, err)
	}
	if pr.ActAs != "" { // 测试环境 "以角色视角试用"（第 6.20.3 节）
		if s, err = authz.ActAs(s, pr, p); err != nil {
			return nil, err
		}
	}
	out := &model.Subject{UserID: s.UserID, RoleIDs: s.RoleIDs, DeptIDs: s.DeptIDs, PrimaryDept: s.PrimaryDept,
		Admin: s.IsOwner(), BizAdmin: s.IsBizAdmin(), RoleDepts: s.RoleDepts, Level: s.Level,
		CompanyIDs: s.CompanyIDs, PrimaryCompany: s.PrimaryCompany}
	if out.DeptIDs == nil {
		out.DeptIDs = []string{}
	}
	// CEL user.roles 与流转 roles 按名称：与内置名同名的 DSL 角色优先（ADR-228）
	out.RoleNames = p.RoleNames(s.RoleIDs)
	return out, nil
}

func authzSubject(s *model.Subject) authz.Subject {
	return authz.Subject{UserID: s.UserID, RoleIDs: s.RoleIDs, DeptIDs: s.DeptIDs, PrimaryDept: s.PrimaryDept,
		RoleDepts: s.RoleDepts, Level: s.Level, CompanyIDs: s.CompanyIDs, PrimaryCompany: s.PrimaryCompany}
}

// Entries 实现 data.Decider：每个授予 action 的条目一个 model.Entry，行谓词参数各自从 $1 编号。
// 应用负责人返回一个 rows = true、无字段限制的条目；业务管理员的只读条目由 authz 编译注入（第 8.3.1 节）。
func (d *DataDecider) Entries(_ context.Context, app string, s *model.Subject, object, action, alias string) ([]model.Entry, error) {
	p, err := d.policy(app)
	if err != nil {
		return nil, err
	}
	if _, ok := p.Object(object); !ok {
		return nil, fmt.Errorf("应用 %s 没有对象 %s", app, object)
	}
	if s.Admin {
		return []model.Entry{{Rows: sqlgen.Fragment{SQL: "true"}}}, nil
	}
	c, err := p.ActionCheck(authzSubject(s), object, action, alias, 0)
	if err != nil {
		return nil, err
	}
	var out []model.Entry
	for i, g := range c.Grants {
		sql, args := renumber(c.Columns[i], c.Args)
		out = append(out, model.Entry{Rows: sqlgen.Fragment{SQL: sql, Args: args}, When: g.When,
			Deny: sortedKeys(g.Deny), ReadOnly: sortedKeys(g.ReadOnly)})
	}
	return out, nil
}

// FileUploadAllowed 实现 data.Decider。
func (d *DataDecider) FileUploadAllowed(_ context.Context, app string, s *model.Subject, object, field string) (bool, error) {
	p, err := d.policy(app)
	if err != nil {
		return false, err
	}
	return p.FileUploadAllowed(authzSubject(s), object, field), nil
}

func sortedKeys(m map[string]bool) []string {
	var out []string
	for k, v := range m {
		if v {
			out = append(out, k)
		}
	}
	sort.Strings(out)
	return out
}

// renumber 把共用参数表 args 的 SQL 片段改写为只引用自身参数：按首次出现的顺序重新编号为 $1、$2…，
// 只保留用到的参数。
func renumber(sql string, args []any) (string, []any) {
	newNo := map[int]int{}
	var out []any
	s := renumberFunc(sql, func(old int) int {
		if n, ok := newNo[old]; ok {
			return n
		}
		if old < 1 || old > len(args) {
			return old // 不应出现：保持原样，由 PG 报错
		}
		out = append(out, args[old-1])
		newNo[old] = len(out)
		return len(out)
	})
	return s, out
}

// renumberFunc 把 SQL 中引号（'…'、"…"）之外的每个 $n 替换为 $f(n)。
func renumberFunc(sql string, f func(int) int) string {
	var b strings.Builder
	for i := 0; i < len(sql); {
		switch ch := sql[i]; ch {
		case '\'', '"':
			j := i + 1
			for j < len(sql) {
				if sql[j] == ch {
					if j+1 < len(sql) && sql[j+1] == ch { // 转义的引号
						j += 2
						continue
					}
					break
				}
				j++
			}
			if j < len(sql) {
				j++
			}
			b.WriteString(sql[i:j])
			i = j
		case '$':
			j := i + 1
			for j < len(sql) && sql[j] >= '0' && sql[j] <= '9' {
				j++
			}
			if j == i+1 {
				b.WriteByte('$')
				i++
				continue
			}
			n, _ := strconv.Atoi(sql[i+1 : j])
			b.WriteString("$" + strconv.Itoa(f(n)))
			i = j
		default:
			b.WriteByte(ch)
			i++
		}
	}
	return b.String()
}
