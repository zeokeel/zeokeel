package federation

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/store"
)

// FederatedSpecs 读取 active 服务中已批准并启用的工具，生成 Source = federated 的平台能力（规格第 10.14.3 节）。
// cmd/zeokeel 在启动第 7 步与收到 cache_invalidate（cache = "federation"）时，与静态能力一起交给 registry.SetPlatform。
func (s *Service) FederatedSpecs(ctx context.Context) ([]contract.CapabilitySpec, error) {
	var servers []serverRef
	var tools map[uuid.UUID][]toolRow
	err := store.InTx(ctx, s.d.DB, store.TxOptions{Role: store.RolePlatformRW, Session: store.SystemSession(""), ReadOnly: true},
		func(ctx context.Context, tx pgx.Tx) error {
			var err error
			servers, tools, err = enabledTools(ctx, tx)
			return err
		})
	if err != nil {
		return nil, fmt.Errorf("读取外部能力: %w", err)
	}
	var out []contract.CapabilitySpec
	for _, srv := range servers {
		for _, t := range tools[srv.ID] {
			out = append(out, buildSpec(srv, t, s.toolHandler(srv.ID, t)))
		}
	}
	return out, nil
}

// toolHandler 是外部工具能力的 handler（registry 第 ⑧ 步）。
func (s *Service) toolHandler(serverID uuid.UUID, t toolRow) handler {
	kind := t.Approved.Kind()
	return func(ctx context.Context, c *contract.Call) (*contract.Result, error) {
		srv, def, err := s.checkTool(ctx, c, serverID, t)
		if err != nil {
			return nil, err
		}
		cred, err := s.credentialFor(ctx, c, srv)
		if err != nil {
			return nil, err
		}
		useIdem := kind != contract.KindQuery && c.IdempotencyKey != ""
		if useIdem {
			var replay *contract.Result
			if err := s.inTx(ctx, c, false, func(ctx context.Context, tx pgx.Tx) error {
				var err error
				replay, err = placeholder(ctx, tx, c)
				return err
			}); err != nil {
				return nil, err
			}
			if replay != nil {
				return replay, nil
			}
		}
		start := s.d.Now()
		res, callErr := s.invokeExternal(ctx, srv, def, cred, c.Args)
		if callErr != nil {
			if useIdem {
				// 调用明确失败：释放占位，允许重试。
				_ = s.inTx(context.WithoutCancel(ctx), c, false, func(ctx context.Context, tx pgx.Tx) error {
					_, err := tx.Exec(ctx, `DELETE FROM platform.idempotency WHERE principal_id = $1 AND client_id = $2
  AND capability_id = $3 AND key = $4 AND status = 'pending'`, c.Principal.UserID, c.Principal.ClientID, c.CapabilityID, c.IdempotencyKey)
					return err
				})
			}
			return nil, callErr
		}
		if kind == contract.KindQuery {
			return res, nil
		}
		out := res.Value.(extOutput)
		summary := map[string]any{"source": out.Source, "tool": out.Tool, "truncated": out.Truncated}
		err = s.inTx(context.WithoutCancel(ctx), c, false, func(ctx context.Context, tx pgx.Tx) error {
			if err := s.writeAudit(ctx, tx, c, summary, start); err != nil {
				return err
			}
			if useIdem {
				return store.MarkIdemDone(ctx, tx, c, out)
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
		return res, nil
	}
}

// checkTool 在调用时再次确认工具仍启用、已批准的定义未变、服务为 active（规格第 10.14.2 节）。
func (s *Service) checkTool(ctx context.Context, c *contract.Call, serverID uuid.UUID, t toolRow) (serverRef, ToolDef, error) {
	var srv serverRef
	err := s.inTx(ctx, c, true, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		srv, err = loadServer(ctx, tx, serverID, false)
		if err != nil {
			return err
		}
		var status, hash string
		var removed bool
		err = tx.QueryRow(ctx, `SELECT status, coalesce(approved_hash, ''), removed FROM platform.fed_tool WHERE server_id = $1 AND name = $2`,
			serverID, t.Name).Scan(&status, &hash, &removed)
		if errors.Is(err, pgx.ErrNoRows) {
			return contract.Errorf(contract.CodeUnavailable, "外部工具已不存在")
		}
		if err != nil {
			return err
		}
		if srv.Status != "active" || status != "enabled" || removed || hash != t.ApprovedHash {
			return contract.Errorf(contract.CodeUnavailable, "外部工具已停用或定义已变更")
		}
		return nil
	})
	if err != nil {
		var ce *contract.Error
		if errors.As(err, &ce) && ce.Code == contract.CodeNotFound {
			return srv, ToolDef{}, contract.Errorf(contract.CodeUnavailable, "外部服务已不存在")
		}
		return srv, ToolDef{}, err
	}
	return srv, t.Approved, nil
}

// invokeExternal 调用外部工具并生成带标注的结果；外部工具错误映射为 validation_failed（规格第 10.14.5 节）。
func (s *Service) invokeExternal(ctx context.Context, srv serverRef, def ToolDef, cred credential, args json.RawMessage) (*contract.Result, error) {
	if def.HTTP != nil {
		base := srv.BaseURL
		if base == "" {
			base = def.HTTP.Base
		}
		if base == "" {
			return nil, contract.Errorf(contract.CodeUnavailable, "外部接口没有调用地址（请设置 baseUrl）")
		}
		resp, err := callOpenAPI(ctx, s.d.HTTP, base, def.HTTP, cred, args)
		if err != nil {
			return nil, externalError("调用外部接口失败", err)
		}
		if resp.Status >= 400 {
			return nil, toolError(srv, fmt.Sprintf("HTTP %d\n%s", resp.Status, resp.Text))
		}
		return buildResult(srv, def.Name, resp.Text, resp.JSON, resp.Status), nil
	}
	res, err := callMCPTool(ctx, s.d.HTTP, srv.URL, cred, def.Name, args)
	if err != nil {
		return nil, externalError("调用外部工具失败", err)
	}
	text, structured := mcpResultContent(res)
	if res.IsError {
		return nil, toolError(srv, text)
	}
	return buildResult(srv, def.Name, text, structured, 0), nil
}
