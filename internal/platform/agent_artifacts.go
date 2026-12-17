package platform

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// 任务产物登记（第 20.3.12 节、ADR-202）。
//
// 任务进入 done 时，若任务在沙箱中执行过命令（绑定了会话运行时），平台扫描该用户工作区中在任务执行期间新增或修改的文件
// （跳过隐藏目录与文件，最多 maxAgentArtifacts 个），写入 agent_task.artifacts，每项：
//
//	{"kind":"file","name":"月报.xlsx","bytes":4096,"sha256":"…","workspace_path":"报告/月报.xlsx","modifiedAt":"…"}
//
// 读取方：platform.assistant.file.list（taskId 过滤时列出该任务产物，source=workspace）、对话文件卡片
// （任务 done 时写 artifacts_registered 事件，负载同上数组）。下载走 platform.assistant.file.get（仅本人）。

const (
	maxAgentArtifacts        = 50
	maxAgentArtifactHashSize = 32 << 20 // 超过 32MB 的文件不计算 sha256（留空）

	// TaskEventArtifactsRegistered 在任务 done 并登记产物后写入（负载：artifacts 数组）。
	TaskEventArtifactsRegistered = "artifacts_registered"
)

// TaskArtifact 是 agent_task.artifacts 的一项。
type TaskArtifact struct {
	Kind          string    `json:"kind"`
	Name          string    `json:"name"`
	Bytes         int64     `json:"bytes"`
	SHA256        string    `json:"sha256,omitempty"`
	WorkspacePath string    `json:"workspace_path"`
	ModifiedAt    time.Time `json:"modifiedAt"`
	// Role 是来源角色（ADR-362）：deliverable | edited | process；旧数据没有。
	Role string `json:"role,omitempty"`
}

// collectWorkspaceArtifacts 列出工作区中 since 之后修改的普通文件（不含隐藏文件/目录）。
func collectWorkspaceArtifacts(ctx context.Context, dir string, since time.Time) ([]TaskArtifact, error) {
	files, _, err := listWorkspaceFiles(ctx, dir, maxAgentArtifacts, func(f workspaceFile) bool {
		return !f.ModifiedAt.Before(since.Truncate(time.Second))
	})
	if err != nil {
		return nil, err
	}
	out := make([]TaskArtifact, 0, len(files))
	for _, f := range files {
		a := TaskArtifact{Kind: "file", Name: f.Name, Bytes: f.Bytes, WorkspacePath: f.Path, ModifiedAt: f.ModifiedAt}
		if f.Bytes <= maxAgentArtifactHashSize {
			if _, data, rerr := readWorkspaceFile(ctx, dir, f.Path, maxAgentArtifactHashSize); rerr == nil {
				h := sha256.Sum256(data)
				a.SHA256 = hex.EncodeToString(h[:])
			}
		}
		out = append(out, a)
	}
	return out, nil
}

// registerAgentArtifacts 在任务 done 后登记产物（尽力而为：失败只记日志，不影响任务结果）。
// 产物分类（ADR-362）：每项带 role（deliverable / edited / process），并按路径登记来源，"我的文件"与对话卡片据此隐藏过程文件。
// 任务绑定过沙箱、调用过写文件工具或 present_files 时才扫描。
func (s *Service) registerAgentArtifacts(ctx context.Context, taskID uuid.UUID) {
	ctx = context.WithoutCancel(ctx)
	task, err := s.GetTask(ctx, taskID)
	if err != nil || task.State != TaskDone {
		return
	}
	turns, _ := s.ListTurns(ctx, taskID)
	presented := s.presentedPaths(ctx, taskID)
	if task.UserRuntimeID == nil && len(presented) == 0 && !taskUsedFileTools(turns) {
		return
	}
	dir, ok, err := s.assistantWorkspaceDir(task.UserID)
	if err != nil || !ok {
		return
	}
	since := task.CreatedAt
	if len(turns) > 0 {
		since = turns[0].StartedAt
	}
	arts, err := collectWorkspaceArtifacts(ctx, dir, since)
	if err != nil {
		if s.d.Logger != nil {
			s.d.Logger.Warn("登记任务产物失败", "taskId", taskID.String(), "error", err)
		}
		return
	}
	arts = s.classifyArtifacts(ctx, task, dir, since, arts, presented)
	if len(arts) == 0 {
		return
	}
	raw, _ := json.Marshal(arts)
	if err := s.platformWrite(ctx, func(ctx context.Context, tx pgx.Tx) error {
		_, e := tx.Exec(ctx, agentEffectsSQL["set_artifacts"], taskID, string(raw))
		return e
	}); err != nil {
		if s.d.Logger != nil {
			s.d.Logger.Warn("写入任务产物失败", "taskId", taskID.String(), "error", err)
		}
		return
	}
	s.agentEmitEvent(ctx, taskID, TaskEventArtifactsRegistered, map[string]any{"artifacts": arts})
	s.captureArtifactVersions(ctx, task.UserID, dir, taskID, arts) // 报告类产物留版本（ADR-349）
}
