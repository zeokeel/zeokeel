package platform

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgerrcode"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/store"
)

type jobOut struct {
	ID          uuid.UUID       `json:"id"`
	Queue       string          `json:"queue"`
	Kind        string          `json:"kind"`
	App         *string         `json:"app"`
	Status      string          `json:"status"`
	Attempts    int             `json:"attempts"`
	MaxAttempts int             `json:"maxAttempts"`
	Progress    json.RawMessage `json:"progress"`
	Result      json.RawMessage `json:"result"`
	LastError   *string         `json:"lastError"`
	CreatedBy   *uuid.UUID      `json:"createdBy"`
	CreatedAt   time.Time       `json:"createdAt"`
	RunAt       time.Time       `json:"runAt"`
	FinishedAt  *time.Time      `json:"finishedAt"`
}

const jobStatusEnum = `{"type":"string","enum":["queued","running","succeeded","failed","cancelled"]}`

const jobProps = `"id":{"type":"string","format":"uuid"},"queue":{"type":"string"},"kind":{"type":"string"},"app":{"type":["string","null"]},` +
	`"status":` + jobStatusEnum + `,"attempts":{"type":"integer"},"maxAttempts":{"type":"integer"},"progress":{},"result":{},` +
	`"lastError":{"type":["string","null"]},"createdBy":{"type":["string","null"],"format":"uuid"},"createdAt":` + dateTime + `,` +
	`"runAt":` + dateTime + `,"finishedAt":` + nullDateStr

var jobOutSchema = outSchema(jobProps, "id", "queue", "kind", "status", "createdAt")

func (s *Service) jobSpecs() []contract.CapabilitySpec {
	idIn := prop("id", uuidType)
	list := querySpec("platform.job.list", "任务列表",
		"列出后台任务（导出、导入、批量操作、应用创建等）的状态与进度，新的在前。普通用户只看到本人提交的任务；平台管理员看到全部，可按创建人过滤。",
		prop("status", jobStatusEnum)+","+prop("app", `{"type":"string","maxLength":24}`)+","+prop("kind", `{"type":"string","maxLength":100}`)+","+
			prop("createdBy", uuidType)+","+prop("excludeMaintenance", `{"type":"boolean","description":"排除系统定时维护任务（system 账户提交到 maintenance 队列的任务）"}`)+","+prop("limit", `{"type":"integer","minimum":1,"maximum":200,"default":50}`)+","+prop("cursor", `{"type":"string","maxLength":200}`),
		outSchema(`"items":{"type":"array","items":`+jobOutSchema+`},"nextCursor":{"type":"string"}`, "items"), s.jobList,
		ex("我的任务", `{}`, ""), ex("失败的任务", `{"status":"failed","limit":20}`, ""))
	get := querySpec("platform.job.get", "任务详情", "读取后台任务的状态、进度、结果（例如导出文件）与最近的错误。只能读取本人提交的任务（平台管理员不限）。",
		idIn, jobOutSchema, s.jobGet, ex("查看导出进度", `{"id":"`+exJobID+`"}`, ""))
	get.Input = json.RawMessage(objSchema(idIn, "id"))
	stOut := outSchema(`"id":{"type":"string","format":"uuid"},"status":`+jobStatusEnum, "id", "status")
	cancel := mutationSpec("platform.job.cancel", "取消任务",
		"取消排队中或执行中的任务；执行中的任务在下一个检查点停止，已按批次提交的效果不回滚。",
		contract.RiskMedium, true, idIn, stOut, []string{"id"}, s.jobCancel,
		ex("取消排队中的导入", `{"id":"`+exJobQueued+`"}`, `{"id":"`+exJobQueued+`","status":"cancelled"}`))
	cancel.Scopes = []string{"platform:write"} // 本人任务属于自助类（第 8.2 节）
	retry := mutationSpec("platform.job.retry", "重试任务", "把失败或已取消的任务重新排队（尝试次数清零）。",
		contract.RiskMedium, true, idIn, stOut, []string{"id"}, s.jobRetry,
		ex("重试失败的导出", `{"id":"`+exJobFailed+`"}`, `{"id":"`+exJobFailed+`","status":"queued"}`))
	retry.Scopes = []string{"platform:write"}
	return []contract.CapabilitySpec{list, get, cancel, retry}
}

const jobCols = `id, queue, kind, app_key, status, attempts, max_attempts, progress, result, last_error, created_by, created_at, run_at, finished_at`

func scanJob(row pgx.Row) (*jobOut, error) {
	var j jobOut
	var progress, res []byte
	if err := row.Scan(&j.ID, &j.Queue, &j.Kind, &j.App, &j.Status, &j.Attempts, &j.MaxAttempts, &progress, &res, &j.LastError,
		&j.CreatedBy, &j.CreatedAt, &j.RunAt, &j.FinishedAt); err != nil {
		return nil, err
	}
	j.Progress, j.Result = rawOrNull(progress), rawOrNull(res)
	return &j, nil
}

// isPlatformAdmin 报告调用者是否为平台管理员（任务所有权的例外，第 8.11 节）。
func (s *Service) isPlatformAdmin(ctx context.Context, userID uuid.UUID) (bool, error) {
	sub, err := s.Subject(ctx, userID)
	if err != nil {
		return false, err
	}
	return slices.Contains(sub.PlatformRoles, RolePlatformAdmin), nil
}

func (s *Service) jobList(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		Status    string     `json:"status"`
		App       string     `json:"app"`
		Kind      string     `json:"kind"`
		CreatedBy *uuid.UUID `json:"createdBy"`
		// ExcludeMaintenance 排除 system 账户提交到 maintenance 队列的定时维护任务（system.task 每分钟一条）。
		ExcludeMaintenance bool   `json:"excludeMaintenance"`
		Limit              int    `json:"limit"`
		Cursor             string `json:"cursor"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	if in.Limit <= 0 {
		in.Limit = 50
	}
	admin, err := s.isPlatformAdmin(ctx, c.Principal.UserID)
	if err != nil {
		return nil, err
	}
	if !admin {
		me := c.Principal.UserID
		in.CreatedBy = &me
	}
	var curAt *time.Time
	var curID *uuid.UUID
	if in.Cursor != "" {
		t, id, err := decodeTimeCursor(in.Cursor)
		if err != nil {
			return nil, contract.Errorf(contract.CodeInvalidInput, "cursor 无效")
		}
		curAt, curID = &t, &id
	}
	var items []*jobOut
	err = s.read(ctx, c, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT `+jobCols+` FROM platform.job
WHERE ($1::uuid IS NULL OR created_by = $1) AND ($2 = '' OR status = $2) AND ($3 = '' OR app_key = $3) AND ($4 = '' OR kind = $4)
  AND ($5::timestamptz IS NULL OR (created_at, id) < ($5, $6::uuid))
  AND NOT ($8 AND queue = 'maintenance' AND created_by IS NOT DISTINCT FROM $9::uuid)
ORDER BY created_at DESC, id DESC LIMIT $7`, in.CreatedBy, in.Status, in.App, in.Kind, curAt, curID, in.Limit+1, in.ExcludeMaintenance, contract.SystemUserID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			j, err := scanJob(rows)
			if err != nil {
				return err
			}
			items = append(items, j)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	out := map[string]any{}
	if len(items) > in.Limit {
		items = items[:in.Limit]
		last := items[len(items)-1]
		out["nextCursor"] = encodeTimeCursor(last.CreatedAt, last.ID)
	}
	if items == nil {
		items = []*jobOut{}
	}
	out["items"] = items
	return result(out), nil
}

// loadOwnJob 读取（并可锁定）调用者有权访问的任务：created_by = 调用者，或平台管理员；否则 not_found（不泄露存在性）。
func (s *Service) loadOwnJob(ctx context.Context, tx pgx.Tx, c *contract.Call, id uuid.UUID, lock bool, admin bool) (*jobOut, error) {
	q := `SELECT ` + jobCols + ` FROM platform.job WHERE id = $1`
	if lock {
		q += ` FOR UPDATE`
	}
	j, err := scanJob(tx.QueryRow(ctx, q, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, notFound("任务")
	}
	if err != nil {
		return nil, err
	}
	if !admin && (j.CreatedBy == nil || *j.CreatedBy != c.Principal.UserID) {
		return nil, notFound("任务")
	}
	return j, nil
}

func (s *Service) jobGet(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	id, err := decodeID(c)
	if err != nil {
		return nil, err
	}
	admin, err := s.isPlatformAdmin(ctx, c.Principal.UserID)
	if err != nil {
		return nil, err
	}
	var j *jobOut
	err = s.read(ctx, c, func(ctx context.Context, tx pgx.Tx) error {
		j, err = s.loadOwnJob(ctx, tx, c, id, false, admin)
		return err
	})
	if err != nil {
		return nil, err
	}
	return result(j), nil
}

// jobTransition 把任务从 from 中的状态改为 to（第 11.1.3 节）。
func (s *Service) jobTransition(ctx context.Context, c *contract.Call, from []string, apply func(ctx context.Context, tx pgx.Tx, j *jobOut) error, to string) (*contract.Result, error) {
	id, err := decodeID(c)
	if err != nil {
		return nil, err
	}
	admin, err := s.isPlatformAdmin(ctx, c.Principal.UserID)
	if err != nil {
		return nil, err
	}
	return s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		j, err := s.loadOwnJob(ctx, tx, c, id, true, admin)
		if err != nil {
			return nil, err
		}
		if !slices.Contains(from, j.Status) {
			return nil, contract.Errorf(contract.CodeConflict, "任务当前状态为 %s，不能执行该操作", j.Status)
		}
		if err := apply(ctx, tx, j); err != nil {
			return nil, err
		}
		return &outcome{Value: map[string]any{"id": id, "status": to}}, nil
	})
}

func (s *Service) jobCancel(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	// queued 与 running 都直接置为 cancelled；running 的处理器续约（WHERE status = 'running'）影响 0 行后停止。
	return s.jobTransition(ctx, c, []string{"queued", "running"}, func(ctx context.Context, tx pgx.Tx, j *jobOut) error {
		_, err := tx.Exec(ctx, `UPDATE platform.job SET status = 'cancelled', finished_at = $2, locked_by = NULL, locked_until = NULL WHERE id = $1`, j.ID, s.d.Now())
		return err
	}, "cancelled")
}

func (s *Service) jobRetry(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	return s.jobTransition(ctx, c, []string{"failed", "cancelled"}, func(ctx context.Context, tx pgx.Tx, j *jobOut) error {
		_, err := tx.Exec(ctx, `UPDATE platform.job SET status = 'queued', attempts = 0, run_at = $2, finished_at = NULL,
       locked_by = NULL, locked_until = NULL WHERE id = $1`, j.ID, s.d.Now())
		var pe *pgconn.PgError
		if errors.As(err, &pe) && pe.Code == pgerrcode.UniqueViolation {
			return contract.Errorf(contract.CodeConflict, "相同的任务已在排队或执行中")
		}
		if err != nil {
			return err
		}
		return store.Notify(ctx, tx, store.ChannelJobs, j.Queue)
	}, "queued")
}
