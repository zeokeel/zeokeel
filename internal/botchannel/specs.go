package botchannel

import (
	"context"
	"encoding/json"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// StatusReader 读取机器人渠道的连接状态（*PGStore）。
type StatusReader interface {
	Statuses(ctx context.Context, botID uuid.UUID) ([]ChannelStatus, error)
}

const statusSchema = `{"type":"object","properties":{"id":{"type":"string","format":"uuid"},"kind":{"type":"string","enum":["wecom","feishu","dingtalk"]},` +
	`"enabled":{"type":"boolean"},"status":{"type":"string","enum":["off","pending","connected","error"]},"lastError":{"type":"string"},` +
	`"statusAt":{"type":"string","format":"date-time"},"running":{"type":"boolean"}},"required":["id","kind","enabled","status","running"]}`

// Specs 返回渠道连接状态与"测试连接"两个平台能力（只给管理界面用，默认平台管理员，第 23.6.3.1 节）。
// mgr 可以是没有 Run 的管理器（非 worker 实例）：测试连接时单独握手一次。
func Specs(mgr *Manager, reader StatusReader) []contract.CapabilitySpec {
	base := func(id, title, desc, in, out, example string, h func(ctx context.Context, c *contract.Call) (*contract.Result, error)) contract.CapabilitySpec {
		return contract.CapabilitySpec{
			ID: id, Scope: contract.ScopePlatform, Kind: contract.KindQuery, Verb: contract.VerbOther,
			Title: title, Description: desc, Input: json.RawMessage(in), Output: json.RawMessage(out),
			Examples: []contract.Example{{Title: title, Input: json.RawMessage(example)}},
			Risk:     contract.RiskLow, Confirm: contract.ConfirmNone,
			Tier: contract.TierExtended, Expose: contract.Exposure{UI: true}, Source: contract.SourceStatic, Handler: h,
		}
	}
	status := base("platform.bot.channel.connection.status", "机器人渠道连接状态",
		"读取一个机器人在企业微信、飞书、钉钉渠道的连接状态（已连接 / 连接中 / 出错原因），以及是否有实例在维持连接。",
		`{"type":"object","properties":{"botId":{"type":"string","format":"uuid"}},"required":["botId"],"additionalProperties":false}`,
		`{"type":"object","properties":{"channels":{"type":"array","items":`+statusSchema+`}},"required":["channels"]}`,
		`{"botId":"0190a3c8-1d2e-7c3f-8a4b-5c6d7e8f9a0b"}`,
		func(ctx context.Context, c *contract.Call) (*contract.Result, error) {
			var in struct {
				BotID string `json:"botId"`
			}
			id, err := decodeID(c, &in, func() string { return in.BotID })
			if err != nil {
				return nil, err
			}
			rows, err := reader.Statuses(ctx, id)
			if err != nil {
				return nil, contract.Wrap(contract.CodeInternal, err, "读取渠道状态失败")
			}
			for i := range rows { // 本实例维持的连接用内存里的最新状态
				if ok, st, msg := mgr.Running(rows[i].ID); ok && st != "" {
					rows[i].Status, rows[i].LastError, rows[i].Running = st, msg, true
				}
			}
			return &contract.Result{Value: map[string]any{"channels": rows}}, nil
		})
	test := base("platform.bot.channel.connection.test", "测试机器人渠道连接",
		"立即用当前配置连接一次企业微信、飞书或钉钉，最多等 10 秒，返回是否连上以及出错原因（不改动任何配置）。",
		`{"type":"object","properties":{"channelId":{"type":"string","format":"uuid"}},"required":["channelId"],"additionalProperties":false}`,
		`{"type":"object","properties":{"ok":{"type":"boolean"},"status":{"type":"string"},"message":{"type":"string"}},"required":["ok","status","message"]}`,
		`{"channelId":"0190a3c8-1d2e-7c3f-8a4b-5c6d7e8f9a0c"}`,
		func(ctx context.Context, c *contract.Call) (*contract.Result, error) {
			var in struct {
				ChannelID string `json:"channelId"`
			}
			id, err := decodeID(c, &in, func() string { return in.ChannelID })
			if err != nil {
				return nil, err
			}
			return &contract.Result{Value: mgr.Test(ctx, id)}, nil
		})
	return []contract.CapabilitySpec{status, test}
}

func decodeID(c *contract.Call, v any, get func() string) (uuid.UUID, error) {
	if err := json.Unmarshal(c.Args, v); err != nil {
		return uuid.Nil, contract.Wrap(contract.CodeInvalidInput, err, "参数格式错误")
	}
	id, err := uuid.Parse(get())
	if err != nil {
		return uuid.Nil, contract.Wrap(contract.CodeInvalidInput, err, "ID 格式错误")
	}
	return id, nil
}
