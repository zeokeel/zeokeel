package orgsync

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/platform"
)

// CredentialLoader 读取 IdP 配置并解密其 secret（cmd/zeokeel 以 platform 根包适配）。
type CredentialLoader interface {
	Credentials(ctx context.Context, idpID uuid.UUID) (platform.IdPCredentials, error)
}

// Departures 处理同步中离职（被停用）的人员（ADR-076）：handoverTo = manager 时以其上级为接收人创建离职交接，
// 否则通知平台管理员。返回补上 HandoverID 的人员列表。cmd/zeokeel 以 platform 根包实现（PlatformStore）。
type Departures interface {
	Departed(ctx context.Context, idpID uuid.UUID, users []platform.DepartedUser, handoverTo string) ([]platform.DepartedUser, error)
}

// Syncer 是 idp.sync 任务（platform.JobKindIdPSync）的处理器。
type Syncer struct {
	Sources []platform.DirectorySource
	Creds   CredentialLoader
	Writer  Writer
	// Departures 处理离职人员；为空且 Writer 实现了 Departures 时使用 Writer，否则不处理。
	Departures Departures
	Now        func() time.Time // 默认 time.Now
}

func (s *Syncer) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// JobPayload 是 idp.sync 任务的 payload（platform.idp.sync 与定时入口写入）。
type JobPayload struct {
	IdPID uuid.UUID `json:"idpId"`
}

// HandleJob 执行一个 idp.sync 任务，返回写入任务 result 的差异报告 JSON。返回错误时任务按队列规则重试。
func (s *Syncer) HandleJob(ctx context.Context, payload json.RawMessage) (json.RawMessage, error) {
	var p JobPayload
	if err := json.Unmarshal(payload, &p); err != nil {
		return nil, fmt.Errorf("idp.sync payload 无效: %w", err)
	}
	r, err := s.Sync(ctx, p.IdPID)
	if err != nil {
		return nil, err
	}
	return json.Marshal(r)
}

// Sync 同步一个 IdP 的组织目录（第 9.4 节）。
func (s *Syncer) Sync(ctx context.Context, idpID uuid.UUID) (*platform.SyncReport, error) {
	started := s.now()
	cred, err := s.Creds.Credentials(ctx, idpID)
	if err != nil {
		return nil, fmt.Errorf("读取身份提供方 %s: %w", idpID, err)
	}
	if !cred.Sync.Enabled {
		return nil, fmt.Errorf("身份提供方 %s 未启用组织同步", idpID)
	}
	var src platform.DirectorySource
	for _, x := range s.Sources {
		if x.Provider() == cred.Sync.Provider {
			src = x
		}
	}
	if src == nil {
		return nil, fmt.Errorf("没有组织同步提供方 %q 的适配器", cred.Sync.Provider)
	}
	dir, err := src.Fetch(ctx, cred)
	if err != nil {
		return nil, fmt.Errorf("读取外部目录（%s）: %w", cred.Sync.Provider, err)
	}
	if cred.Sync.ManagerFrom == platform.ManagerFromDeptLeader {
		deriveManagers(dir)
	}
	r, err := Reconcile(ctx, s.Writer, idpID, cred.Sync.Provider, dir)
	if err != nil {
		return nil, err
	}
	dep := s.Departures
	if d, ok := s.Writer.(Departures); ok && dep == nil {
		dep = d // PlatformStore 同时实现 Writer 与 Departures
	}
	if len(r.Departed) > 0 && dep != nil {
		out, err := dep.Departed(ctx, idpID, r.Departed, cred.Sync.HandoverTo)
		if err != nil {
			r.Errors = append(r.Errors, fmt.Sprintf("处理离职人员的交接失败: %v", err))
		} else {
			r.Departed = out
		}
	}
	r.StartedAt, r.FinishedAt = started, s.now()
	return r, nil
}

// deriveManagers 为外部未给出直属上级的人员取主部门负责人；本人即负责人（或部门无负责人）时沿上级部门向上找
// （managerFrom = deptLeader，ADR-070）。
func deriveManagers(dir *platform.Directory) {
	depts := map[string]*platform.DirectoryDepartment{}
	for i := range dir.Departments {
		depts[dir.Departments[i].Code] = &dir.Departments[i]
	}
	for i := range dir.Users {
		u := &dir.Users[i]
		if u.ManagerSub != "" || len(u.Departments) == 0 {
			continue
		}
		code := u.Departments[0].Code
		for _, m := range u.Departments {
			if m.Primary {
				code = m.Code
			}
		}
		for n := 0; n < 100; n++ { // 上级关系成环时防止死循环
			d := depts[code]
			if d == nil {
				break
			}
			if d.LeaderSub != "" && d.LeaderSub != u.Subject {
				u.ManagerSub = d.LeaderSub
				break
			}
			code = d.ParentCode
		}
	}
}
