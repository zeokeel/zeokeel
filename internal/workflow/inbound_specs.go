package workflow

import (
	"context"
	"errors"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/store"
)

// <app>.inbound.list / <app>.inbound.logs（ADR-081 第 6 条，第 10.4.2 节）：应用管理员查看入站接口、公开表单与投递日志。

const inboundItem = `{"type":"object","properties":{"kind":{"type":"string","enum":["inbound","public_form"]},"name":{"type":"string"},"title":{"type":"string"},` +
	`"enabled":{"type":"boolean"},"mode":{"type":"string","enum":["call","emit","form"]},"accept":{"type":"string"},"auth":{"type":"string"},` +
	`"secretRef":{"type":"string"},"capability":{"type":"string"},"object":{"type":"string"},"url":{"type":"string"},"testUrl":{"type":"string"},` +
	`"ok24h":{"type":"integer"},"failed24h":{"type":"integer"},"lastAt":{"type":["string","null"]}},"required":["kind","name","url"]}`

const inboundLogItem = `{"type":"object","properties":{"id":{"type":"string"},"kind":{"type":"string"},"name":{"type":"string"},"at":{"type":"string"},` +
	`"status":{"type":"integer"},"outcome":{"type":"string","enum":["accepted","ignored","duplicate","rejected","failed"]},"remoteIp":{"type":["string","null"]},` +
	`"eventId":{"type":["string","null"]},"recordId":{"type":["string","null"]},"error":{"type":["string","null"]},"durationMs":{"type":"integer"}},"required":["id","name","at","status","outcome"]}`

// InboundCapabilities 返回 <app>.inbound.list 与 <app>.inbound.logs（AppCapabilities 一并返回）。
func (e *Engine) InboundCapabilities(app string) []contract.CapabilitySpec {
	q, ext := contract.KindQuery, contract.TierExtended
	return []contract.CapabilitySpec{
		e.spec(app, "inbound.list", q, ext, "入站接口列表",
			"应用管理员查看入站接口（第三方回调、邮件）与公开表单：地址、测试版地址、鉴权方式、引用的密钥与最近 24 小时的接收次数。",
			objIn(``), objOut(`"items":{"type":"array","items":`+inboundItem+`}`, "items"), e.capInboundList(app), ex("全部入站接口", `{}`)),
		e.spec(app, "inbound.logs", q, ext, "入站日志",
			"应用管理员查看入站接口与公开表单的投递记录（保留 30 天），可按名称、结果与时间过滤；按时间倒序，before 传上一页最后一条的 at 翻页。",
			objIn(`"kind":{"type":"string","enum":["inbound","public_form"]},"name":{"type":"string","maxLength":64},`+
				`"outcome":{"type":"string","enum":["accepted","ignored","duplicate","rejected","failed"]},"since":{"type":"string","format":"date-time"},`+
				`"before":{"type":"string","format":"date-time"},"limit":{"type":"integer","minimum":1,"maximum":200,"default":50}`),
			objOut(`"items":{"type":"array","items":`+inboundLogItem+`},"nextBefore":{"type":"string"}`, "items"), e.capInboundLogs(app),
			ex("最近失败的投递", `{"outcome":"failed"}`)),
	}
}

func (e *Engine) capInboundList(app string) capHandler {
	return func(ctx context.Context, c *contract.Call) (any, error) {
		if err := e.requireAdminCap(ctx, c.Principal, app); err != nil {
			return nil, err
		}
		items := []map[string]any{}
		defs, err := e.d.Defs.Current(ctx, app)
		if errors.Is(err, ErrNotPublished) {
			return map[string]any{"items": items}, nil
		}
		if err != nil {
			return nil, err
		}
		type stat struct {
			ok, failed int
			last       *time.Time
		}
		stats := map[string]stat{}
		err = e.readApp(ctx, app, c.Principal, func(ctx context.Context, tx pgx.Tx, n store.AppNames) error {
			rows, err := tx.Query(ctx, isql("inbound_log_stats", n), e.d.Now().Add(-24*time.Hour))
			if err != nil {
				return err
			}
			var kind, name string
			var s stat
			_, err = pgx.ForEachRow(rows, []any{&kind, &name, &s.ok, &s.failed, &s.last}, func() error {
				stats[kind+"/"+name] = s
				return nil
			})
			return err
		})
		if err != nil {
			return nil, err
		}
		key := appKey(app)
		base := strings.TrimRight(e.d.PublicURL, "/")
		withStats := func(m map[string]any, kind, name string) map[string]any {
			s := stats[kind+"/"+name]
			m["ok24h"], m["failed24h"] = s.ok, s.failed
			if s.last != nil {
				m["lastAt"] = s.last.UTC().Format(time.RFC3339)
			} else {
				m["lastAt"] = nil
			}
			return m
		}
		for _, in := range defs.Inbounds {
			m := map[string]any{"kind": logKindInbound, "name": in.Name, "title": in.Title, "enabled": in.Enabled, "mode": in.Mode(),
				"accept": in.Accept, "auth": in.Auth.Type, "secretRef": in.Auth.SecretRef, "capability": in.Capability,
				"url": base + "/hooks/" + key + "/" + in.Name, "testUrl": base + "/hooks/" + key + "/" + in.Name + "/test"}
			items = append(items, withStats(m, logKindInbound, in.Name))
		}
		if !appEnv(app).IsTest() { // 公开表单只在正式版提供
			for _, pf := range defs.PublicForms {
				m := map[string]any{"kind": logKindPublicForm, "name": pf.Name, "title": pf.Title, "enabled": pf.open(e.d.Now(), defs.Loc),
					"mode": "form", "object": pf.Object, "url": base + "/p/" + key + "/" + pf.Name}
				items = append(items, withStats(m, logKindPublicForm, pf.Name))
			}
		}
		sort.Slice(items, func(i, j int) bool {
			if items[i]["kind"] != items[j]["kind"] {
				return items[i]["kind"].(string) < items[j]["kind"].(string)
			}
			return items[i]["name"].(string) < items[j]["name"].(string)
		})
		return map[string]any{"items": items}, nil
	}
}

func (e *Engine) capInboundLogs(app string) capHandler {
	return func(ctx context.Context, c *contract.Call) (any, error) {
		if err := e.requireAdminCap(ctx, c.Principal, app); err != nil {
			return nil, err
		}
		var in struct {
			Kind, Name, Outcome string
			Since, Before       *time.Time
			Limit               int
		}
		if err := decodeArgs(c, &in); err != nil {
			return nil, err
		}
		if in.Limit <= 0 || in.Limit > 200 {
			in.Limit = 50
		}
		opt := func(s string) any {
			if s == "" {
				return nil
			}
			return s
		}
		items := []map[string]any{}
		err := e.readApp(ctx, app, c.Principal, func(ctx context.Context, tx pgx.Tx, n store.AppNames) error {
			rows, err := tx.Query(ctx, isql("inbound_log_list", n), opt(in.Kind), opt(in.Name), opt(in.Outcome), in.Since, in.Before, in.Limit)
			if err != nil {
				return err
			}
			var (
				id                  uuid.UUID
				kind, name, outcome string
				at                  time.Time
				status, dur         int
				ip, dedupe, errMsg  *string
				eventID, recordID   *uuid.UUID
			)
			_, err = pgx.ForEachRow(rows, []any{&id, &kind, &name, &at, &status, &outcome, &ip, &dedupe, &eventID, &recordID, &errMsg, &dur}, func() error {
				m := map[string]any{"id": id.String(), "kind": kind, "name": name, "at": at.UTC().Format(time.RFC3339Nano), "status": status,
					"outcome": outcome, "remoteIp": ip, "eventId": nil, "recordId": nil, "error": errMsg, "durationMs": dur}
				if eventID != nil {
					m["eventId"] = eventID.String()
				}
				if recordID != nil {
					m["recordId"] = recordID.String()
				}
				items = append(items, m)
				return nil
			})
			return err
		})
		if err != nil {
			return nil, err
		}
		out := map[string]any{"items": items}
		if len(items) == in.Limit {
			out["nextBefore"] = items[len(items)-1]["at"]
		}
		return out, nil
	}
}
