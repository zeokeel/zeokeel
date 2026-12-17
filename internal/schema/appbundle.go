package schema

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/schema/bundle"
	"github.com/zeokeel/zeokeel/internal/store"
)

// 应用导出任务（platform.app.export，第 10.13 节）：生成 v1 导出包（bundle 包），导入见 bundle.Bundle.Source + EnqueueProvision。
const (
	ExportJobKind  = "app.export"
	ExportJobQueue = "maintenance"
)

// ExportPayload 是 app.export 任务的参数。
type ExportPayload struct {
	App       string    `json:"app"`
	Name      string    `json:"name"`
	CreatedBy uuid.UUID `json:"createdBy"`
}

// EnqueueExport 在 tx（zeokeel_platform_rw）中入队应用导出任务；同一应用同时只有一个未结束的导出任务。
func EnqueueExport(ctx context.Context, tx pgx.Tx, appID uuid.UUID, key, name string, createdBy uuid.UUID) (uuid.UUID, error) {
	payload, err := json.Marshal(ExportPayload{App: key, Name: name, CreatedBy: createdBy})
	if err != nil {
		return uuid.Nil, err
	}
	id := uuid.Must(uuid.NewV7())
	var got uuid.UUID
	err = tx.QueryRow(ctx, `INSERT INTO platform.job (id, queue, kind, app_key, payload, run_at, status, unique_key, created_by, created_at)
VALUES ($1, $2, $3, $4, $5, now(), 'queued', $6, $7, now())
ON CONFLICT (unique_key) WHERE unique_key IS NOT NULL AND status IN ('queued', 'running') DO UPDATE SET unique_key = EXCLUDED.unique_key
RETURNING id`, id, ExportJobQueue, ExportJobKind, key, payload, ExportJobKind+":"+appID.String(), createdBy).Scan(&got)
	if err != nil {
		return uuid.Nil, fmt.Errorf("入队应用导出任务: %w", err)
	}
	if err := store.Notify(ctx, tx, store.ChannelJobs, ExportJobQueue); err != nil {
		return uuid.Nil, err
	}
	return got, nil
}

// ExportBundle 以应用当前发布版本的 DSL（保存时的原始文本）生成导出包；尚未发布时 not_found。
func (s *Service) ExportBundle(ctx context.Context, key, name string) (*bundle.Bundle, error) {
	v, err := s.GetDSL(ctx, key, 0)
	if err != nil {
		return nil, err
	}
	no := 0
	if v.VersionNo != nil {
		no = *v.VersionNo
	}
	return bundle.New(key, name, s.d.APIGroup, no, v.Source, s.d.Now()), nil
}
