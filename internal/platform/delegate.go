package platform

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 审批委托（第 9.8 节，ADR-075）：用户设置休假等期间的受托人，期间内新生成的待办交给受托人（由审批引擎经
// workflow.Directory.ActiveDelegate 读取）。本人设置自己的委托，平台管理员可以为任何人设置。

type delegateOut struct {
	ID         uuid.UUID `json:"id"`
	UserID     uuid.UUID `json:"userId"`
	DelegateID uuid.UUID `json:"delegateId"`
	StartsAt   time.Time `json:"startsAt"`
	EndsAt     time.Time `json:"endsAt"`
	Apps       []string  `json:"apps"`
	Reason     *string   `json:"reason"`
	CreatedBy  uuid.UUID `json:"createdBy"`
	CreatedAt  time.Time `json:"createdAt"`
}

var delegateOutSchema = outSchema(`"id":{"type":"string","format":"uuid"},"userId":{"type":"string","format":"uuid"},`+
	`"delegateId":{"type":"string","format":"uuid"},"startsAt":`+dateTime+`,"endsAt":`+dateTime+`,`+
	`"apps":{"type":["array","null"],"items":{"type":"string"}},"reason":{"type":["string","null"]},`+
	`"createdBy":{"type":"string","format":"uuid"},"createdAt":`+dateTime, "id", "userId", "delegateId", "startsAt", "endsAt")

func (s *Service) delegateSpecs() []contract.CapabilitySpec {
	uid := uuidType
	userIn := prop("userId", `{"type":"string","format":"uuid","description":"委托人；省略为本人（为他人设置需平台管理员）"}`)
	list := querySpec("platform.delegate.list", "审批委托列表",
		"列出审批委托设置（含已结束的），新的在前。省略 userId 为本人；平台管理员可查看任何人的。",
		userIn+","+prop("asDelegate", `{"type":"boolean","description":"为 true 时列出委托给本人（或 userId）的设置"}`),
		outSchema(`"items":{"type":"array","items":`+delegateOutSchema+`}`, "items"), s.delegateList, ex("我的委托", `{}`, ""))
	set := mutationSpec("platform.delegate.set", "设置审批委托",
		"在指定期间把本人的新待办审批交给受托人（如休假期间）。apps 省略为全部应用。期间不能与已有委托重叠；"+
			"受托人本人在该期间也有委托时，待办仍交给受托人（委托不传递），结果中给出提示。",
		contract.RiskMedium, false,
		userIn+","+prop("delegateId", uid)+","+prop("startsAt", dateTime)+","+prop("endsAt", dateTime)+","+
			prop("apps", `{"type":"array","items":{"type":"string","maxLength":24},"minItems":1,"maxItems":100}`)+","+
			prop("reason", `{"type":"string","maxLength":200}`),
		outSchema(`"id":{"type":"string","format":"uuid"},"warning":{"type":"string"}`, "id"),
		[]string{"delegateId", "startsAt", "endsAt"}, s.delegateSet,
		ex("休假期间委托给张三", `{"delegateId":"`+exUserZhang+`","startsAt":"2030-02-01T00:00:00+08:00","endsAt":"2030-02-08T00:00:00+08:00","reason":"春节休假"}`, ""))
	set.Scopes = []string{"platform:write"}
	idIn := prop("id", uid)
	revoke := mutationSpec("platform.delegate.revoke", "撤销审批委托",
		"撤销委托：尚未开始的直接删除；进行中的立即结束（已交给受托人的待办不收回）。",
		contract.RiskLow, false, idIn, outSchema(`"id":{"type":"string","format":"uuid"}`, "id"), []string{"id"}, s.delegateRevoke,
		ex("提前结束委托", `{"id":"`+exDelegate2+`"}`, `{"id":"`+exDelegate2+`"}`))
	revoke.Scopes = []string{"platform:write"}
	apply := mutationSpec("platform.delegate.apply", "转交已有待办",
		"把委托人当前已有的待办审批（委托范围内的应用）一次性转交给受托人；委托必须正在生效。",
		contract.RiskMedium, false, idIn, outSchema(`"moved":{"type":"integer"},"skipped":{"type":"array","items":{"type":"string"}}`, "moved"),
		[]string{"id"}, s.delegateApply, ex("把已有待办转给受托人", `{"id":"`+exDelegate+`"}`, ""))
	apply.Scopes = []string{"platform:write"}
	return []contract.CapabilitySpec{list, set, revoke, apply}
}

// delegateSubject 返回操作针对的委托人：省略为本人；他人需要平台管理员。
func (s *Service) delegateSubject(ctx context.Context, c *contract.Call, userID *uuid.UUID) (uuid.UUID, error) {
	me := c.Principal.UserID
	if userID == nil || *userID == me {
		return me, nil
	}
	admin, err := s.isPlatformAdmin(ctx, me)
	if err != nil {
		return uuid.Nil, err
	}
	if !admin {
		return uuid.Nil, contract.Errorf(contract.CodeForbidden, "只能设置或查看本人的审批委托")
	}
	return *userID, nil
}

//go:embed delegate.sql
var delegateSQLText string

var delegateSQL = parseNamedSQL(delegateSQLText)

// delegateQ 返回 delegate.sql 中的语句。
func delegateQ(name string) string { return namedQ(delegateSQL, "delegate.sql", name) }

func scanDelegate(row pgx.Row) (*delegateOut, error) {
	var d delegateOut
	err := row.Scan(&d.ID, &d.UserID, &d.DelegateID, &d.StartsAt, &d.EndsAt, &d.Apps, &d.Reason, &d.CreatedBy, &d.CreatedAt)
	return &d, err
}

func (s *Service) delegateList(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		UserID     *uuid.UUID `json:"userId"`
		AsDelegate bool       `json:"asDelegate"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	who, err := s.delegateSubject(ctx, c, in.UserID)
	if err != nil {
		return nil, err
	}
	q := delegateQ("delegate_list_by_user")
	if in.AsDelegate {
		q = delegateQ("delegate_list_by_delegate")
	}
	items := []*delegateOut{}
	err = s.read(ctx, c, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, q, who)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			d, err := scanDelegate(rows)
			if err != nil {
				return err
			}
			items = append(items, d)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	return result(map[string]any{"items": items}), nil
}

func (s *Service) delegateSet(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		UserID     *uuid.UUID `json:"userId"`
		DelegateID uuid.UUID  `json:"delegateId"`
		StartsAt   time.Time  `json:"startsAt"`
		EndsAt     time.Time  `json:"endsAt"`
		Apps       []string   `json:"apps"`
		Reason     *string    `json:"reason"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	who, err := s.delegateSubject(ctx, c, in.UserID)
	if err != nil {
		return nil, err
	}
	if !in.EndsAt.After(in.StartsAt) {
		return nil, validation("endsAt", reasonInvalid, "结束时间必须晚于开始时间")
	}
	if !in.EndsAt.After(s.d.Now()) {
		return nil, validation("endsAt", reasonInvalid, "结束时间已过")
	}
	if in.DelegateID == who {
		return nil, validation("delegateId", reasonInvalid, "不能委托给本人")
	}
	if len(in.Apps) > 0 {
		slices.Sort(in.Apps)
		in.Apps = slices.Compact(in.Apps)
	}
	return s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		if ok, err := userExists(ctx, tx, in.DelegateID, true); err != nil {
			return nil, err
		} else if !ok {
			return nil, validation("delegateId", reasonNotFound, "受托人不存在或已停用")
		}
		// 同一委托人的设置串行化，再检查期间重叠
		if _, err := tx.Exec(ctx, delegateQ("delegate_lock_user"), who); err != nil {
			return nil, fmt.Errorf("锁定委托设置: %w", err)
		}
		var overlap bool
		if err := tx.QueryRow(ctx, delegateQ("delegate_overlap"),
			who, in.StartsAt, in.EndsAt).Scan(&overlap); err != nil {
			return nil, err
		}
		if overlap {
			return nil, contract.Errorf(contract.CodeConflict, "这段时间已有审批委托，请先撤销或调整原来的设置")
		}
		id := s.d.NewID()
		var apps any
		if len(in.Apps) > 0 {
			apps = in.Apps
		}
		if _, err := tx.Exec(ctx, delegateQ("delegate_insert"), id, who, in.DelegateID, in.StartsAt, in.EndsAt, apps, in.Reason, c.Principal.UserID, s.d.Now()); err != nil {
			return nil, fmt.Errorf("写入委托: %w", err)
		}
		out := map[string]any{"id": id}
		var chained bool
		if err := tx.QueryRow(ctx, delegateQ("delegate_overlap"),
			in.DelegateID, in.StartsAt, in.EndsAt).Scan(&chained); err != nil {
			return nil, err
		}
		if chained {
			out["warning"] = "受托人在这段时间也设置了委托；委托不会再次转交，待办仍由受托人本人处理"
		}
		return &outcome{Value: out, Ident: map[string]any{"id": id}}, nil
	})
}

// loadOwnDelegate 读取并锁定委托；只有委托人本人、设置人或平台管理员可以操作。
func (s *Service) loadOwnDelegate(ctx context.Context, tx pgx.Tx, c *contract.Call, id uuid.UUID, lock bool) (*delegateOut, error) {
	q := delegateQ("delegate_get")
	if lock {
		q = delegateQ("delegate_get_for_update")
	}
	d, err := scanDelegate(tx.QueryRow(ctx, q, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, notFound("审批委托")
	}
	if err != nil {
		return nil, err
	}
	me := c.Principal.UserID
	if d.UserID != me && d.CreatedBy != me {
		admin, err := s.isPlatformAdmin(ctx, me)
		if err != nil {
			return nil, err
		}
		if !admin {
			return nil, notFound("审批委托")
		}
	}
	return d, nil
}

func (s *Service) delegateRevoke(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	id, err := decodeID(c)
	if err != nil {
		return nil, err
	}
	return s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		d, err := s.loadOwnDelegate(ctx, tx, c, id, true)
		if err != nil {
			return nil, err
		}
		now := s.d.Now()
		switch {
		case !now.After(d.StartsAt):
			_, err = tx.Exec(ctx, delegateQ("delegate_delete"), id)
		case now.Before(d.EndsAt):
			_, err = tx.Exec(ctx, delegateQ("delegate_end"), id, now)
		}
		if err != nil {
			return nil, err
		}
		return &outcome{Value: map[string]any{"id": id}}, nil
	})
}

func (s *Service) delegateApply(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	id, err := decodeID(c)
	if err != nil {
		return nil, err
	}
	if err := s.requireHandover(); err != nil {
		return nil, err
	}
	var d *delegateOut
	var apps [][2]string
	err = s.read(ctx, c, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		if d, err = s.loadOwnDelegate(ctx, tx, c, id, false); err != nil {
			return err
		}
		apps, err = handoverApps(ctx, tx, d.Apps)
		return err
	})
	if err != nil {
		return nil, err
	}
	now := s.d.Now()
	if now.Before(d.StartsAt) || !now.Before(d.EndsAt) {
		return nil, contract.Errorf(contract.CodeConflict, "委托不在生效期间，不能转交待办")
	}
	moved, skipped := 0, []string{}
	for _, a := range apps {
		n, sk, err := s.d.Handover.TransferTasks(ctx, a[0], d.UserID, d.DelegateID, delegateTaskReason)
		if err != nil {
			return nil, fmt.Errorf("转交应用 %s 的待办: %w", a[1], err)
		}
		moved += n
		skipped = append(skipped, sk...)
	}
	out := map[string]any{"moved": moved, "skipped": skipped}
	// 转交由各应用的审批引擎记录（审批历史与应用审计）；这里另写一条平台审计
	args, _ := json.Marshal(map[string]any{"id": id})
	if err := s.sysTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		return s.writeAudit(ctx, tx, c, auditOK, args, out, 0)
	}); err != nil {
		return nil, err
	}
	return result(out), nil
}
