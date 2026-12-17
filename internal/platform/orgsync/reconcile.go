package orgsync

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/platform"
)

// ErrConflict 由 Writer 在唯一性冲突（用户名、email）时返回（可包装）。
var ErrConflict = errors.New("唯一性冲突")

// Dept 是写入 platform.department 的同步部门。
type Dept struct {
	Code     string
	Name     string
	ParentID *uuid.UUID
	Sort     int
	LeaderID *uuid.UUID
}

// DeptState 是平台中已有的同步部门。
type DeptState struct {
	ID uuid.UUID
	Dept
	Archived bool
}

// Membership 是 platform.user_department 的一行。
type Membership struct {
	DeptID  uuid.UUID
	Primary bool
	Title   string
}

// User 是同步写入的人员字段（用户名只在创建时写入）。Departments 是用户的全部成员关系（替换写入）。
type User struct {
	DisplayName string
	Email       string // 空表示 NULL
	Phone       string // 空表示 NULL
	Departments []Membership
}

// UserState 是平台中已关联到该 IdP 的用户。
type UserState struct {
	ID       uuid.UUID
	Subject  string
	Username string
	User
	ManagerID *uuid.UUID
	Active    bool // status = active；disabled 为 false
}

// State 是同步前平台中属于该同步的数据（第 9.4.2 节 "归属"）。
type State struct {
	Departments []DeptState // code 以 "<provider>:" 开头的部门（含已归档）
	Users       []UserState // user_identity 关联到该 IdP 的用户（含成员关系，包括手工部门中的）
}

// Writer 写入平台用户与部门。由 cmd/zeokeel 以 platform 根包的写函数适配（同步以 system 用户执行，写审计）。
type Writer interface {
	Load(ctx context.Context, idpID uuid.UUID, codePrefix string) (*State, error)
	CreateDepartment(ctx context.Context, d Dept) (uuid.UUID, error)
	// UpdateDepartment 更新名称、上级、排序、负责人，并把状态设为 active。
	UpdateDepartment(ctx context.Context, id uuid.UUID, d Dept) error
	ArchiveDepartment(ctx context.Context, id uuid.UUID) error
	// CreateUser 新建 active 用户（无密码）并写入 user_identity(idpID, subject)；用户名或 email 冲突时返回 ErrConflict。
	CreateUser(ctx context.Context, idpID uuid.UUID, subject, username string, u User) (uuid.UUID, error)
	// UpdateUser 更新显示名、email、手机与成员关系；email 冲突时返回 ErrConflict。
	UpdateUser(ctx context.Context, id uuid.UUID, u User) error
	// SetUserActive 设置 active / disabled；停用时删除会话、吊销刷新令牌并发送 auth_revoked（第 9.2 节）。
	SetUserActive(ctx context.Context, id uuid.UUID, active bool) error
	// SetManager 设置直属上级（重算汇报关系闭包，成环时返回错误）。
	SetManager(ctx context.Context, id uuid.UUID, manager *uuid.UUID) error
}

// PositionWriter 是 Writer 的可选扩展：按岗位编码整体替换用户岗位（ADR-070、ADR-079）。
// 目录配置了岗位映射（Directory.PositionsMapped）且 Writer 实现了它时，Reconcile 为每个在职同步人员调用。
type PositionWriter interface {
	SetUserPositions(ctx context.Context, id uuid.UUID, ps []platform.SyncPosition) error
}

// IMUserWriter 是 Writer 的可选扩展：按 subject 写入 user_identity.im_user_id（个人工作通知，ADR-084）。
// Reconcile 在人员写入之后，对在职且目录给出了 IMUserID 的同步人员调用一次。
type IMUserWriter interface {
	SetIMUserIDs(ctx context.Context, idpID uuid.UUID, bySubject map[string]string) error
}

type reconciler struct {
	ctx   context.Context
	w     Writer
	idpID uuid.UUID
	// created 是本次新建的部门（设置负责人不计为更新）
	created map[uuid.UUID]bool
	report  *platform.SyncReport
	// 同步部门：code → 状态（写入后更新）
	depts       map[string]*DeptState
	deptUpdated map[uuid.UUID]bool
	userUpdated map[uuid.UUID]bool
	// subject → 用户
	users map[string]*UserState
}

func (r *reconciler) errorf(format string, a ...any) {
	r.report.Errors = append(r.report.Errors, fmt.Sprintf(format, a...))
}

// Reconcile 把外部目录按第 9.4.2 节写入平台，返回差异报告（不含起止时间）。
// 外部目录既没有部门也没有人员时返回错误且不写入；单项写入失败只记入报告。Load 等整体性错误直接返回。
func Reconcile(ctx context.Context, w Writer, idpID uuid.UUID, provider string, dir *platform.Directory) (*platform.SyncReport, error) {
	if dir == nil || (len(dir.Departments) == 0 && len(dir.Users) == 0) {
		return nil, fmt.Errorf("外部目录为空（没有部门也没有人员），可能是配置或权限错误，本次同步不写入")
	}
	st, err := w.Load(ctx, idpID, DeptCode(provider, ""))
	if err != nil {
		return nil, fmt.Errorf("读取平台现状: %w", err)
	}
	r := &reconciler{ctx: ctx, w: w, idpID: idpID, created: map[uuid.UUID]bool{}, report: &platform.SyncReport{}, depts: map[string]*DeptState{},
		deptUpdated: map[uuid.UUID]bool{}, userUpdated: map[uuid.UUID]bool{}, users: map[string]*UserState{}}
	for i := range st.Departments {
		d := st.Departments[i]
		r.depts[d.Code] = &d
	}
	for i := range st.Users {
		u := st.Users[i]
		r.users[u.Subject] = &u
	}
	r.upsertDepartments(dir.Departments)
	present := r.upsertUsers(dir.Users)
	r.disableMissing(present)
	r.setManagers(dir.Users)
	if iw, ok := w.(IMUserWriter); ok {
		r.setIMUserIDs(iw, dir.Users)
	}
	if pw, ok := w.(PositionWriter); ok && dir.PositionsMapped {
		r.setPositions(pw, dir.Users)
	}
	r.setLeaders(dir.Departments)
	r.archiveMissing(dir.Departments)
	return r.report, nil
}

// upsertDepartments 按树自上而下新建或更新（不含负责人）。
func (r *reconciler) upsertDepartments(ds []platform.DirectoryDepartment) {
	inDir := map[string]bool{}
	for _, d := range ds {
		inDir[d.Code] = true
	}
	done := map[string]bool{}
	pending := slices.Clone(ds)
	for len(pending) > 0 {
		var next []platform.DirectoryDepartment
		for _, d := range pending {
			if d.ParentCode != "" && inDir[d.ParentCode] && !done[d.ParentCode] {
				next = append(next, d)
				continue
			}
			r.upsertDept(d, d.ParentCode)
			done[d.Code] = true
		}
		if len(next) == len(pending) {
			// 剩余的部门上级关系成环：作为顶级部门写入并记录。
			for _, d := range next {
				r.errorf("部门 %s（%s）的上级关系成环，作为顶级部门同步", d.Name, d.Code)
				r.upsertDept(d, "")
			}
			return
		}
		pending = next
	}
}

func (r *reconciler) upsertDept(d platform.DirectoryDepartment, parentCode string) {
	var parent *uuid.UUID
	if p := r.depts[parentCode]; parentCode != "" && p != nil && !p.Archived {
		parent = &p.ID
	}
	cur := r.depts[d.Code]
	want := Dept{Code: d.Code, Name: d.Name, ParentID: parent, Sort: d.Sort}
	if cur == nil {
		id, err := r.w.CreateDepartment(r.ctx, want)
		if err != nil {
			r.errorf("新建部门 %s（%s）失败: %v", d.Name, d.Code, err)
			return
		}
		r.depts[d.Code] = &DeptState{ID: id, Dept: want}
		r.created[id] = true
		r.report.DepartmentsCreated++
		return
	}
	want.LeaderID = cur.LeaderID
	if !cur.Archived && cur.Name == want.Name && eqID(cur.ParentID, want.ParentID) && cur.Sort == want.Sort {
		return
	}
	if err := r.w.UpdateDepartment(r.ctx, cur.ID, want); err != nil {
		r.errorf("更新部门 %s（%s）失败: %v", d.Name, d.Code, err)
		return
	}
	cur.Dept, cur.Archived = want, false
	r.markDept(cur.ID)
}

func (r *reconciler) markDept(id uuid.UUID) {
	if !r.deptUpdated[id] {
		r.deptUpdated[id] = true
		r.report.DepartmentsUpdated++
	}
}

func (r *reconciler) markUser(id uuid.UUID) {
	if !r.userUpdated[id] {
		r.userUpdated[id] = true
		r.report.UsersUpdated++
	}
}

func eqID(a, b *uuid.UUID) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

// syncedDeptIDs 是同步部门的 ID 集合（用于区分手工部门的成员关系）。
func (r *reconciler) syncedDeptIDs() map[uuid.UUID]bool {
	s := map[uuid.UUID]bool{}
	for _, d := range r.depts {
		s[d.ID] = true
	}
	return s
}

// memberships 计算用户的目标成员关系：同步部门以外部为准，手工部门保留（外部有主部门时取消其主部门）。
func (r *reconciler) memberships(u platform.DirectoryUser, cur []Membership, synced map[uuid.UUID]bool) []Membership {
	out := []Membership{}
	hasPrimary := false
	seen := map[uuid.UUID]bool{}
	for _, m := range u.Departments {
		d := r.depts[m.Code]
		if d == nil || d.Archived || seen[d.ID] {
			continue
		}
		seen[d.ID] = true
		p := m.Primary && !hasPrimary
		hasPrimary = hasPrimary || p
		out = append(out, Membership{DeptID: d.ID, Primary: p, Title: m.Title})
	}
	for _, m := range cur {
		if synced[m.DeptID] {
			continue
		}
		if hasPrimary {
			m.Primary = false
		}
		out = append(out, m)
	}
	slices.SortFunc(out, func(a, b Membership) int { return strings.Compare(a.DeptID.String(), b.DeptID.String()) })
	return out
}

// upsertUsers 新建或更新在职人员、停用离职人员；返回目录中出现的 subject。
func (r *reconciler) upsertUsers(us []platform.DirectoryUser) map[string]bool {
	present := map[string]bool{}
	synced := r.syncedDeptIDs()
	for _, u := range us {
		present[u.Subject] = true
		cur := r.users[u.Subject]
		if !u.Active {
			if cur != nil && cur.Active {
				r.disable(cur)
			}
			continue
		}
		var curDepts []Membership
		if cur != nil {
			curDepts = cur.Departments
		}
		want := User{DisplayName: u.DisplayName, Email: u.Email, Phone: u.Phone, Departments: r.memberships(u, curDepts, synced)}
		if cur == nil {
			id, err := r.w.CreateUser(r.ctx, r.idpID, u.Subject, u.Username, want)
			if err != nil {
				if errors.Is(err, ErrConflict) {
					r.errorf("用户名冲突：%s（%s）已被其他用户使用（用户名或 email），未同步", u.Username, u.DisplayName)
				} else {
					r.errorf("新建人员 %s 失败: %v", u.Username, err)
				}
				continue
			}
			r.users[u.Subject] = &UserState{ID: id, Subject: u.Subject, Username: u.Username, User: want, Active: true}
			r.report.UsersCreated++
			continue
		}
		if !cur.Active {
			if err := r.w.SetUserActive(r.ctx, cur.ID, true); err != nil {
				r.errorf("恢复人员 %s 失败: %v", cur.Username, err)
				continue
			}
			cur.Active = true
			r.markUser(cur.ID)
		}
		slices.SortFunc(cur.Departments, func(a, b Membership) int { return strings.Compare(a.DeptID.String(), b.DeptID.String()) })
		if cur.DisplayName == want.DisplayName && cur.Email == want.Email && cur.Phone == want.Phone && slices.Equal(cur.Departments, want.Departments) {
			continue
		}
		err := r.w.UpdateUser(r.ctx, cur.ID, want)
		if errors.Is(err, ErrConflict) {
			r.errorf("email 冲突：%s 的 email %s 已被其他用户使用，未更新 email", cur.Username, want.Email)
			want.Email = cur.Email
			err = r.w.UpdateUser(r.ctx, cur.ID, want)
		}
		if err != nil {
			r.errorf("更新人员 %s 失败: %v", cur.Username, err)
			continue
		}
		cur.User = want
		r.markUser(cur.ID)
	}
	return present
}

func (r *reconciler) disable(u *UserState) {
	if err := r.w.SetUserActive(r.ctx, u.ID, false); err != nil {
		r.errorf("停用人员 %s 失败: %v", u.Username, err)
		return
	}
	u.Active = false
	r.report.UsersDisabled++
	r.report.Departed = append(r.report.Departed, platform.DepartedUser{UserID: u.ID, Username: u.Username, ManagerID: u.ManagerID})
}

func (r *reconciler) disableMissing(present map[string]bool) {
	for _, u := range sortedUsers(r.users) {
		if !present[u.Subject] && u.Active {
			r.disable(u)
		}
	}
}

func sortedUsers(m map[string]*UserState) []*UserState {
	out := make([]*UserState, 0, len(m))
	for _, u := range m {
		out = append(out, u)
	}
	slices.SortFunc(out, func(a, b *UserState) int { return cmp.Compare(a.Subject, b.Subject) })
	return out
}

// activeID 返回在职同步人员的 ID；不在同步范围内或已停用时为 nil。
func (r *reconciler) activeID(sub string) *uuid.UUID {
	if u := r.users[sub]; sub != "" && u != nil && u.Active {
		id := u.ID
		return &id
	}
	return nil
}

func (r *reconciler) setManagers(us []platform.DirectoryUser) {
	for _, du := range us {
		u := r.users[du.Subject]
		if !du.Active || u == nil || !u.Active {
			continue
		}
		want := r.activeID(du.ManagerSub)
		if want != nil && *want == u.ID {
			want = nil
		}
		if eqID(u.ManagerID, want) {
			continue
		}
		if err := r.w.SetManager(r.ctx, u.ID, want); err != nil {
			r.errorf("设置 %s 的直属上级失败: %v", u.Username, err)
			continue
		}
		u.ManagerID = want
		r.markUser(u.ID)
	}
}

func (r *reconciler) setLeaders(ds []platform.DirectoryDepartment) {
	for _, dd := range ds {
		d := r.depts[dd.Code]
		if d == nil || d.Archived {
			continue
		}
		want := r.activeID(dd.LeaderSub)
		if eqID(d.LeaderID, want) {
			continue
		}
		nd := d.Dept
		nd.LeaderID = want
		if err := r.w.UpdateDepartment(r.ctx, d.ID, nd); err != nil {
			r.errorf("设置部门 %s 的负责人失败: %v", d.Name, err)
			continue
		}
		d.Dept = nd
		if !r.created[d.ID] {
			r.markDept(d.ID)
		}
	}
}

// archiveMissing 自下而上归档外部已不存在的同步部门。
func (r *reconciler) archiveMissing(ds []platform.DirectoryDepartment) {
	inDir := map[string]bool{}
	for _, d := range ds {
		inDir[d.Code] = true
	}
	byID := map[uuid.UUID]*DeptState{}
	for _, d := range r.depts {
		byID[d.ID] = d
	}
	depth := func(d *DeptState) int {
		n := 0
		for p := d.ParentID; p != nil && n < 1000; n++ {
			pd := byID[*p]
			if pd == nil {
				break
			}
			p = pd.ParentID
		}
		return n
	}
	var gone []*DeptState
	for code, d := range r.depts {
		if !inDir[code] && !d.Archived {
			gone = append(gone, d)
		}
	}
	slices.SortFunc(gone, func(a, b *DeptState) int {
		if c := cmp.Compare(depth(b), depth(a)); c != 0 {
			return c
		}
		return cmp.Compare(a.Code, b.Code)
	})
	for _, d := range gone {
		if err := r.w.ArchiveDepartment(r.ctx, d.ID); err != nil {
			r.errorf("归档部门 %s（%s）失败: %v", d.Name, d.Code, err)
			continue
		}
		d.Archived = true
		r.report.DepartmentsArchived++
	}
}

// setPositions 按成员关系的 PositionCode 组装岗位：任职部门取映射后的同步部门，主部门对应主岗位，主岗位排在最前。
// 职务未映射的人员以空列表调用（清除以前同步的岗位）。Writer 在与现状相同时不写入。
func (r *reconciler) setPositions(pw PositionWriter, us []platform.DirectoryUser) {
	for _, du := range us {
		u := r.users[du.Subject]
		if !du.Active || u == nil || !u.Active {
			continue
		}
		ps := []platform.SyncPosition{}
		hasPrimary := false
		for _, m := range du.Departments {
			d := r.depts[m.Code]
			if m.PositionCode == "" || d == nil || d.Archived {
				continue
			}
			id := d.ID
			p := platform.SyncPosition{Code: m.PositionCode, DeptID: &id, Primary: m.Primary && !hasPrimary}
			hasPrimary = hasPrimary || p.Primary
			if p.Primary {
				ps = append([]platform.SyncPosition{p}, ps...)
			} else {
				ps = append(ps, p)
			}
		}
		if err := pw.SetUserPositions(r.ctx, u.ID, ps); err != nil {
			r.errorf("设置 %s 的岗位失败: %v", u.Username, err)
		}
	}
}

// setIMUserIDs 写入在职同步人员的 IM 用户 ID；失败只记入报告。
func (r *reconciler) setIMUserIDs(iw IMUserWriter, us []platform.DirectoryUser) {
	m := map[string]string{}
	for _, du := range us {
		if u := r.users[du.Subject]; du.Active && du.IMUserID != "" && u != nil && u.Active {
			m[du.Subject] = du.IMUserID
		}
	}
	if len(m) == 0 {
		return
	}
	if err := iw.SetIMUserIDs(r.ctx, r.idpID, m); err != nil {
		r.errorf("写入 IM 用户 ID 失败: %v", err)
	}
}
