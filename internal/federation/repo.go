package federation

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

const serverCols = `id, prefix, kind, title, url, coalesce(base_url, ''), auth, coalesce(client_secret, ''), coalesce(api_key, ''), status`

func scanServer(row pgx.Row) (serverRef, error) {
	var s serverRef
	var auth []byte
	if err := row.Scan(&s.ID, &s.Prefix, &s.Kind, &s.Title, &s.URL, &s.BaseURL, &auth, &s.ClientSecret, &s.APIKey, &s.Status); err != nil {
		return s, err
	}
	if err := json.Unmarshal(auth, &s.Auth); err != nil {
		return s, fmt.Errorf("解析外部服务 auth: %w", err)
	}
	return s, nil
}

// loadServer 读取外部服务；不存在时返回 not_found。forUpdate 时加行锁。
func loadServer(ctx context.Context, tx pgx.Tx, id uuid.UUID, forUpdate bool) (serverRef, error) {
	q := `SELECT ` + serverCols + ` FROM platform.fed_server WHERE id = $1`
	if forUpdate {
		q += ` FOR UPDATE`
	}
	s, err := scanServer(tx.QueryRow(ctx, q, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return s, notFound("外部服务")
	}
	if err != nil {
		return s, fmt.Errorf("读取外部服务: %w", err)
	}
	return s, nil
}

// toolState 是 fed_tool 的完整行。
type toolState struct {
	Name         string
	Key          string
	Status       string
	Current      ToolDef
	CurrentHash  string
	Approved     *ToolDef
	ApprovedHash string
	ApprovedAt   *time.Time
	Unsupported  string
	Removed      bool
}

func loadTools(ctx context.Context, tx pgx.Tx, serverID uuid.UUID) ([]toolState, error) {
	rows, err := tx.Query(ctx, `SELECT name, tool_key, status, current_def, current_hash, approved_def, coalesce(approved_hash, ''),
       approved_at, coalesce(unsupported, ''), removed
FROM platform.fed_tool WHERE server_id = $1 ORDER BY name`, serverID)
	if err != nil {
		return nil, fmt.Errorf("读取外部工具: %w", err)
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (toolState, error) {
		var t toolState
		var cur, appr []byte
		if err := r.Scan(&t.Name, &t.Key, &t.Status, &cur, &t.CurrentHash, &appr, &t.ApprovedHash, &t.ApprovedAt, &t.Unsupported, &t.Removed); err != nil {
			return t, err
		}
		if err := json.Unmarshal(cur, &t.Current); err != nil {
			return t, err
		}
		if appr != nil {
			var d ToolDef
			if err := json.Unmarshal(appr, &d); err != nil {
				return t, err
			}
			t.Approved = &d
		}
		return t, nil
	})
	if err != nil {
		return nil, fmt.Errorf("读取外部工具: %w", err)
	}
	return out, nil
}

// syncCounts 是同步结果。
type syncCounts struct {
	Added       int `json:"added"`
	Changed     int `json:"changed"`
	Removed     int `json:"removed"`
	Unchanged   int `json:"unchanged"`
	Unsupported int `json:"unsupported"`
}

// applySync 把发现的定义写入 fed_tool（规格第 10.14.2 节）。返回计数与能力集是否变化。
func applySync(ctx context.Context, tx pgx.Tx, srv serverRef, found []discovered, now time.Time) (syncCounts, bool, error) {
	var cnt syncCounts
	existing, err := loadTools(ctx, tx, srv.ID)
	if err != nil {
		return cnt, false, err
	}
	byName := map[string]toolState{}
	keys := map[string]string{}
	for _, t := range existing {
		byName[t.Name] = t
		keys[t.Name] = t.Key
	}
	names := make([]string, 0, len(found))
	seen := map[string]bool{}
	for _, d := range found {
		if seen[d.Def.Name] {
			continue
		}
		seen[d.Def.Name] = true
		names = append(names, d.Def.Name)
	}
	keys = assignKeysWith(srv.Prefix, keys, names)
	capChanged := false
	done := map[string]bool{}
	for _, d := range found {
		if done[d.Def.Name] {
			continue
		}
		done[d.Def.Name] = true
		def, err := json.Marshal(d.Def)
		if err != nil {
			return cnt, false, fmt.Errorf("编码工具定义: %w", err)
		}
		hash := d.Def.Hash()
		var reason *string
		if d.Reason != "" {
			r := d.Reason
			reason = &r
			cnt.Unsupported++
		}
		old, ok := byName[d.Def.Name]
		switch {
		case !ok:
			cnt.Added++
		case old.CurrentHash != hash:
			cnt.Changed++
		default:
			cnt.Unchanged++
		}
		if ok && old.Removed && old.Status == "enabled" {
			capChanged = true
		}
		if _, err := tx.Exec(ctx, `INSERT INTO platform.fed_tool (server_id, name, tool_key, status, current_def, current_hash, unsupported, removed, updated_at)
VALUES ($1, $2, $3, 'pending', $4, $5, $6, false, $7)
ON CONFLICT (server_id, name) DO UPDATE SET current_def = excluded.current_def, current_hash = excluded.current_hash,
  unsupported = excluded.unsupported, removed = false, updated_at = excluded.updated_at`,
			srv.ID, d.Def.Name, keys[d.Def.Name], def, hash, reason, now); err != nil {
			return cnt, false, fmt.Errorf("写入外部工具: %w", err)
		}
	}
	for _, t := range existing {
		if done[t.Name] || t.Removed {
			continue
		}
		cnt.Removed++
		if t.Status == "enabled" {
			capChanged = true
		}
		if _, err := tx.Exec(ctx, `UPDATE platform.fed_tool SET removed = true, updated_at = $3 WHERE server_id = $1 AND name = $2`,
			srv.ID, t.Name, now); err != nil {
			return cnt, false, fmt.Errorf("标记外部工具已删除: %w", err)
		}
	}
	if _, err := tx.Exec(ctx, `UPDATE platform.fed_server SET synced_at = $2 WHERE id = $1`, srv.ID, now); err != nil {
		return cnt, false, fmt.Errorf("更新同步时间: %w", err)
	}
	return cnt, capChanged, nil
}

// enabledTools 返回 active 服务中可生成能力的工具。
func enabledTools(ctx context.Context, tx pgx.Tx) ([]serverRef, map[uuid.UUID][]toolRow, error) {
	rows, err := tx.Query(ctx, `SELECT `+serverCols+` FROM platform.fed_server WHERE status = 'active' ORDER BY prefix`)
	if err != nil {
		return nil, nil, fmt.Errorf("读取外部服务: %w", err)
	}
	servers, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (serverRef, error) { return scanServer(r) })
	if err != nil {
		return nil, nil, fmt.Errorf("读取外部服务: %w", err)
	}
	trows, err := tx.Query(ctx, `SELECT t.server_id, t.name, t.tool_key, t.approved_def, t.approved_hash
FROM platform.fed_tool t JOIN platform.fed_server s ON s.id = t.server_id
WHERE s.status = 'active' AND t.status = 'enabled' AND NOT t.removed AND t.approved_def IS NOT NULL
ORDER BY t.server_id, t.tool_key`)
	if err != nil {
		return nil, nil, fmt.Errorf("读取外部工具: %w", err)
	}
	tools, err := pgx.CollectRows(trows, func(r pgx.CollectableRow) (toolRow, error) {
		var t toolRow
		var def []byte
		if err := r.Scan(&t.ServerID, &t.Name, &t.Key, &def, &t.ApprovedHash); err != nil {
			return t, err
		}
		return t, json.Unmarshal(def, &t.Approved)
	})
	if err != nil {
		return nil, nil, fmt.Errorf("读取外部工具: %w", err)
	}
	by := map[uuid.UUID][]toolRow{}
	for _, t := range tools {
		by[t.ServerID] = append(by[t.ServerID], t)
	}
	return servers, by, nil
}
