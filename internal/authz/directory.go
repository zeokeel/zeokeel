package authz

import (
	"context"
	_ "embed"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/store"
)

//go:embed directory.sql
var directorySQLFile string

var directorySQL = parseNamedSQL(directorySQLFile)

// Directory 是组织目录（实现 data.Directory，第 7.12.1、7.12.2 节，ADR-053）：导入时把人员、部门的可读名称解析为 ID，
// 导出时把 ID 转为可读名称，两者互逆（导出的文件可原样导入）。每次调用以 zeokeel_platform_rw 只读事务执行。
type Directory struct {
	db store.Beginner
}

// NewDirectory 创建 Directory；db 为 runtime 连接池（zeokeel_runtime）。
func NewDirectory(db store.Beginner) *Directory { return &Directory{db: db} }

func (d *Directory) read(ctx context.Context, fn func(ctx context.Context, tx pgx.Tx) error) error {
	if err := store.InTx(ctx, d.db, store.TxOptions{Role: store.RolePlatformRW, ReadOnly: true}, fn); err != nil {
		return fmt.Errorf("查询组织目录: %w", err)
	}
	return nil
}

// withUsername 匹配 "显示名（用户名）" / "显示名(用户名)"（导出重名用户时的格式）。
var withUsername = regexp.MustCompile(`^(.+?)\s*[（(]\s*([^（()）]+?)\s*[）)]$`)

type dirUser struct {
	id                          uuid.UUID
	username, name, email, stat string
}

// MatchUsers 返回每个键匹配到的用户（不含服务账号）。键可以是用户 ID、用户名、邮箱（不区分大小写）、显示名或
// "显示名（用户名）"；按 ID → 用户名 → 邮箱 → 显示名的顺序取第一个有结果的层级；多个匹配中只有一位在职（active）时只返回它。
// 没有匹配的键不出现在结果中。
func (d *Directory) MatchUsers(ctx context.Context, keys []string) (map[string][]uuid.UUID, error) {
	var raw, lower []string
	for _, k := range keys {
		raw = append(raw, k)
		lower = append(lower, strings.ToLower(k))
		if m := withUsername.FindStringSubmatch(k); m != nil {
			raw = append(raw, m[2])
		}
	}
	var all []dirUser
	err := d.read(ctx, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, directorySQL["match_users"], raw, lower)
		if err != nil {
			return err
		}
		var u dirUser
		_, err = pgx.ForEachRow(rows, []any{&u.id, &u.username, &u.name, &u.email, &u.stat}, func() error {
			all = append(all, u)
			return nil
		})
		return err
	})
	if err != nil {
		return nil, err
	}
	out := map[string][]uuid.UUID{}
	for _, k := range keys {
		tiers := []func(u dirUser) bool{
			func(u dirUser) bool { return u.id.String() == strings.ToLower(k) },
			func(u dirUser) bool { return u.username == k },
			func(u dirUser) bool { return u.email != "" && u.email == strings.ToLower(k) },
			func(u dirUser) bool { return u.name == k },
		}
		if m := withUsername.FindStringSubmatch(k); m != nil {
			name, username := m[1], m[2]
			tiers = append(tiers, func(u dirUser) bool { return u.name == name && u.username == username })
		}
		for _, match := range tiers {
			var hit []dirUser
			for _, u := range all {
				if match(u) {
					hit = append(hit, u)
				}
			}
			if len(hit) == 0 {
				continue
			}
			out[k] = preferActive(hit, func(u dirUser) (uuid.UUID, string) { return u.id, u.stat })
			break
		}
	}
	return out, nil
}

// preferActive 返回匹配的 ID；多个匹配中恰好一个为 active 时只返回它。
func preferActive[T any](hit []T, f func(T) (uuid.UUID, string)) []uuid.UUID {
	var ids, active []uuid.UUID
	for _, h := range hit {
		id, st := f(h)
		if !slices.Contains(ids, id) {
			ids = append(ids, id)
			if st == "active" {
				active = append(active, id)
			}
		}
	}
	if len(ids) > 1 && len(active) == 1 {
		return active
	}
	return ids
}

// UserLabels 返回用户的可读名称：显示名；同名用户（不含服务账号）不止一位时为 "显示名（用户名）"。不存在的 ID 不出现在结果中。
func (d *Directory) UserLabels(ctx context.Context, ids []uuid.UUID) (map[uuid.UUID]string, error) {
	out := map[uuid.UUID]string{}
	if len(ids) == 0 {
		return out, nil
	}
	err := d.read(ctx, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, directorySQL["user_labels"], ids)
		if err != nil {
			return err
		}
		var id uuid.UUID
		var name, username string
		var n int64
		_, err = pgx.ForEachRow(rows, []any{&id, &name, &username, &n}, func() error {
			if n > 1 {
				out[id] = name + "（" + username + "）"
			} else {
				out[id] = name
			}
			return nil
		})
		return err
	})
	return out, err
}

type dirDept struct {
	id     uuid.UUID
	parent *uuid.UUID
	name   string
	code   string
	stat   string
	path   []string // 从根到本部门的名称
}

func (d *Directory) departments(ctx context.Context) ([]*dirDept, error) {
	var all []*dirDept
	err := d.read(ctx, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, directorySQL["departments"])
		if err != nil {
			return err
		}
		for rows.Next() {
			x := &dirDept{}
			if err := rows.Scan(&x.id, &x.parent, &x.name, &x.code, &x.stat); err != nil {
				return err
			}
			all = append(all, x)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	byID := make(map[uuid.UUID]*dirDept, len(all))
	for _, x := range all {
		byID[x.id] = x
	}
	for _, x := range all {
		seen := map[uuid.UUID]bool{}
		for c := x; c != nil && !seen[c.id]; { // 防御环
			seen[c.id] = true
			x.path = append([]string{c.name}, x.path...)
			if c.parent == nil {
				break
			}
			c = byID[*c.parent]
		}
	}
	return all, nil
}

// splitPath 按 "/" 或 "／" 切分部门路径，去掉空段与首尾空白。
func splitPath(s string) []string {
	var out []string
	for _, p := range strings.FieldsFunc(s, func(r rune) bool { return r == '/' || r == '／' }) {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// hasSuffix 报告 path 以 suffix 结尾（按段）。
func hasSuffix(path, suffix []string) bool {
	return len(suffix) > 0 && len(suffix) <= len(path) && slices.Equal(path[len(path)-len(suffix):], suffix)
}

// MatchDepartments 返回每个键匹配到的部门。键可以是部门 ID、编码、名称或路径 "上级/…/名称"（可从任一级开始写）；
// 按 ID → 编码 → 名称 / 路径的顺序取第一个有结果的层级；多个匹配中只有一个 active 时只返回它。
func (d *Directory) MatchDepartments(ctx context.Context, keys []string) (map[string][]uuid.UUID, error) {
	all, err := d.departments(ctx)
	if err != nil {
		return nil, err
	}
	out := map[string][]uuid.UUID{}
	for _, k := range keys {
		segs := splitPath(k)
		tiers := []func(x *dirDept) bool{
			func(x *dirDept) bool { return x.id.String() == strings.ToLower(strings.TrimSpace(k)) },
			func(x *dirDept) bool { return x.code != "" && x.code == strings.TrimSpace(k) },
			func(x *dirDept) bool { return hasSuffix(x.path, segs) },
		}
		for _, match := range tiers {
			var hit []*dirDept
			for _, x := range all {
				if match(x) {
					hit = append(hit, x)
				}
			}
			if len(hit) > 0 {
				out[k] = preferActive(hit, func(x *dirDept) (uuid.UUID, string) { return x.id, x.stat })
				break
			}
		}
	}
	return out, nil
}

// DepartmentLabels 返回部门的可读名称：名称；重名时为能区分的最短路径 "上级/名称"，仍不能区分时为编码（唯一时），最后为 ID。
func (d *Directory) DepartmentLabels(ctx context.Context, ids []uuid.UUID) (map[uuid.UUID]string, error) {
	out := map[uuid.UUID]string{}
	if len(ids) == 0 {
		return out, nil
	}
	all, err := d.departments(ctx)
	if err != nil {
		return nil, err
	}
	count := func(match func(x *dirDept) bool) int {
		n := 0
		for _, x := range all {
			if match(x) {
				n++
			}
		}
		return n
	}
	for _, x := range all {
		if !slices.Contains(ids, x.id) {
			continue
		}
		label := ""
		for n := 1; n <= len(x.path) && label == ""; n++ {
			suffix := x.path[len(x.path)-n:]
			if count(func(y *dirDept) bool { return hasSuffix(y.path, suffix) }) == 1 {
				label = strings.Join(suffix, "/")
			}
		}
		if label == "" && x.code != "" && count(func(y *dirDept) bool { return y.code == x.code }) == 1 {
			label = x.code
		}
		if label == "" {
			label = x.id.String()
		}
		out[x.id] = label
	}
	return out, nil
}
