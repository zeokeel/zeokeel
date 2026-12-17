package platform

import (
	"context"
	_ "embed"
	"slices"

	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 通知偏好与通知中心（第 10.13 节，ADR-093）：站内通知总是写入；每个类别可以选择同时发邮件、推送 IM。

//go:embed notifyprefs.sql
var notifyPrefSQLText string

var notifyPrefSQL = parseNamedSQL(notifyPrefSQLText)

func notifyPrefQ(name string) string { return namedQ(notifyPrefSQL, "notifyprefs.sql", name) }

// NotifyKinds 是站内通知的类别（platform.notification.kind）。
var NotifyKinds = []string{"approval", "mention", "automation", "system", "sla", "agent_task", "agent_waiting"}

// NotifyChannels 是可选的外部渠道（站内通知不可关闭，不在其中）。
var NotifyChannels = []string{"email", "im"}

// DefaultNotifyChannels 返回用户没有偏好记录时某类通知的渠道（ADR-093）：审批、提及、时限与 "助理在等你"（ADR-244）默认推送 IM，
// 自动化、系统与助理任务结果不推送。
// 邮件在没有偏好记录时按发送方要求（workflow 的 Notification.Email）决定，不在默认值中。
func DefaultNotifyChannels(kind string) []string {
	switch kind {
	case "approval", "mention", "sla", NotifyKindAgentWaiting:
		return []string{"im"}
	}
	return []string{}
}

const notifyKindEnum = `{"type":"string","enum":["approval","mention","automation","system","sla","agent_task","agent_waiting"]}`

func (s *Service) notifyPrefSpecs() []contract.CapabilitySpec {
	channels := `{"type":"array","maxItems":2,"items":{"type":"string","enum":["email","im"]}}`
	item := `{"type":"object","properties":{"kind":` + notifyKindEnum + `,"channels":` + channels + `,"custom":{"type":"boolean","description":"是否为本人设置（否则为默认值）"}},"required":["kind","channels"]}`
	get := querySpec("platform.notification.preferences.get", "读取通知设置",
		"读取本人每类通知除站内通知外还通过哪些渠道送达（email 邮件、im 企业微信 / 钉钉 / 飞书工作通知）。",
		"", outSchema(`"items":{"type":"array","items":`+item+`}`, "items"), s.notifyPrefGet, ex("通知设置", `{}`, ""))
	set := mutationSpec("platform.notification.preferences.set", "保存通知设置",
		"设置本人某些类别的通知渠道；channels 为空数组表示只收站内通知。站内通知总是保留，不能关闭。",
		contract.RiskLow, true, prop("items", `{"type":"array","minItems":1,"maxItems":7,"items":{"type":"object","properties":{"kind":`+notifyKindEnum+`,"channels":`+
			`{"type":"array","maxItems":4,"items":{"type":"string","enum":["email","im"]}}},"required":["kind","channels"],"additionalProperties":false}}`),
		outSchema(`"items":{"type":"array","items":`+item+`}`, "items"), []string{"items"}, s.notifyPrefSet,
		ex("审批同时发邮件", `{"items":[{"kind":"approval","channels":["im","email"]}]}`, ""))
	set.Scopes = []string{"platform:write"} // 自助类（第 8.2 节）
	return []contract.CapabilitySpec{get, set}
}

type notifyPrefOut struct {
	Kind     string   `json:"kind"`
	Channels []string `json:"channels"`
	Custom   bool     `json:"custom"`
}

func (s *Service) loadNotifyPrefs(ctx context.Context, tx pgx.Tx, c *contract.Call) ([]notifyPrefOut, error) {
	rows, err := tx.Query(ctx, notifyPrefQ("pref_list"), c.Principal.UserID)
	if err != nil {
		return nil, err
	}
	custom := map[string][]string{}
	for rows.Next() {
		var k string
		var ch []string
		if err := rows.Scan(&k, &ch); err != nil {
			rows.Close()
			return nil, err
		}
		custom[k] = ch
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := make([]notifyPrefOut, 0, len(NotifyKinds))
	for _, k := range NotifyKinds {
		if ch, ok := custom[k]; ok {
			if ch == nil {
				ch = []string{}
			}
			out = append(out, notifyPrefOut{Kind: k, Channels: ch, Custom: true})
		} else {
			out = append(out, notifyPrefOut{Kind: k, Channels: DefaultNotifyChannels(k)})
		}
	}
	return out, nil
}

func (s *Service) notifyPrefGet(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var out []notifyPrefOut
	err := s.read(ctx, c, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		out, err = s.loadNotifyPrefs(ctx, tx, c)
		return err
	})
	if err != nil {
		return nil, err
	}
	return result(map[string]any{"items": out}), nil
}

func (s *Service) notifyPrefSet(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		Items []struct {
			Kind     string   `json:"kind"`
			Channels []string `json:"channels"`
		} `json:"items"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	return s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		for _, it := range in.Items {
			if !slices.Contains(NotifyKinds, it.Kind) {
				return nil, validation("items.kind", reasonInvalid, "未知的通知类别 "+it.Kind)
			}
			ch := []string{}
			for _, x := range NotifyChannels { // 去重并按固定顺序保存
				if slices.Contains(it.Channels, x) {
					ch = append(ch, x)
				}
			}
			for _, x := range it.Channels {
				if !slices.Contains(NotifyChannels, x) {
					return nil, validation("items.channels", reasonInvalid, "未知的通知渠道 "+x)
				}
			}
			if _, err := tx.Exec(ctx, notifyPrefQ("pref_upsert"), c.Principal.UserID, it.Kind, ch); err != nil {
				return nil, err
			}
		}
		out, err := s.loadNotifyPrefs(ctx, tx, c)
		if err != nil {
			return nil, err
		}
		return &outcome{Value: map[string]any{"items": out}, Ident: map[string]any{"updated": len(in.Items)}}, nil
	})
}

func (s *Service) notificationCount(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		Kind string `json:"kind"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	total, by := 0, map[string]int{}
	err := s.read(ctx, c, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, notifyPrefQ("notification_count"), c.Principal.UserID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var k string
			var n int
			if err := rows.Scan(&k, &n); err != nil {
				return err
			}
			by[k] = n
			if in.Kind == "" || in.Kind == k {
				total += n
			}
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	return result(map[string]any{"unread": total, "byKind": by}), nil
}

func (s *Service) notificationMarkAllRead(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		Kind string `json:"kind"`
		App  string `json:"app"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	return s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		tag, err := tx.Exec(ctx, notifyPrefQ("notification_mark_all"), c.Principal.UserID, s.d.Now(), in.Kind, in.App)
		if err != nil {
			return nil, err
		}
		return &outcome{Value: map[string]any{"updated": tag.RowsAffected()}}, nil
	})
}
