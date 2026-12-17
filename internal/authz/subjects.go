package authz

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/store"
)

// DefaultSubjectTTL 是有效角色的缓存时间（第 8.3 节）。
const DefaultSubjectTTL = 60 * time.Second

// SubjectsOptions 配置 Subjects。
type SubjectsOptions struct {
	TTL time.Duration    // 默认 60 秒
	Now func() time.Time // 默认 time.Now
}

// Subjects 读取用户在应用中的有效角色（role_binding：直接绑定 ∪ 所在用户组绑定 ∪ 所在部门绑定，
// 部门绑定可含下级部门）与所属部门，按 (应用, 用户) 缓存（第 8.3 节）。可并发使用。
// 成员变更时由 cmd/zeokeel 把 zeokeel_events 的 roles_changed 交给 HandleEvent 失效。
type Subjects struct {
	db   store.Beginner
	ttl  time.Duration
	now  func() time.Time
	load func(ctx context.Context, app string, user uuid.UUID) (Subject, error)

	mu    sync.Mutex
	cache map[subjectKey]subjectEntry
}

type subjectKey struct {
	app  string
	user uuid.UUID
}

type subjectEntry struct {
	s       Subject
	expires time.Time
}

// NewSubjects 创建 Subjects；db 为 runtime 连接池（zeokeel_runtime）。
func NewSubjects(db store.Beginner, opts SubjectsOptions) *Subjects {
	if opts.TTL <= 0 {
		opts.TTL = DefaultSubjectTTL
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	s := &Subjects{db: db, ttl: opts.TTL, now: opts.Now, cache: map[subjectKey]subjectEntry{}}
	s.load = s.loadDB
	return s
}

// Subject 返回用户在应用中的判定事实。system 用户返回系统上下文（隐式 rol_admin，不读 role_binding）。
func (s *Subjects) Subject(ctx context.Context, app string, user uuid.UUID) (Subject, error) {
	if user == contract.SystemUserID {
		return SystemSubject(), nil
	}
	k := subjectKey{app, user}
	now := s.now()
	s.mu.Lock()
	e, ok := s.cache[k]
	s.mu.Unlock()
	if ok && now.Before(e.expires) {
		return e.s.clone(), nil
	}
	sub, err := s.load(ctx, app, user)
	if err != nil {
		return Subject{}, err
	}
	// 测试环境（第 6.20.6 节）：正式版有效角色含 rol_admin 或 rol_developer 时隐式为测试环境的 rol_admin（不写入测试环境的 role_binding）。
	if key, env := store.SplitAppRef(app); env.IsTest() && !sub.HasRole(AdminRoleID) {
		prod, err := s.Subject(ctx, key, user)
		if err != nil {
			return Subject{}, err
		}
		if prod.CanDevelop() {
			sub.RoleIDs = append(sub.RoleIDs, AdminRoleID)
		}
	}
	s.mu.Lock()
	s.cache[k] = subjectEntry{s: sub.clone(), expires: now.Add(s.ttl)}
	s.mu.Unlock()
	return sub, nil
}

// Session 返回应用事务的会话变量（第 4.2.3 节）。
func (s *Subjects) Session(ctx context.Context, app string, user uuid.UUID, requestID string) (store.Session, error) {
	sub, err := s.Subject(ctx, app, user)
	if err != nil {
		return store.Session{}, err
	}
	return SessionFor(sub, requestID), nil
}

// Invalidate 丢弃应用的全部缓存（同一实例的成员变更，或收到 roles_changed）。app 为应用引用：正式版 key 同时失效
// 测试环境（其隐式 rol_admin 取自正式版，第 6.20.6 节）；"<key>@test" 只失效测试环境。
func (s *Subjects) Invalidate(app string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, env := store.SplitAppRef(app)
	test := store.AppRef(app, contract.EnvTest)
	for k := range s.cache {
		if k.app == app || (!env.IsTest() && k.app == test) {
			delete(s.cache, k)
		}
	}
}

// InvalidateAll 丢弃全部缓存（listen 连接重连后，第 4.3 节）。
func (s *Subjects) InvalidateAll() {
	s.mu.Lock()
	defer s.mu.Unlock()
	clear(s.cache)
}

// HandleEvent 处理 zeokeel_events：roles_changed 使该应用的缓存失效；不带 app 时表示所有应用
// （例如平台侧删除用户组、调整部门，第 4.3 节、第 8.3 节），使全部缓存失效。
func (s *Subjects) HandleEvent(e store.Event) {
	if e.Type != store.EventRolesChanged {
		return
	}
	if e.App == "" {
		s.InvalidateAll()
		return
	}
	s.Invalidate(e.Ref())
}

// ForPrincipal 返回调用者在应用 key 中、Principal.Env 所选环境的判定事实（第 6.20 节）；pol 为该环境的权限编译产物。
// Principal.ActAs 非空时（"以角色视角试用"，第 6.20.3 节）：只允许测试环境中的 rol_admin（正式版负责人 / 开发者隐式获得），有效角色替换为该角色，
// 用户 ID 与部门不变；其他情况返回 forbidden。
func (s *Subjects) ForPrincipal(ctx context.Context, key string, p *contract.Principal, pol *Policy) (Subject, error) {
	if p == nil {
		return Subject{}, contract.Errorf(contract.CodeUnauthenticated, "未认证")
	}
	sub, err := s.Subject(ctx, store.AppRef(key, p.Env), p.UserID)
	if err != nil || p.ActAs == "" {
		return sub, err
	}
	return ActAs(sub, p, pol)
}

// ActAs 把测试环境 rol_admin（含正式版负责人 / 开发者隐式获得）的有效角色替换为 Principal.ActAs 所指的角色（第 6.20.3 节）。
func ActAs(sub Subject, p *contract.Principal, pol *Policy) (Subject, error) {
	if !p.Env.IsTest() {
		return Subject{}, contract.Errorf(contract.CodeForbidden, "只有测试版支持以角色视角试用")
	}
	if !sub.HasRole(AdminRoleID) {
		return Subject{}, contract.Errorf(contract.CodeForbidden, "只有应用负责人或开发者可以在测试版中以角色视角试用")
	}
	if p.ActAs == AdminRoleName {
		return sub, nil
	}
	id, ok := "", false
	if pol != nil {
		id, ok = pol.RoleIDByName(p.ActAs)
	}
	if !ok {
		return Subject{}, contract.Errorf(contract.CodeForbidden, "测试版中没有角色 %s", p.ActAs)
	}
	sub = sub.clone()
	sub.RoleIDs = []string{id}
	return sub, nil
}

// NotifyRolesChanged 在事务中发送 roles_changed（随提交送达其他实例，第 8.3 节）。
// 调用方提交后还应对本实例的 Subjects 调用 Invalidate。
func NotifyRolesChanged(ctx context.Context, q store.DBTX, app string) error {
	return store.NotifyEvent(ctx, q, store.Event{Type: store.EventRolesChanged, App: app})
}

// SessionFor 把 Subject 转换为会话变量（第 4.2.3 节）；角色、部门为空时为空数组。角色集合按 store.SessionRoleIDs 映射（ADR-240）。
func SessionFor(s Subject, requestID string) store.Session {
	sess := store.Session{UserID: s.UserID, RoleIDs: store.SessionRoleIDs(s.RoleIDs), DeptIDs: slices.Clone(s.DeptIDs), RequestID: requestID}
	if sess.RoleIDs == nil {
		sess.RoleIDs = []string{}
	}
	if sess.DeptIDs == nil {
		sess.DeptIDs = []string{}
	}
	return sess
}

func (s Subject) clone() Subject {
	s.RoleIDs = slices.Clone(s.RoleIDs)
	s.DeptIDs = slices.Clone(s.DeptIDs)
	s.CompanyIDs = slices.Clone(s.CompanyIDs)
	if s.RoleDepts != nil {
		m := make(map[string][]string, len(s.RoleDepts))
		for k, v := range s.RoleDepts {
			m[k] = slices.Clone(v)
		}
		s.RoleDepts = m
	}
	return s
}

//go:embed subjects.sql
var subjectsSQLFile string

// subjectsSQL 是 subjects.sql 中按名称切分的语句。
var subjectsSQL = parseNamedSQL(subjectsSQLFile)

// loadDB 以 zeokeel_app_<key>_rw 只读事务读取有效角色与所属部门（直属部门，含兼职；zeokeel.dept_ids 不含
// 下级部门，下级部门由 department 数据范围的 SQL 经闭包表展开，第 8.5 节）。
func (s *Subjects) loadDB(ctx context.Context, app string, user uuid.UUID) (Subject, error) {
	names, err := store.AppNamesFor(app)
	if err != nil {
		return Subject{}, err
	}
	sub := Subject{UserID: user.String(), RoleIDs: []string{}, DeptIDs: []string{}}
	err = store.InTx(ctx, s.db, store.TxOptions{Role: names.RWRole, ReadOnly: true,
		Session: store.Session{UserID: user.String(), RoleIDs: []string{}, DeptIDs: []string{}}},
		func(ctx context.Context, tx pgx.Tx) error {
			rows, err := tx.Query(ctx, strings.ReplaceAll(subjectsSQL["effective_roles"], "{{sys}}", pgx.Identifier{names.SysSchema}.Sanitize()), user)
			if err != nil {
				return err
			}
			roles, err := pgx.CollectRows(rows, pgx.RowTo[string])
			if err != nil {
				return err
			}
			sub.RoleIDs = append(sub.RoleIDs, roles...)
			rows, err = tx.Query(ctx, subjectsSQL["user_departments"], user)
			if err != nil {
				return err
			}
			var id string
			var primary bool
			_, err = pgx.ForEachRow(rows, []any{&id, &primary}, func() error {
				sub.DeptIDs = append(sub.DeptIDs, id)
				if primary {
					sub.PrimaryDept = id
				}
				return nil
			})
			if err != nil {
				return err
			}
			return loadRoleDepts(ctx, tx, names, user, &sub)
		})
	if err != nil {
		return Subject{}, fmt.Errorf("读取用户 %s 在应用 %s 的角色: %w", user, app, err)
	}
	err = store.InTx(ctx, s.db, store.TxOptions{Role: store.RolePlatformRW, ReadOnly: true}, func(ctx context.Context, tx pgx.Tx) error {
		err := tx.QueryRow(ctx, subjectsSQL["user_level"], user).Scan(&sub.Level)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		rows, err := tx.Query(ctx, subjectsSQL["user_companies"], user)
		if err != nil {
			return err
		}
		var id string
		var primary bool
		_, err = pgx.ForEachRow(rows, []any{&id, &primary}, func() error {
			if !slices.Contains(sub.CompanyIDs, id) {
				sub.CompanyIDs = append(sub.CompanyIDs, id)
			}
			if primary {
				sub.PrimaryCompany = id
			}
			return nil
		})
		return err
	})
	if err != nil {
		return Subject{}, fmt.Errorf("读取用户 %s 的职级与所属公司: %w", user, err)
	}
	return sub, nil
}

// loadRoleDepts 计算按部门授予角色的部门集合（ADR-071）：只为至少有一条带部门绑定的角色建项；
// 同一角色另有不带部门的绑定时并上用户自己的部门。
func loadRoleDepts(ctx context.Context, tx pgx.Tx, names store.AppNames, user uuid.UUID, sub *Subject) error {
	rows, err := tx.Query(ctx, strings.ReplaceAll(subjectsSQL["role_scope_departments"], "{{sys}}", pgx.Identifier{names.SysSchema}.Sanitize()), user)
	if err != nil {
		return err
	}
	var role string
	var dept *string
	var unscoped bool
	sets := map[string][]string{}
	plain := map[string]bool{}
	_, err = pgx.ForEachRow(rows, []any{&role, &dept, &unscoped}, func() error {
		switch {
		case unscoped:
			plain[role] = true
		case dept != nil:
			if !slices.Contains(sets[role], *dept) {
				sets[role] = append(sets[role], *dept)
			}
		default: // 部门已不在闭包表中：仍视为按部门授予（集合可为空）
			if _, ok := sets[role]; !ok {
				sets[role] = []string{}
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	for r, ds := range sets {
		if plain[r] {
			for _, d := range sub.DeptIDs {
				if !slices.Contains(ds, d) {
					ds = append(ds, d)
				}
			}
		}
		if sub.RoleDepts == nil {
			sub.RoleDepts = map[string][]string{}
		}
		sub.RoleDepts[r] = ds
	}
	return nil
}
