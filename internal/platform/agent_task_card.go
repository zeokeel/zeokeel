package platform

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// 任务卡的附加信息（ADR-481）：本任务的操作授权（GrantToken，ADR-476）与后台命令（shell_exec，ADR-473）。
// 只在本人读取任务详情时返回；管理员的元数据视图不含这两项。

// agentTaskGrantOut 是任务的操作授权状态：active=未撤销且未过期。
type agentTaskGrantOut struct {
	Active    bool       `json:"active"`
	ExpiresAt time.Time  `json:"expiresAt"`
	RevokedAt *time.Time `json:"revokedAt,omitempty"`
}

// agentShellJobOut 是任务卡上的一个后台命令。command 截断到 200 字。
type agentShellJobOut struct {
	ExecID      uuid.UUID  `json:"execId"`
	Command     string     `json:"command"`
	Description string     `json:"description,omitempty"`
	Wait        bool       `json:"wait"`
	Status      string     `json:"status"`
	StartedAt   time.Time  `json:"startedAt"`
	DeadlineAt  time.Time  `json:"deadlineAt"`
	EndedAt     *time.Time `json:"endedAt,omitempty"`
}

const maxAgentShellJobCommandLen = 200

// agentTaskCardInfo 读取任务的授权状态（没有令牌时为 nil）与后台命令。
func (s *Service) agentTaskCardInfo(ctx context.Context, taskID uuid.UUID) (*agentTaskGrantOut, []agentShellJobOut, error) {
	var grant *agentTaskGrantOut
	var jobs []agentShellJobOut
	now := s.d.Now()
	err := s.platformRead(ctx, func(ctx context.Context, tx pgx.Tx) error {
		var (
			jti     uuid.UUID
			owner   uuid.UUID
			caps    []byte
			issued  time.Time
			expires time.Time
			revoked *time.Time
		)
		switch err := tx.QueryRow(ctx, agentGrantQ("grant_for_task"), taskID).Scan(&jti, &owner, &caps, &issued, &expires, &revoked); {
		case err == nil:
			grant = &agentTaskGrantOut{Active: revoked == nil && now.Before(expires), ExpiresAt: expires, RevokedAt: revoked}
		case !errors.Is(err, pgx.ErrNoRows):
			return fmt.Errorf("读取任务授权: %w", err)
		}
		rows, err := tx.Query(ctx, taskToolsQ("shell_job_task_list"), taskID)
		if err != nil {
			return fmt.Errorf("读取后台命令: %w", err)
		}
		defer rows.Close()
		for rows.Next() {
			var j agentShellJobOut
			if err := rows.Scan(&j.ExecID, &j.Command, &j.Description, &j.Wait, &j.Status, &j.StartedAt, &j.DeadlineAt, &j.EndedAt); err != nil {
				return fmt.Errorf("读取后台命令: %w", err)
			}
			j.Command = truncateAgentRunes(j.Command, maxAgentShellJobCommandLen)
			jobs = append(jobs, j)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, nil, err
	}
	return grant, jobs, nil
}
