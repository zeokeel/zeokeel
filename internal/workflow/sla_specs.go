package workflow

import (
	"context"
	"encoding/json"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/store"
)

// slaGetSpec 是 <app>.sla.get（ADR-091 第 6 条）：调用者能读取记录时返回各服务时限的状态与剩余工作时长。
func (e *Engine) slaGetSpec(app string) contract.CapabilitySpec {
	item := `{"type":"object","properties":{"name":{"type":"string"},"title":{"type":"string"},` +
		`"status":{"type":"string","enum":["pending","running","paused","met","breached","canceled"],"description":"pending 为尚未开始计时"},` +
		`"startedAt":{"type":["string","null"]},"dueAt":{"type":["string","null"],"description":"截止时间（暂停或已停止时为空）"},` +
		`"remainingSeconds":{"type":"integer","description":"按工作日历计算的剩余工作时长（秒），已超出为负"},` +
		`"elapsedSeconds":{"type":"integer"},"targetSeconds":{"type":"integer"},"pausedSeconds":{"type":"integer","description":"累计暂停的自然时长（秒）"},` +
		`"breachedAt":{"type":["string","null"]},"stoppedAt":{"type":["string","null"]}},"required":["name","title","status"]}`
	s := e.spec(app, "sla.get", contract.KindQuery, contract.TierExtended, "记录的服务时限",
		"返回一条记录各服务时限（如首次响应、解决时限）的计时状态：进行中、已暂停、已达成或已超时，以及截止时间和按工作日历计算的剩余工作时长。需要能查看该记录。",
		objIn(`"object":{"type":"string","maxLength":64,"description":"对象名"},"id":{"type":"string","format":"uuid"}`, "object", "id"),
		objOut(`"items":{"type":"array","items":`+item+`}`, "items"), e.capSLAGet(app),
		ex("工单的时限", `{"object":"ticket","id":"0193a5c0-0000-7000-8000-000000000999"}`))
	return s
}

func (e *Engine) capSLAGet(app string) capHandler {
	return func(ctx context.Context, c *contract.Call) (any, error) {
		var in struct {
			Object string    `json:"object"`
			ID     uuid.UUID `json:"id"`
		}
		if err := decodeArgs(c, &in); err != nil {
			return nil, err
		}
		defs, err := e.d.Defs.Current(ctx, app)
		if err != nil {
			return nil, contract.Errorf(contract.CodeNotFound, "应用尚未发布")
		}
		sdefs := defs.SLAs[in.Object]
		if len(sdefs) == 0 {
			return map[string]any{"items": []any{}}, nil
		}
		// 可读性检查：以调用者身份读取记录（行级与共享规则由 data 判定）
		args, _ := json.Marshal(map[string]any{"id": in.ID})
		if _, err := e.d.Invoker.Invoke(ctx, c.Principal, appKey(app)+"."+in.Object+".get", args); err != nil {
			return nil, err
		}
		var clocks map[string]*slaClock
		err = appTx(ctx, e.d.DB, app, true, func(ctx context.Context, tx pgx.Tx, n store.AppNames) error {
			var err error
			clocks, err = loadClocks(ctx, tx, n, sdefs[0].ObjectID, in.ID)
			return err
		})
		if err != nil {
			return nil, err
		}
		now := e.d.Now()
		items := make([]map[string]any, 0, len(sdefs))
		for _, def := range sdefs {
			it := map[string]any{"name": def.Name, "title": def.Title, "status": "pending"}
			ck := clocks[def.Name]
			if ck != nil {
				it["status"], it["startedAt"], it["dueAt"] = ck.Status, ck.StartedAt.UTC(), utcPtr(ck.DueAt)
				it["targetSeconds"], it["breachedAt"], it["stoppedAt"] = ck.TargetS, utcPtr(ck.BreachedAt), utcPtr(ck.StoppedAt)
				paused := ck.PausedS
				if ck.PausedAt != nil {
					paused += int64(now.Sub(*ck.PausedAt) / time.Second)
				}
				it["pausedSeconds"] = paused
				if cal, err := e.slaCalendar(ctx, defs, def); err == nil {
					if r, err := ck.remaining(now, cal); err == nil {
						it["remainingSeconds"] = int64(r / time.Second)
						it["elapsedSeconds"] = ck.TargetS - int64(r/time.Second)
					}
				}
			}
			items = append(items, it)
		}
		return map[string]any{"items": items}, nil
	}
}

func utcPtr(t *time.Time) any {
	if t == nil {
		return nil
	}
	return t.UTC()
}
