package orgsync

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/platform"
)

// PlatformStore 以 platform 根包的同步写入方法实现 Writer、CredentialLoader、ScheduleStore
// （以 system 用户执行，写审计，source = org_sync）。cmd/zeokeel 用 &orgsync.PlatformStore{P: platformService} 注入。
type PlatformStore struct {
	P *platform.Service
}

var (
	_ Writer           = (*PlatformStore)(nil)
	_ CredentialLoader = (*PlatformStore)(nil)
	_ ScheduleStore    = (*PlatformStore)(nil)
	_ Departures       = (*PlatformStore)(nil)
	_ PositionWriter   = (*PlatformStore)(nil)
	_ IMUserWriter     = (*PlatformStore)(nil)
)

func toSyncDept(d Dept) platform.SyncDept {
	return platform.SyncDept{Code: d.Code, Name: d.Name, ParentID: d.ParentID, Sort: d.Sort, LeaderID: d.LeaderID}
}

func toSyncUser(u User) platform.SyncUser {
	ms := make([]platform.SyncMembership, 0, len(u.Departments))
	for _, m := range u.Departments {
		ms = append(ms, platform.SyncMembership{DeptID: m.DeptID, Primary: m.Primary, Title: m.Title})
	}
	return platform.SyncUser{DisplayName: u.DisplayName, Email: u.Email, Phone: u.Phone, Departments: ms}
}

// conflict 把 platform.ErrSyncConflict 转为 ErrConflict（保留原消息）。
func conflict(err error) error {
	if errors.Is(err, platform.ErrSyncConflict) {
		return fmt.Errorf("%v: %w", err, ErrConflict)
	}
	return err
}

// Load 实现 Writer。
func (s *PlatformStore) Load(ctx context.Context, idpID uuid.UUID, codePrefix string) (*State, error) {
	ps, err := s.P.LoadSyncState(ctx, idpID, codePrefix)
	if err != nil {
		return nil, err
	}
	st := &State{}
	for _, d := range ps.Departments {
		st.Departments = append(st.Departments, DeptState{ID: d.ID, Archived: d.Archived,
			Dept: Dept{Code: d.Code, Name: d.Name, ParentID: d.ParentID, Sort: d.Sort, LeaderID: d.LeaderID}})
	}
	for _, u := range ps.Users {
		var ms []Membership
		for _, m := range u.Departments {
			ms = append(ms, Membership{DeptID: m.DeptID, Primary: m.Primary, Title: m.Title})
		}
		st.Users = append(st.Users, UserState{ID: u.ID, Subject: u.Subject, Username: u.Username, ManagerID: u.ManagerID, Active: u.Active,
			User: User{DisplayName: u.DisplayName, Email: u.Email, Phone: u.Phone, Departments: ms}})
	}
	return st, nil
}

// CreateDepartment 实现 Writer。
func (s *PlatformStore) CreateDepartment(ctx context.Context, d Dept) (uuid.UUID, error) {
	return s.P.SyncCreateDepartment(ctx, toSyncDept(d))
}

// UpdateDepartment 实现 Writer。
func (s *PlatformStore) UpdateDepartment(ctx context.Context, id uuid.UUID, d Dept) error {
	return s.P.SyncUpdateDepartment(ctx, id, toSyncDept(d))
}

// ArchiveDepartment 实现 Writer。
func (s *PlatformStore) ArchiveDepartment(ctx context.Context, id uuid.UUID) error {
	return s.P.SyncArchiveDepartment(ctx, id)
}

// CreateUser 实现 Writer。
func (s *PlatformStore) CreateUser(ctx context.Context, idpID uuid.UUID, subject, username string, u User) (uuid.UUID, error) {
	id, err := s.P.SyncCreateUser(ctx, idpID, subject, username, toSyncUser(u))
	return id, conflict(err)
}

// UpdateUser 实现 Writer。
func (s *PlatformStore) UpdateUser(ctx context.Context, id uuid.UUID, u User) error {
	return conflict(s.P.SyncUpdateUser(ctx, id, toSyncUser(u)))
}

// SetUserActive 实现 Writer。
func (s *PlatformStore) SetUserActive(ctx context.Context, id uuid.UUID, active bool) error {
	return s.P.SyncSetUserActive(ctx, id, active)
}

// SetManager 实现 Writer。
func (s *PlatformStore) SetManager(ctx context.Context, id uuid.UUID, manager *uuid.UUID) error {
	return s.P.SyncSetManager(ctx, id, manager)
}

// Credentials 实现 CredentialLoader。
func (s *PlatformStore) Credentials(ctx context.Context, idpID uuid.UUID) (platform.IdPCredentials, error) {
	return s.P.IdPCredentials(ctx, idpID)
}

// Targets 实现 ScheduleStore。
func (s *PlatformStore) Targets(ctx context.Context) ([]Target, error) {
	ts, err := s.P.SyncTargets(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]Target, 0, len(ts))
	for _, t := range ts {
		out = append(out, Target{IdPID: t.IdPID, Sync: t.Sync})
	}
	return out, nil
}

// LastFire 实现 ScheduleStore。
func (s *PlatformStore) LastFire(ctx context.Context, key string) (time.Time, bool, error) {
	return s.P.LastFire(ctx, key)
}

// SetLastFire 实现 ScheduleStore。
func (s *PlatformStore) SetLastFire(ctx context.Context, key string, t time.Time) error {
	return s.P.SetLastFire(ctx, key, t)
}

// EnqueueSync 实现 ScheduleStore。
func (s *PlatformStore) EnqueueSync(ctx context.Context, idpID uuid.UUID) error {
	return s.P.EnqueueIdPSync(ctx, idpID)
}

// Departed 实现 Departures（离职人员的自动交接或通知，ADR-076）。
func (s *PlatformStore) Departed(ctx context.Context, idpID uuid.UUID, users []platform.DepartedUser, handoverTo string) ([]platform.DepartedUser, error) {
	return s.P.SyncDeparted(ctx, idpID, users, handoverTo)
}

// SetUserPositions 按岗位编码整体替换用户岗位（不存在的编码自动建岗位，维护职级；ADR-070）。
// 实现 PositionWriter：Reconcile 在目录配置了岗位映射时调用。
func (s *PlatformStore) SetUserPositions(ctx context.Context, id uuid.UUID, ps []platform.SyncPosition) error {
	return s.P.SyncSetUserPositions(ctx, id, ps)
}

// SetIMUserIDs 实现 IMUserWriter（ADR-084）。
func (s *PlatformStore) SetIMUserIDs(ctx context.Context, idpID uuid.UUID, bySubject map[string]string) error {
	_, err := s.P.SyncSetIMUserIDs(ctx, idpID, bySubject)
	return err
}
