package platform

import (
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/store"
)

// 工作区整理的平台侧（第 21.11.9 节，ADR-359～362）：bash 草稿区与环境变量、present_files、产物分类与来源角色、
// 草稿区 / 归档区到期清理、存量迁移。纯文件系统部分见 agent_workspace_area.go。

//go:embed agent_workspace_area.sql
var agentAreaSQLText string

var agentAreaSQL = parseNamedSQL(agentAreaSQLText)

func agentAreaQ(name string) string { return namedQ(agentAreaSQL, "agent_workspace_area.sql", name) }

const (
	// AgentToolPresentFiles 是把文件交给员工的文件元工具（ADR-361）。
	AgentToolPresentFiles = "present_files"
	// TaskEventFilesPresented 在 present_files 成功后写入（负载：files 数组与 note），对话里立即出现文件卡片。
	TaskEventFilesPresented = "files_presented"

	agentFileAuditPresent = "platform.assistant.file.present"
	agentPresentMaxFiles  = 10

	// agentAreaSweepEvery 是草稿区 / 归档区到期清理的最短间隔（遍历目录有成本，每小时最多一轮）。
	agentAreaSweepEvery = time.Hour
	// agentLegacyTaskCap 是升级整理时每个员工最多处理的历史任务数。
	agentLegacyTaskCap = 500
)

const agentPresentFilesSchema = `{"type":"object","properties":{` +
	`"paths":{"type":"array","minItems":1,"maxItems":10,"items":{"type":"string","minLength":1,"maxLength":1024},` +
	`"description":"要交给员工的文件：bash 当前目录（草稿区）里的相对路径、/mnt/workspace/… 绝对路径或相对工作区的路径"},` +
	`"note":{"type":"string","maxLength":500,"description":"可选：一句话说明这些文件是什么"}},` +
	`"required":["paths"],"additionalProperties":false}`

func agentPresentFilesDef() AgentToolDef {
	return AgentToolDef{Name: AgentToolPresentFiles, Title: "交给员工",
		Description: "把做好的文件交给员工：草稿区（bash 当前目录 $WORK）里的文件会被移动到 outputs/（同名自动改名为「名称 (1)」，不覆盖），" +
			"已在 outputs/ 或员工目录里的文件原地登记。员工会在对话里看到文件卡片，可预览、下载。返回最终路径，之后请修改 outputs/ 里的那份。",
		InputSchema: json.RawMessage(agentPresentFilesSchema)}
}

// AgentShellEnv 返回 Agent bash 的工作目录（对话草稿区）与注入的环境变量 WORK / OUTPUTS / UPLOADS（ADR-359）；
// 首次使用时在工作区内创建草稿区、outputs/ 与 uploads/。工作区不可用或创建失败时返回空（沿用沙箱默认 /mnt/workspace）。
func (s *Service) AgentShellEnv(ctx context.Context, task *Task) (string, []string) {
	if task == nil || task.UserID == uuid.Nil {
		return "", nil
	}
	ws, ok, err := s.assistantWorkspaceFor(ctx, task.UserID, true)
	if err != nil || !ok {
		return "", nil
	}
	rel := agentScratchRel(agentScratchKey(task))
	for _, d := range []string{rel, agentOutputsDir, agentUploadsDir} {
		if err := ensureWorkspaceSubdirs(ws, d); err != nil {
			if s.d.Logger != nil {
				s.d.Logger.WarnContext(ctx, "创建助理草稿区失败，命令在工作区根目录执行", "task", task.ID, "dir", d, "err", err)
			}
			return "", nil
		}
	}
	wd := agentDisplayPath(rel)
	return wd, []string{"WORK=" + wd, "OUTPUTS=" + agentDisplayPath(agentOutputsDir), "UPLOADS=" + agentDisplayPath(agentUploadsDir)}
}

// agentScratchKey 是任务所属的草稿区：按对话；没有对话的任务按任务 ID。
func agentScratchKey(task *Task) uuid.UUID {
	if task.ConversationID != uuid.Nil {
		return task.ConversationID
	}
	return task.ID
}

// removeConversationScratch 删除对话的草稿区（对话删除后；尽力而为，残留由到期清理兜底）。
func (s *Service) removeConversationScratch(ctx context.Context, userID, convID uuid.UUID) {
	ws, ok, err := s.assistantWorkspaceFor(ctx, userID, true)
	if err != nil || !ok {
		return
	}
	root, err := openWorkspaceRoot(ws)
	if err != nil {
		return
	}
	defer root.Close()
	if err := root.RemoveAll(agentScratchRel(convID)); err != nil && s.d.Logger != nil {
		s.d.Logger.WarnContext(ctx, "删除对话草稿区失败（到期清理会再试）", "conversation", convID, "err", err)
	}
}

// ---- present_files ----

// resolvePresentPath 解析 present_files 的一个路径：绝对路径按工作区；相对路径先看工作区根，不存在再看本对话草稿区
// （bash 当前目录就是草稿区，模型常写相对路径）。
func resolvePresentPath(ws string, task *Task, p string) (string, error) {
	rel, err := agentWorkspaceRel(p)
	if err != nil {
		return "", err
	}
	if rel == "." {
		return "", agentFileErrf("not_file", "请给出文件路径")
	}
	if strings.HasPrefix(strings.TrimSpace(p), agentSandboxWorkspace) {
		return rel, nil
	}
	if _, err := os.Lstat(filepath.Join(ws, filepath.FromSlash(rel))); err == nil {
		return rel, nil
	}
	alt := agentScratchRel(agentScratchKey(task)) + "/" + rel
	if _, err := os.Lstat(filepath.Join(ws, filepath.FromSlash(alt))); err == nil {
		return alt, nil
	}
	return rel, nil
}

func (s *Service) runAgentPresentFiles(ctx context.Context, task *Task, call agentToolCall, ws string, extra map[string]any) agentFileOutcome {
	var in struct {
		Paths []string `json:"paths"`
		Note  string   `json:"note"`
	}
	if err := json.Unmarshal(call.Input, &in); err != nil || len(in.Paths) == 0 {
		return agentFileErrOutcome(agentFileErrf("invalid_input", "参数不合法：paths 至少给出一个文件"), extra)
	}
	if len(in.Paths) > agentPresentMaxFiles {
		return agentFileErrOutcome(agentFileErrf("invalid_input", "一次最多交 %d 个文件", agentPresentMaxFiles), extra)
	}
	info := map[string]any{"op": "present"}
	extra["file"] = info
	type failed struct {
		Path    string `json:"path"`
		Message string `json:"message"`
	}
	var done []agentPresented
	var errs []failed
	seen := map[string]bool{}
	for _, p := range in.Paths {
		rel, err := resolvePresentPath(ws, task, p)
		if err == nil {
			var pr agentPresented
			pr, err = presentWorkspaceFile(ctx, ws, rel)
			if err == nil {
				if seen[pr.Path] {
					continue
				}
				seen[pr.Path] = true
				done = append(done, pr)
				continue
			}
		}
		msg := "提交失败"
		var fe *agentFileError
		if errors.As(err, &fe) {
			msg = fe.Msg
		}
		errs = append(errs, failed{Path: p, Message: msg})
	}
	files := make([]map[string]any, 0, len(done))
	shown := make([]map[string]any, 0, len(done))
	for i := range done {
		pr := done[i]
		s.recordPresented(ctx, task, ws, pr.Path)
		_, _ = s.captureFileVersion(ctx, task.UserID, ws, pr.Path, FileVersionTask, &task.ID) // 交付物留版本（ADR-349）
		files = append(files, map[string]any{"path": pr.Path, "name": pr.Name, "bytes": pr.Bytes, "mime": workspaceMime(pr.Name)})
		m := map[string]any{"path": agentDisplayPath(pr.Path), "name": pr.Name, "bytes": pr.Bytes}
		if pr.Moved {
			m["moved"] = true
			m["from"] = agentDisplayPath(pr.From)
		}
		shown = append(shown, m)
	}
	if len(done) > 0 {
		names := make([]string, 0, len(done))
		for _, pr := range done {
			names = append(names, pr.Name)
		}
		info["files"] = files
		info["name"] = strings.Join(names, "、")
		ev := map[string]any{"files": files}
		if note := strings.TrimSpace(in.Note); note != "" {
			ev["note"] = truncateAgentRunes(note, 500)
		}
		s.agentEmitEvent(ctx, task.ID, TaskEventFilesPresented, ev)
		paths := make([]string, 0, len(done))
		for _, pr := range done {
			paths = append(paths, pr.Path)
		}
		s.agentFileAudit(ctx, task, agentFileAuditPresent, map[string]any{"paths": paths}, map[string]any{"count": len(done)})
	}
	body := map[string]any{"presented": shown}
	if len(errs) > 0 {
		body["errors"] = errs
	}
	if len(done) > 0 {
		body["note"] = "员工已在对话里看到这些文件；之后如需修改，请改 outputs/ 里的那份"
	}
	if len(done) == 0 {
		raw := agentJSONNoEscape(map[string]any{"error": map[string]any{"code": "present_failed", "message": "没有文件提交成功"}, "errors": errs})
		extra["error"] = true
		return agentFileOutcome{Raw: raw, IsError: true, Extra: extra}
	}
	return agentFileOutcome{Raw: agentJSONNoEscape(body), Extra: extra}
}

// recordPresented 登记一个已提交的交付物（来源角色 deliverable、presented=true）。
func (s *Service) recordPresented(ctx context.Context, task *Task, ws, rel string) {
	fi, err := os.Lstat(filepath.Join(ws, filepath.FromSlash(rel)))
	if err != nil {
		return
	}
	s.upsertFileOrigins(ctx, task, []fileOriginRow{{Path: rel, Role: FileRoleDeliverable, Presented: true, ModNano: fi.ModTime().UnixNano(), Bytes: fi.Size()}})
}

// ---- 来源角色 ----

type fileOriginRow struct {
	Path      string
	Role      string
	Presented bool
	Legacy    bool
	ModNano   int64
	Bytes     int64
}

func (s *Service) upsertFileOrigins(ctx context.Context, task *Task, rows []fileOriginRow) {
	if len(rows) == 0 {
		return
	}
	var conv *uuid.UUID
	if task.ConversationID != uuid.Nil {
		c := task.ConversationID
		conv = &c
	}
	err := s.platformWrite(context.WithoutCancel(ctx), func(ctx context.Context, tx pgx.Tx) error {
		for _, r := range rows {
			if _, err := tx.Exec(ctx, agentAreaQ("origin_upsert"), task.UserID, r.Path, r.Role, task.ID, conv, r.Presented, r.ModNano, r.Bytes, s.d.Now()); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil && s.d.Logger != nil {
		s.d.Logger.WarnContext(ctx, "登记文件来源失败", "task", task.ID, "err", err)
	}
}

// fileOriginIndex 是一个员工的文件来源记录（按路径）。
type fileOriginIndex map[string]fileOriginRow

// loadFileOrigins 读取员工的全部来源记录。
func loadFileOrigins(ctx context.Context, tx pgx.Tx, user uuid.UUID) (fileOriginIndex, error) {
	rows, err := tx.Query(ctx, agentAreaQ("origin_for_user"), user)
	if err != nil {
		return nil, fmt.Errorf("读取文件来源: %w", err)
	}
	idx := fileOriginIndex{}
	_, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (struct{}, error) {
		var o fileOriginRow
		var mod, size *int64
		if err := r.Scan(&o.Path, &o.Role, &o.Presented, &o.Legacy, &mod, &size); err != nil {
			return struct{}{}, err
		}
		if mod != nil {
			o.ModNano = *mod
		}
		if size != nil {
			o.Bytes = *size
		}
		idx[o.Path] = o
		return struct{}{}, nil
	})
	if err != nil {
		return nil, fmt.Errorf("读取文件来源: %w", err)
	}
	return idx, nil
}

// roleOf 返回工作区文件的来源角色：过程文件登记后又被改过（修改时间或大小变了）时视为员工的文件（不再隐藏）。
func (idx fileOriginIndex) roleOf(rel string, mod time.Time, size int64) (role string, legacy bool, ok bool) {
	o, found := idx[rel]
	if !found {
		return "", false, false
	}
	if o.Role == FileRoleProcess && (o.ModNano != mod.UnixNano() || o.Bytes != size) {
		return "", false, true
	}
	return o.Role, o.Legacy, true
}

// artifactRoles 解析 agent_task.artifacts 里各工作区路径的 role（旧数据没有 role）。
func artifactRoles(raw []byte) map[string]string {
	var arts []assistantTaskArtifact
	out := map[string]string{}
	if len(raw) == 0 || json.Unmarshal(raw, &arts) != nil {
		return out
	}
	for _, a := range arts {
		wp := a.WorkspacePath
		if wp == "" {
			wp = a.WorkspacePathCamel
		}
		if wp != "" && a.Role != "" {
			out[wp] = a.Role
		}
	}
	return out
}

// presentedPaths 是本任务经 present_files 提交过的路径。
func (s *Service) presentedPaths(ctx context.Context, taskID uuid.UUID) map[string]bool {
	out := map[string]bool{}
	_ = s.platformRead(ctx, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, agentAreaQ("origin_presented_for_task"), taskID)
		if err != nil {
			return err
		}
		ps, err := pgx.CollectRows(rows, pgx.RowTo[string])
		for _, p := range ps {
			out[p] = true
		}
		return err
	})
	return out
}

// classifyArtifacts 给产物分类并登记来源；presented 中不在扫描结果里的文件（例如提交前就已存在于 outputs/）补进产物。
func (s *Service) classifyArtifacts(ctx context.Context, task *Task, dir string, since time.Time, arts []TaskArtifact, presented map[string]bool) []TaskArtifact {
	have := map[string]bool{}
	for _, a := range arts {
		have[a.WorkspacePath] = true
	}
	for p := range presented {
		if have[p] || len(arts) >= maxAgentArtifacts {
			continue
		}
		if a, ok := taskArtifactFor(ctx, dir, p); ok {
			arts = append(arts, a)
		}
	}
	rows := make([]fileOriginRow, 0, len(arts))
	for i := range arts {
		a := &arts[i]
		a.Role = classifyTaskFile(a.WorkspacePath, workspaceChange(dir, a.WorkspacePath, since), presented[a.WorkspacePath])
		fi, err := os.Lstat(filepath.Join(dir, filepath.FromSlash(a.WorkspacePath)))
		if err != nil {
			continue
		}
		rows = append(rows, fileOriginRow{Path: a.WorkspacePath, Role: a.Role, Presented: presented[a.WorkspacePath], ModNano: fi.ModTime().UnixNano(), Bytes: fi.Size()})
	}
	s.upsertFileOrigins(ctx, task, rows)
	return arts
}

// taskArtifactFor 为一个工作区文件构造产物项。
func taskArtifactFor(ctx context.Context, dir, rel string) (TaskArtifact, bool) {
	f, data, err := readWorkspaceFile(ctx, dir, rel, maxAgentArtifactHashSize)
	if err != nil {
		return TaskArtifact{}, false
	}
	h := sha256.Sum256(data)
	return TaskArtifact{Kind: "file", Name: f.Name, Bytes: f.Bytes, SHA256: hex.EncodeToString(h[:]), WorkspacePath: f.Path, ModifiedAt: f.ModifiedAt}, true
}

// taskUsedFileTools 报告任务是否调用过会写工作区的文件工具。
func taskUsedFileTools(turns []TurnRecord) bool {
	for _, t := range turns {
		for _, c := range t.ToolCalls {
			switch c.CapabilityID {
			case AgentToolWriteFile, AgentToolEditFile, AgentToolPresentFiles:
				return true
			}
		}
	}
	return false
}

// ---- 到期清理与存量迁移 ----

// AgentAreaCleanupResult 是一轮草稿区 / 归档区清理与存量迁移的结果。
type AgentAreaCleanupResult struct {
	Scratch  int // 删除的草稿区目录数
	Runs     int // 删除的归档目录数
	Migrated int // 完成升级整理的工作区数
}

var lastAgentAreaSweep atomic.Int64

// maybeCleanupAgentAreas 在维护任务中调用：每小时最多一轮。
func (s *Service) maybeCleanupAgentAreas(ctx context.Context) (AgentAreaCleanupResult, error) {
	if time.Since(time.Unix(0, lastAgentAreaSweep.Load())) < agentAreaSweepEvery {
		return AgentAreaCleanupResult{}, nil
	}
	lastAgentAreaSweep.Store(time.Now().UnixNano())
	return s.cleanupAgentAreas(ctx)
}

// cleanupAgentAreas 遍历各员工工作区：一次性升级整理、删除闲置超期的草稿区与超期的归档目录。
func (s *Service) cleanupAgentAreas(ctx context.Context) (AgentAreaCleanupResult, error) {
	var res AgentAreaCleanupResult
	eng := s.runtimeEngine()
	if eng == nil {
		return res, nil
	}
	st := eng.Settings().Normalize()
	if !st.Enabled {
		return res, nil
	}
	imageMode := false
	di, hasDisk := eng.(RuntimeDiskImages)
	if hasDisk {
		mode, _ := di.DiskMode()
		imageMode = mode == "image"
	}
	ents, err := os.ReadDir(st.UsersDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return res, nil
		}
		return res, fmt.Errorf("读取用户目录: %w", err)
	}
	now := s.d.Now()
	var errs []error
	for _, e := range ents {
		uid, perr := uuid.Parse(e.Name())
		if perr != nil || !e.IsDir() {
			continue
		}
		if imageMode {
			if _, mounted := di.DiskUsage(uid.String()); !mounted {
				continue // 不为清理而挂载
			}
		}
		ws, avail, err := s.assistantWorkspaceDir(uid)
		if err != nil || !avail {
			continue
		}
		if _, err := os.Lstat(ws); err != nil {
			continue
		}
		migrated, err := s.migrateAgentWorkspace(ctx, uid, ws)
		if err != nil {
			errs = append(errs, err)
		} else if migrated {
			res.Migrated++
		}
		n, err := sweepAgentScratch(ctx, ws, now, st.ScratchRetention, func(ids []uuid.UUID) (map[uuid.UUID]time.Time, error) {
			return s.scratchLastActive(ctx, uid, ids)
		})
		res.Scratch += n
		if err != nil {
			errs = append(errs, err)
		}
		n, err = sweepAgentRuns(ctx, ws, now, st.RunRetention)
		res.Runs += n
		if err != nil {
			errs = append(errs, err)
		}
	}
	return res, errors.Join(errs...)
}

func (s *Service) scratchLastActive(ctx context.Context, user uuid.UUID, ids []uuid.UUID) (map[uuid.UUID]time.Time, error) {
	out := map[uuid.UUID]time.Time{}
	err := store.InTx(ctx, s.d.DB, store.TxOptions{Role: store.RolePlatformRW, ReadOnly: true}, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, agentAreaQ("scratch_last_active"), user, ids)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id uuid.UUID
			var at time.Time
			if err := rows.Scan(&id, &at); err != nil {
				return err
			}
			if cur, ok := out[id]; !ok || at.After(cur) {
				out[id] = at
			}
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("读取对话最后活动时间: %w", err)
	}
	return out, nil
}

// migrateAgentWorkspace 对一个工作区做一次性升级整理（ADR-362）：把旧版 outputs/ 里的命令日志与网页全文移到归档区，
// 并给历史任务产物补 role（日志项移出产物清单）；AI 新建、又不是报告类的历史文件登记为过程文件（legacy），
// "我的文件"默认收起并给一次性整理提示。不自动移动任何员工可见的历史文件。返回是否本次完成整理。
func (s *Service) migrateAgentWorkspace(ctx context.Context, user uuid.UUID, ws string) (bool, error) {
	var done, exists bool
	if err := s.platformRead(ctx, func(ctx context.Context, tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, agentAreaQ("user_exists"), user).Scan(&exists); err != nil {
			return err
		}
		return tx.QueryRow(ctx, agentAreaQ("state_migrated"), user).Scan(&done)
	}); err != nil {
		return false, fmt.Errorf("读取工作区整理状态: %w", err)
	}
	if done || !exists {
		return false, nil
	}
	moved, err := migrateLegacyOutputs(ctx, ws)
	if err != nil {
		return false, fmt.Errorf("整理旧版 outputs/: %w", err)
	}
	type legacyTask struct {
		ID        uuid.UUID
		Conv      *uuid.UUID
		CreatedAt time.Time
		Artifacts []byte
	}
	var tasks []legacyTask
	if err := s.platformRead(ctx, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, agentAreaQ("legacy_tasks"), user, agentLegacyTaskCap)
		if err != nil {
			return err
		}
		tasks, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (legacyTask, error) {
			var t legacyTask
			return t, r.Scan(&t.ID, &t.Conv, &t.CreatedAt, &t.Artifacts)
		})
		return err
	}); err != nil {
		return false, fmt.Errorf("读取历史任务产物: %w", err)
	}
	legacyProcess := 0
	return true, s.platformWrite(ctx, func(ctx context.Context, tx pgx.Tx) error {
		for _, t := range tasks {
			var arts []map[string]any
			if json.Unmarshal(t.Artifacts, &arts) != nil {
				continue
			}
			changed := false
			kept := make([]map[string]any, 0, len(arts))
			for _, a := range arts {
				wp, _ := a["workspace_path"].(string)
				if wp == "" {
					wp, _ = a["workspacePath"].(string)
				}
				if _, gone := moved[wp]; gone || (wp != "" && agentLegacyOutputRe.MatchString(path.Base(wp)) && strings.HasPrefix(wp, agentOutputsDir+"/")) {
					changed = true // 日志 / 网页全文：不再算任务产物
					continue
				}
				if r, _ := a["role"].(string); r == "" && wp != "" {
					if clean, cerr := cleanWorkspacePath(wp); cerr == nil {
						fi, serr := os.Lstat(filepath.Join(ws, filepath.FromSlash(clean)))
						change := "created"
						if serr == nil {
							change = workspaceChange(ws, clean, t.CreatedAt)
						}
						role := classifyTaskFile(clean, change, false)
						a["role"] = role
						changed = true
						if serr == nil && fi.Mode().IsRegular() && role == FileRoleProcess {
							if _, err := tx.Exec(ctx, agentAreaQ("origin_insert_legacy"), user, clean, role, t.ID, t.Conv,
								fi.ModTime().UnixNano(), fi.Size(), s.d.Now()); err != nil {
								return fmt.Errorf("登记历史过程文件: %w", err)
							}
							legacyProcess++
						}
					}
				}
				kept = append(kept, a)
			}
			if !changed {
				continue
			}
			raw, _ := json.Marshal(kept)
			if _, err := tx.Exec(ctx, agentAreaQ("set_task_artifacts"), t.ID, string(raw)); err != nil {
				return fmt.Errorf("更新历史任务产物: %w", err)
			}
		}
		if _, err := tx.Exec(ctx, agentAreaQ("state_mark"), user, s.d.Now()); err != nil {
			return fmt.Errorf("记录工作区整理状态: %w", err)
		}
		// 审计（ADR-362）：移动了哪些机器产物、收起了几个历史过程文件
		movedPaths := make([]string, 0, len(moved))
		for from := range moved {
			movedPaths = append(movedPaths, from)
		}
		args, _ := json.Marshal(map[string]any{"userId": user, "moved": movedPaths})
		sum, _ := json.Marshal(map[string]any{"moved": len(moved), "legacyProcess": legacyProcess, "to": agentLegacyRunsRel})
		sys := contract.SystemUserID
		ch := string(contract.ChannelWorkflow)
		if _, err := store.AppendAudit(ctx, tx, store.PlatformAuditChain(), store.AuditEntry{
			ID: s.d.NewID(), At: s.d.Now(), UserID: &sys, Channel: &ch, CapabilityID: "platform.assistant.file.migrate", Outcome: auditOK,
			Args: args, ResultSummary: sum,
		}); err != nil {
			return fmt.Errorf("写工作区整理审计: %w", err)
		}
		return nil
	})
}
