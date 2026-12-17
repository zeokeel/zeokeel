package platform

import (
	"context"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// maxLookupIDs 是 platform.user.lookup 一次最多查询的用户数（第 10.13 节）。
const maxLookupIDs = 200

// lookupItem 是 platform.user.lookup 的一项：只有 ID、显示名与状态（第 8.11 节：不返回 email、phone 等）。
type lookupItem struct {
	ID          uuid.UUID `json:"id"`
	DisplayName string    `json:"displayName"`
	Status      string    `json:"status"`
}

func (s *Service) userLookupSpecs() []contract.CapabilitySpec {
	in := prop("ids", `{"type":"array","minItems":1,"maxItems":200,"items":{"type":"string","format":"uuid"}}`)
	item := outSchema(prop("id", uuidType)+","+prop("displayName", `{"type":"string"}`)+","+
		prop("status", `{"type":"string","enum":["active","disabled","pending"]}`), "id", "displayName", "status")
	sp := querySpec("platform.user.lookup", "按 ID 查用户名",
		"按用户 ID 批量取显示名与状态（最多 200 个），用于把记录、成员列表中的用户 ID 显示为姓名。不存在的 ID 不返回；按输入顺序返回，重复的 ID 只返回一次。",
		in, outSchema(prop("items", `{"type":"array","items":`+item+`}`), "items"), s.userLookup,
		ex("查两个用户的姓名", `{"ids":["`+exUserZhang+`","`+exUserWang+`"]}`, ""))
	sp.Input = []byte(objSchema(in, "ids"))
	return []contract.CapabilitySpec{sp}
}

func (s *Service) userLookup(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		IDs []uuid.UUID `json:"ids"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	if len(in.IDs) > maxLookupIDs {
		return nil, validation("ids", reasonInvalid, "一次最多查询 200 个用户")
	}
	found := map[uuid.UUID]lookupItem{}
	err := s.read(ctx, c, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT id, display_name, status FROM platform.users WHERE id = ANY($1)`, in.IDs)
		if err != nil {
			return err
		}
		var it lookupItem
		_, err = pgx.ForEachRow(rows, []any{&it.ID, &it.DisplayName, &it.Status}, func() error {
			found[it.ID] = it
			return nil
		})
		return err
	})
	if err != nil {
		return nil, err
	}
	items := make([]lookupItem, 0, len(found))
	for _, id := range in.IDs {
		if it, ok := found[id]; ok {
			items = append(items, it)
			delete(found, id)
		}
	}
	return result(map[string]any{"items": items}), nil
}
