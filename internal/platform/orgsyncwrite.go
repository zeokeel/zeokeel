package platform

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgerrcode"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/store"
)

// 组织同步的写入与调度存储（第 9.4.2、9.4.3 节）。internal/platform/orgsync 的 Writer、CredentialLoader、
// ScheduleStore 由 orgsync.PlatformStore 以这些方法实现。每个写方法一个平台事务，以 system 用户执行，
// 审计的 capability_id 取等价的平台能力，args 中 source = "org_sync"。

//go:embed orgsyncwrite.sql
var orgSyncSQLText string

var orgSyncSQL = parseNamedSQL(orgSyncSQLText)

// auditSourceOrgSync 是组织同步写入的审计来源（args.source）。
const auditSourceOrgSync = "org_sync"

// ErrSyncConflict 表示同步写入时用户名或 email 与已有用户冲突（唯一索引）。
var ErrSyncConflict = errors.New("用户名或 email 已被其他用户使用")

// SyncDept 是写入 platform.department 的同步部门。
type SyncDept struct {
	Code     string
	Name     string
	ParentID *uuid.UUID
	Sort     int
	LeaderID *uuid.UUID
}

// SyncDeptState 是平台中已有的同步部门。
type SyncDeptState struct {
	ID uuid.UUID
	SyncDept
	Archived bool
}

// SyncMembership 是 platform.user_department 的一行（Title 为空表示 NULL）。
type SyncMembership struct {
	DeptID  uuid.UUID
	Primary bool
	Title   string
}

// SyncUser 是同步写入的人员字段；Email、Phone 为空表示 NULL；Departments 整体替换。
type SyncUser struct {
	DisplayName string
	Email       string
	Phone       string
	Departments []SyncMembership
}

// SyncUserState 是平台中经 user_identity 关联到该 IdP 的用户。
type SyncUserState struct {
	ID       uuid.UUID
	Subject  string
	Username string
	SyncUser
	ManagerID *uuid.UUID
	Active    bool
}

// SyncState 是同步前平台中属于该同步的部门与人员。
type SyncState struct {
	Departments []SyncDeptState
	Users       []SyncUserState
}

// SyncTarget 是启用且配置了组织同步的 IdP。
type SyncTarget struct {
	IdPID uuid.UUID
	Sync  OrgSyncConfig
}

func nullStr(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// syncWrite 以 system 用户在平台事务中执行同步写入，并写审计（args 附 source = org_sync）。
func (s *Service) syncWrite(ctx context.Context, capID string, args map[string]any, fn func(ctx context.Context, tx pgx.Tx) (any, error)) error {
	start := s.d.Now()
	c := &contract.Call{CapabilityID: capID, RequestID: s.d.NewID().String(), Principal: &contract.Principal{UserID: contract.SystemUserID}}
	sess := store.Session{UserID: contract.SystemUserID.String(), RequestID: c.RequestID}
	return store.InTx(ctx, s.d.DB, store.TxOptions{Role: store.RolePlatformRW, Session: sess}, func(ctx context.Context, tx pgx.Tx) error {
		summary, err := fn(ctx, tx)
		if err != nil {
			return err
		}
		args["source"] = auditSourceOrgSync
		raw, err := json.Marshal(args)
		if err != nil {
			return fmt.Errorf("编码审计参数: %w", err)
		}
		return s.writeAudit(ctx, tx, c, auditOK, store.RedactJSON(raw), summary, int(s.d.Now().Sub(start).Milliseconds()))
	})
}

func (s *Service) syncRead(ctx context.Context, fn func(ctx context.Context, tx pgx.Tx) error) error {
	sess := store.Session{UserID: contract.SystemUserID.String(), RequestID: s.d.NewID().String()}
	return store.InTx(ctx, s.d.DB, store.TxOptions{Role: store.RolePlatformRW, Session: sess, ReadOnly: true}, fn)
}

// LoadSyncState 读取属于该同步的部门（code 以 codePrefix 开头，含已归档）与关联到 idpID 的人员（含全部成员关系）。
func (s *Service) LoadSyncState(ctx context.Context, idpID uuid.UUID, codePrefix string) (*SyncState, error) {
	st := &SyncState{}
	err := s.syncRead(ctx, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, orgSyncSQL["sync_departments"], codePrefix)
		if err != nil {
			return err
		}
		for rows.Next() {
			var d SyncDeptState
			if err := rows.Scan(&d.ID, &d.Code, &d.Name, &d.ParentID, &d.Sort, &d.LeaderID, &d.Archived); err != nil {
				rows.Close()
				return err
			}
			st.Departments = append(st.Departments, d)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		rows, err = tx.Query(ctx, orgSyncSQL["sync_users"], idpID, contract.SystemUserID)
		if err != nil {
			return err
		}
		idx := map[uuid.UUID]int{}
		var ids []uuid.UUID
		for rows.Next() {
			var u SyncUserState
			if err := rows.Scan(&u.ID, &u.Subject, &u.Username, &u.DisplayName, &u.Email, &u.Phone, &u.ManagerID, &u.Active); err != nil {
				rows.Close()
				return err
			}
			idx[u.ID] = len(st.Users)
			ids = append(ids, u.ID)
			st.Users = append(st.Users, u)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		rows, err = tx.Query(ctx, orgSyncSQL["sync_memberships"], ids)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var uid uuid.UUID
			var m SyncMembership
			if err := rows.Scan(&uid, &m.DeptID, &m.Primary, &m.Title); err != nil {
				return err
			}
			u := &st.Users[idx[uid]]
			u.Departments = append(u.Departments, m)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("读取同步现状: %w", err)
	}
	return st, nil
}

func deptArgs(id uuid.UUID, d SyncDept) map[string]any {
	return map[string]any{"id": id, "code": d.Code, "name": d.Name, "parentId": d.ParentID, "sort": d.Sort, "leaderId": d.LeaderID}
}

// SyncCreateDepartment 新建 active 同步部门（重算部门闭包）。
func (s *Service) SyncCreateDepartment(ctx context.Context, d SyncDept) (uuid.UUID, error) {
	id := s.d.NewID()
	err := s.syncWrite(ctx, "platform.department.create", deptArgs(id, d), func(ctx context.Context, tx pgx.Tx) (any, error) {
		if err := checkActiveParent(ctx, tx, d.ParentID); err != nil {
			return nil, err
		}
		if _, err := tx.Exec(ctx, orgSyncSQL["dept_insert"], id, d.ParentID, d.Name, d.Code, d.LeaderID, d.Sort); err != nil {
			return nil, err
		}
		if err := moveInClosure(ctx, tx, deptClosure, id, d.ParentID); err != nil {
			return nil, err
		}
		return map[string]any{"id": id}, nil
	})
	if err != nil {
		return uuid.Nil, err
	}
	return id, nil
}

// SyncUpdateDepartment 更新名称、上级（重算闭包）、排序、负责人，并把状态设为 active。
func (s *Service) SyncUpdateDepartment(ctx context.Context, id uuid.UUID, d SyncDept) error {
	return s.syncWrite(ctx, "platform.department.update", deptArgs(id, d), func(ctx context.Context, tx pgx.Tx) (any, error) {
		var parent *uuid.UUID
		if err := tx.QueryRow(ctx, orgSyncSQL["dept_lock"], id).Scan(&parent); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return nil, notFound("部门")
			}
			return nil, err
		}
		if err := checkActiveParent(ctx, tx, d.ParentID); err != nil {
			return nil, err
		}
		moved := !sameID(parent, d.ParentID)
		if moved {
			if err := moveInClosure(ctx, tx, deptClosure, id, d.ParentID); err != nil {
				if errors.Is(err, errCycle) {
					return nil, validation("parentId", reasonInvalid, "不能移到自身或自身的下级部门下")
				}
				return nil, err
			}
		}
		if _, err := tx.Exec(ctx, orgSyncSQL["dept_update"], id, d.ParentID, d.Name, d.Sort, d.LeaderID); err != nil {
			return nil, err
		}
		if moved { // 含下级部门的角色绑定随闭包变化
			if err := notifyRolesChanged(ctx, tx); err != nil {
				return nil, err
			}
		}
		return map[string]any{"id": id}, nil
	})
}

func sameID(a, b *uuid.UUID) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

// SyncArchiveDepartment 归档同步部门；下面还有未归档的下级部门时返回错误。
func (s *Service) SyncArchiveDepartment(ctx context.Context, id uuid.UUID) error {
	return s.syncWrite(ctx, "platform.department.archive", map[string]any{"id": id}, func(ctx context.Context, tx pgx.Tx) (any, error) {
		if _, err := loadDept(ctx, tx, id, true); err != nil {
			return nil, err
		}
		var children int
		if err := tx.QueryRow(ctx, orgSyncSQL["dept_active_children"], id).Scan(&children); err != nil {
			return nil, err
		}
		if children > 0 {
			return nil, validation("id", reasonInvalid, fmt.Sprintf("部门下还有 %d 个未归档的下级部门", children))
		}
		if _, err := tx.Exec(ctx, orgSyncSQL["dept_archive"], id); err != nil {
			return nil, err
		}
		return map[string]any{"id": id, "status": deptArchived}, nil
	})
}

func assigns(ms []SyncMembership) []deptAssign {
	out := make([]deptAssign, 0, len(ms))
	for _, m := range ms {
		out = append(out, deptAssign{ID: m.DeptID, IsPrimary: m.Primary, Title: nullStr(m.Title)})
	}
	return out
}

func userArgs(id uuid.UUID, u SyncUser) map[string]any {
	depts := make([]map[string]any, 0, len(u.Departments))
	for _, m := range u.Departments {
		depts = append(depts, map[string]any{"id": m.DeptID, "isPrimary": m.Primary, "title": m.Title})
	}
	return map[string]any{"id": id, "displayName": u.DisplayName, "email": nullStr(u.Email), "phone": nullStr(u.Phone), "departments": depts}
}

// writeMemberships 整体替换成员关系并广播 roles_changed（部门成员影响有效角色）。
func writeMemberships(ctx context.Context, tx pgx.Tx, id uuid.UUID, ms []SyncMembership) error {
	if err := setDepartments(ctx, tx, id, assigns(ms)); err != nil {
		return err
	}
	return notifyRolesChanged(ctx, tx)
}

func isUniqueViolation(err error) bool {
	var pe *pgconn.PgError
	return errors.As(err, &pe) && pe.Code == pgerrcode.UniqueViolation
}

// SyncCreateUser 新建 active 用户（无本地密码）并写入 user_identity(idpID, subject) 与成员关系。
// 用户名为保留名或与已有用户的用户名、email 冲突时返回 ErrSyncConflict（可用 errors.Is 判断）。
func (s *Service) SyncCreateUser(ctx context.Context, idpID uuid.UUID, subject, username string, u SyncUser) (uuid.UUID, error) {
	if reservedUsernames[username] {
		return uuid.Nil, fmt.Errorf("用户名 %s 为保留名: %w", username, ErrSyncConflict)
	}
	id := s.d.NewID()
	args := userArgs(id, u)
	args["username"], args["idpId"], args["subject"] = username, idpID, subject
	err := s.syncWrite(ctx, "platform.user.create", args, func(ctx context.Context, tx pgx.Tx) (any, error) {
		tag, err := tx.Exec(ctx, orgSyncSQL["user_insert"], id, username, u.DisplayName, nullStr(u.Email), nullStr(u.Phone), s.d.Now())
		if err != nil {
			return nil, err
		}
		if tag.RowsAffected() == 0 {
			return nil, fmt.Errorf("用户名 %s: %w", username, ErrSyncConflict)
		}
		if _, err := tx.Exec(ctx, orgSyncSQL["identity_insert"], idpID, subject, id); err != nil {
			return nil, fmt.Errorf("写入外部身份: %w", err)
		}
		if err := moveInClosure(ctx, tx, userClosure, id, nil); err != nil {
			return nil, err
		}
		if len(u.Departments) > 0 {
			if err := writeMemberships(ctx, tx, id, u.Departments); err != nil {
				return nil, err
			}
		}
		return map[string]any{"id": id}, nil
	})
	if err != nil {
		return uuid.Nil, err
	}
	return id, nil
}

// lockSyncUser 锁定可由同步修改的用户：system 与 is_service 用户拒绝。
func lockSyncUser(ctx context.Context, tx pgx.Tx, id uuid.UUID) error {
	_, isService, err := lockUser(ctx, tx, id)
	if err != nil {
		return err
	}
	if isService {
		return contract.Errorf(contract.CodeInvalidInput, "服务账号不参与组织同步")
	}
	return nil
}

// SyncUpdateUser 更新显示名、email、手机与成员关系（整体替换）；email 冲突时返回 ErrSyncConflict。
func (s *Service) SyncUpdateUser(ctx context.Context, id uuid.UUID, u SyncUser) error {
	err := s.syncWrite(ctx, "platform.user.update", userArgs(id, u), func(ctx context.Context, tx pgx.Tx) (any, error) {
		if err := lockSyncUser(ctx, tx, id); err != nil {
			return nil, err
		}
		if u.Email != "" {
			var taken bool
			if err := tx.QueryRow(ctx, orgSyncSQL["email_taken"], u.Email, id).Scan(&taken); err != nil {
				return nil, err
			}
			if taken {
				return nil, fmt.Errorf("email %s: %w", u.Email, ErrSyncConflict)
			}
		}
		if _, err := tx.Exec(ctx, orgSyncSQL["user_update"], id, u.DisplayName, nullStr(u.Email), nullStr(u.Phone), s.d.Now()); err != nil {
			return nil, err
		}
		if err := writeMemberships(ctx, tx, id, u.Departments); err != nil {
			return nil, err
		}
		return map[string]any{"id": id}, nil
	})
	if err != nil && isUniqueViolation(err) {
		return fmt.Errorf("%v: %w", err, ErrSyncConflict)
	}
	return err
}

// SyncSetUserActive 设置 active / disabled；停用时删除会话并吊销令牌（第 9.2 节），不能停用最后一个平台管理员。
func (s *Service) SyncSetUserActive(ctx context.Context, id uuid.UUID, active bool) error {
	status, capID := UserActive, "platform.user.enable"
	if !active {
		status, capID = UserDisabled, "platform.user.disable"
	}
	return s.syncWrite(ctx, capID, map[string]any{"id": id}, func(ctx context.Context, tx pgx.Tx) (any, error) {
		if !active {
			if err := lockAdminSet(ctx, tx); err != nil {
				return nil, err
			}
		}
		if err := lockSyncUser(ctx, tx, id); err != nil {
			return nil, err
		}
		if !active {
			if err := ensureNotLocalAdmin(ctx, tx, id); err != nil {
				return nil, err
			}
		}
		if _, err := tx.Exec(ctx, orgSyncSQL["user_set_status"], id, status, s.d.Now()); err != nil {
			return nil, err
		}
		if active {
			return map[string]any{"id": id, "status": status}, nil
		}
		if err := ensureAdminRemains(ctx, tx); err != nil {
			return nil, err
		}
		n, err := s.revokeUserAuth(ctx, tx, id)
		if err != nil {
			return nil, err
		}
		return map[string]any{"id": id, "status": status, "sessionsRevoked": n}, nil
	})
}

// SyncSetManager 设置直属上级并重算汇报关系闭包；成环时返回错误。
func (s *Service) SyncSetManager(ctx context.Context, id uuid.UUID, manager *uuid.UUID) error {
	return s.syncWrite(ctx, "platform.user.update", map[string]any{"id": id, "managerId": manager}, func(ctx context.Context, tx pgx.Tx) (any, error) {
		if err := lockSyncUser(ctx, tx, id); err != nil {
			return nil, err
		}
		if err := setManager(ctx, tx, id, manager); err != nil {
			return nil, err
		}
		return map[string]any{"id": id}, nil
	})
}

// IdPCredentials 读取 IdP 配置并解密其 secret（只供同步任务处理器在内存中使用）。
func (s *Service) IdPCredentials(ctx context.Context, idpID uuid.UUID) (IdPCredentials, error) {
	var kind string
	var cfg, sync []byte
	var secret *string
	var enabled bool
	err := s.syncRead(ctx, func(ctx context.Context, tx pgx.Tx) error {
		err := tx.QueryRow(ctx, orgSyncSQL["idp_credentials"], idpID).Scan(&kind, &cfg, &secret, &enabled, &sync)
		if errors.Is(err, pgx.ErrNoRows) {
			return notFound("身份提供方")
		}
		return err
	})
	if err != nil {
		return IdPCredentials{}, err
	}
	if !enabled {
		return IdPCredentials{}, contract.Errorf(contract.CodeInvalidInput, "身份提供方已停用")
	}
	cred := IdPCredentials{IdPID: idpID.String(), Kind: kind}
	if err := json.Unmarshal(cfg, &cred.Config); err != nil {
		return IdPCredentials{}, fmt.Errorf("解析身份提供方配置: %w", err)
	}
	cred.ClientID, _ = cred.Config["clientId"].(string)
	if len(sync) > 0 {
		if err := json.Unmarshal(sync, &cred.Sync); err != nil {
			return IdPCredentials{}, fmt.Errorf("解析组织同步配置: %w", err)
		}
	}
	if secret != nil {
		if s.d.DecryptSecret == nil {
			return IdPCredentials{}, contract.Errorf(contract.CodeUnavailable, "密钥解密服务未启用")
		}
		if cred.Secret, err = s.d.DecryptSecret(*secret); err != nil {
			return IdPCredentials{}, fmt.Errorf("解密身份提供方密钥: %w", err)
		}
	}
	if IsIMKind(kind) {
		if cred.Secret != "" {
			sec, err := ParseIMSecret(cred.Secret)
			if err != nil {
				return IdPCredentials{}, fmt.Errorf("身份提供方密钥格式无效: %w", err)
			}
			cred.Secret = sec.ForDirectory()
		}
		if kind == IdPKindWeCom && cred.Sync.CorpID == "" {
			cred.Sync.CorpID = cred.ClientID
		}
	}
	return cred, nil
}

// SyncSetIMUserIDs 按 subject 写入 user_identity.im_user_id（只更新有变化的行），返回更新的行数（ADR-084）。
// 只是推送地址，不写审计。
func (s *Service) SyncSetIMUserIDs(ctx context.Context, idpID uuid.UUID, bySubject map[string]string) (int, error) {
	if len(bySubject) == 0 {
		return 0, nil
	}
	subs := make([]string, 0, len(bySubject))
	ids := make([]string, 0, len(bySubject))
	for sub, id := range bySubject {
		if sub == "" || id == "" {
			continue
		}
		subs = append(subs, sub)
		ids = append(ids, id)
	}
	var n int64
	sess := store.Session{UserID: contract.SystemUserID.String(), RequestID: s.d.NewID().String()}
	err := store.InTx(ctx, s.d.DB, store.TxOptions{Role: store.RolePlatformRW, Session: sess}, func(ctx context.Context, tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, orgSyncSQL["identity_set_im_users"], idpID, subs, ids)
		n = tag.RowsAffected()
		return err
	})
	if err != nil {
		return 0, fmt.Errorf("写入 IM 用户 ID: %w", err)
	}
	return int(n), nil
}

// SyncTargets 返回 enabled = true 且配置了组织同步（sync 非空）的 IdP。
func (s *Service) SyncTargets(ctx context.Context) ([]SyncTarget, error) {
	var out []SyncTarget
	err := s.syncRead(ctx, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, orgSyncSQL["sync_targets"])
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var t SyncTarget
			var raw []byte
			if err := rows.Scan(&t.IdPID, &raw); err != nil {
				return err
			}
			if json.Unmarshal(raw, &t.Sync) != nil {
				continue // 保存时已校验；损坏的配置跳过
			}
			out = append(out, t)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("读取组织同步配置: %w", err)
	}
	return out, nil
}

// LastFire 读取 platform.schedule_state 中键的上次触发时间；不存在时 ok 为 false。
func (s *Service) LastFire(ctx context.Context, key string) (time.Time, bool, error) {
	var at time.Time
	err := s.syncRead(ctx, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, orgSyncSQL["schedule_get"], key).Scan(&at)
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return time.Time{}, false, nil
	}
	if err != nil {
		return time.Time{}, false, fmt.Errorf("读取调度状态: %w", err)
	}
	return at, true, nil
}

// SetLastFire 写入（插入或更新）键的上次触发时间。
func (s *Service) SetLastFire(ctx context.Context, key string, t time.Time) error {
	sess := store.Session{UserID: contract.SystemUserID.String(), RequestID: s.d.NewID().String()}
	err := store.InTx(ctx, s.d.DB, store.TxOptions{Role: store.RolePlatformRW, Session: sess}, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, orgSyncSQL["schedule_set"], key, t)
		return err
	})
	if err != nil {
		return fmt.Errorf("写入调度状态: %w", err)
	}
	return nil
}

// EnqueueIdPSync 以 system 用户入队 idp.sync 任务（与 platform.idp.sync 相同的 unique_key，已有排队或执行中的不重复）。
func (s *Service) EnqueueIdPSync(ctx context.Context, idpID uuid.UUID) error {
	sess := store.Session{UserID: contract.SystemUserID.String(), RequestID: s.d.NewID().String()}
	err := store.InTx(ctx, s.d.DB, store.TxOptions{Role: store.RolePlatformRW, Session: sess}, func(ctx context.Context, tx pgx.Tx) error {
		_, _, err := s.enqueueIdPSync(ctx, tx, idpID, contract.SystemUserID)
		return err
	})
	if err != nil {
		return fmt.Errorf("入队同步任务: %w", err)
	}
	return nil
}
