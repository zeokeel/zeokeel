package platform

import (
	"context"
	"encoding/json"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// instanceAliveWindow：last_seen 每 10 秒更新，超过 30 秒视为离线。
const instanceAliveWindow = 30 * time.Second

// instanceStaleAfter：超过 10 分钟未上报的实例视为已退出（被强制终止，未能删除自己的行），
// 不再列入运行状态；其行由 10 分钟一次的清理任务删除（第 11.6 节）。
const instanceStaleAfter = 10 * time.Minute

type instanceOut struct {
	ID        uuid.UUID       `json:"id"`
	Hostname  string          `json:"hostname"`
	Version   string          `json:"version"`
	Roles     []string        `json:"roles"`
	StartedAt time.Time       `json:"startedAt"`
	LastSeen  time.Time       `json:"lastSeen"`
	Alive     bool            `json:"alive"`
	Loaded    json.RawMessage `json:"loaded"`
}

type queueStats struct {
	Queue     string `json:"queue"`
	Queued    int    `json:"queued"`
	Running   int    `json:"running"`
	Failed24h int    `json:"failed24h"`
}

func (s *Service) systemSpecs() []contract.CapabilitySpec {
	st := querySpec("platform.system.status", "运行状态",
		"查看平台运行状态：版本、各实例（主机、版本、角色、心跳、已加载的应用快照）、数据库版本与平台库结构版本、各队列的任务积压与近 24 小时失败数、应用数量、AI 构建助手的开关与今日 token 用量，以及助理任务、用量与计费、运行环境三项健康概况。",
		"", outSchema(`"version":{"type":"string"},"checkedAt":`+dateTime+`,`+
			`"instances":{"type":"array","items":{"type":"object","properties":{"id":{"type":"string","format":"uuid"},"hostname":{"type":"string"},"version":{"type":"string"},`+
			`"roles":{"type":"array","items":{"type":"string"}},"startedAt":`+dateTime+`,"lastSeen":`+dateTime+`,"alive":{"type":"boolean"},"loaded":{"type":"object"}},"required":["id","hostname","alive"]}},`+
			`"database":{"type":"object","properties":{"serverVersion":{"type":"string"},"schemaVersion":{"type":"integer"}},"required":["serverVersion","schemaVersion"]},`+
			`"jobs":{"type":"array","items":{"type":"object","properties":{"queue":{"type":"string"},"queued":{"type":"integer"},"running":{"type":"integer"},"failed24h":{"type":"integer"}},"required":["queue"]}},`+
			`"apps":{"type":"object","additionalProperties":{"type":"integer"}},`+assistantStatusSchema+`,`+healthSchema,
			"checkedAt", "instances", "database", "jobs", "apps"),
		s.systemStatus, ex("查看运行状态", `{}`, ""))
	return []contract.CapabilitySpec{st}
}

func (s *Service) systemStatus(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	now := s.d.Now()
	instances := []instanceOut{}
	jobs := []queueStats{}
	apps := map[string]int{}
	var serverVersion string
	var schemaVersion int
	err := s.read(ctx, c, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT id, hostname, version, roles, started_at, last_seen, loaded FROM platform.instance WHERE last_seen >= $1 ORDER BY hostname, id`, now.Add(-instanceStaleAfter))
		if err != nil {
			return err
		}
		var in instanceOut
		var loaded []byte
		if _, err := pgx.ForEachRow(rows, []any{&in.ID, &in.Hostname, &in.Version, &in.Roles, &in.StartedAt, &in.LastSeen, &loaded}, func() error {
			x := in
			x.Loaded = rawOrNull(loaded)
			x.Alive = now.Sub(x.LastSeen) <= instanceAliveWindow
			instances = append(instances, x)
			return nil
		}); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `SELECT current_setting('server_version'), coalesce((SELECT max(version) FROM platform.schema_migration), 0)`).
			Scan(&serverVersion, &schemaVersion); err != nil {
			return err
		}
		rows, err = tx.Query(ctx, `SELECT queue, count(*) FILTER (WHERE status = 'queued'), count(*) FILTER (WHERE status = 'running'),
       count(*) FILTER (WHERE status = 'failed' AND finished_at > $1)
FROM platform.job WHERE status IN ('queued','running') OR (status = 'failed' AND finished_at > $1) GROUP BY queue ORDER BY queue`, now.Add(-24*time.Hour))
		if err != nil {
			return err
		}
		var q queueStats
		if _, err := pgx.ForEachRow(rows, []any{&q.Queue, &q.Queued, &q.Running, &q.Failed24h}, func() error {
			jobs = append(jobs, q)
			return nil
		}); err != nil {
			return err
		}
		rows, err = tx.Query(ctx, `SELECT status, count(*) FROM platform.app GROUP BY status`)
		if err != nil {
			return err
		}
		var st string
		var n int
		_, err = pgx.ForEachRow(rows, []any{&st, &n}, func() error { apps[st] = n; return nil })
		return err
	})
	if err != nil {
		return nil, err
	}
	asst, err := s.assistantStatusOut(ctx) // assistantadmin.go
	if err != nil {
		return nil, err
	}
	out := map[string]any{"version": s.d.Version, "checkedAt": now.UTC(), "instances": instances,
		"database": map[string]any{"serverVersion": serverVersion, "schemaVersion": schemaVersion}, "jobs": jobs, "apps": apps,
		"assistant": asst}
	// 健康卡（metrics.go，ADR-248）：读取失败只记日志、不影响其余状态（系统状态页本身不能因为一张卡而打不开）。
	en, _ := asst["enabled"].(bool)
	cf, _ := asst["configured"].(bool)
	configured := en && cf
	if h, herr := s.systemHealth(ctx, configured); herr == nil {
		out["health"] = h
	} else if s.d.Logger != nil {
		s.d.Logger.Warn("读取系统健康概况失败", "err", herr)
	}
	return result(out), nil
}
