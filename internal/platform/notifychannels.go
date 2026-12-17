package platform

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"slices"

	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/store"
)

// SettingNotifyChannels 是通知渠道设置（企业微信、钉钉、飞书机器人 Webhook，第 1 章、第 15.1.2 节）。
// 值为数组 [{name, type, url, secret?, kinds?}]；secret（钉钉、飞书加签密钥）以信封加密保存，读取时为 "***"；
// 更新时 secret 为 "***" 表示沿用同名渠道已保存的密钥。
const SettingNotifyChannels = "notify.channels"

// notifyChannelPurpose 是渠道密钥的加密用途。
const notifyChannelPurpose = "notify_channel"

var (
	notifyChannelTypes = []string{"wecom", "dingtalk", "feishu"}
	notifyKinds        = []string{"approval", "mention", "automation", "system"}
)

// NotifyChannelConfig 是一个通知渠道；NotifyChannels 返回时 Secret 已解密。
type NotifyChannelConfig struct {
	Name   string   `json:"name"`
	Type   string   `json:"type"`
	URL    string   `json:"url"`
	Secret string   `json:"secret,omitempty"`
	Kinds  []string `json:"kinds,omitempty"`
}

// parseNotifyChannels 解析并校验 notify.channels。
func parseNotifyChannels(raw json.RawMessage) ([]NotifyChannelConfig, error) {
	var chs []NotifyChannelConfig
	if err := json.Unmarshal(raw, &chs); err != nil {
		return nil, errors.New("必须是渠道数组 [{name, type, url, secret?, kinds?}]")
	}
	seen := map[string]bool{}
	for i, c := range chs {
		if c.Name == "" || len([]rune(c.Name)) > 64 {
			return nil, fmt.Errorf("第 %d 个渠道的 name 必须是 1–64 个字符", i+1)
		}
		if seen[c.Name] {
			return nil, fmt.Errorf("渠道名 %s 重复", c.Name)
		}
		seen[c.Name] = true
		if !slices.Contains(notifyChannelTypes, c.Type) {
			return nil, fmt.Errorf("渠道 %s 的 type 必须是 wecom、dingtalk 或 feishu", c.Name)
		}
		if u, err := url.Parse(c.URL); err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
			return nil, fmt.Errorf("渠道 %s 的 url 必须是 http(s) 绝对地址", c.Name)
		}
		for _, k := range c.Kinds {
			if !slices.Contains(notifyKinds, k) {
				return nil, fmt.Errorf("渠道 %s 的 kinds 只能包含 approval、mention、automation、system", c.Name)
			}
		}
	}
	return chs, nil
}

// maskNotifyChannels 把已保存值中的密钥替换为 "***"（settings.get）。
func maskNotifyChannels(raw json.RawMessage) any {
	var chs []NotifyChannelConfig
	if json.Unmarshal(raw, &chs) != nil {
		return raw
	}
	for i := range chs {
		if chs[i].Secret != "" {
			chs[i].Secret = maskedValue
		}
	}
	return chs
}

// updateNotifyChannels 是 settings.update 对 notify.channels 的处理：校验、加密密钥，响应与审计中密钥为 "***"。
func (s *Service) updateNotifyChannels(ctx context.Context, c *contract.Call, raw json.RawMessage) (*contract.Result, error) {
	chs, err := parseNotifyChannels(raw)
	if err != nil {
		return nil, validation("value", reasonInvalid, SettingNotifyChannels+" "+err.Error())
	}
	needEnc := slices.ContainsFunc(chs, func(c NotifyChannelConfig) bool { return c.Secret != "" && c.Secret != maskedValue })
	if needEnc && s.d.EncryptSecret == nil {
		return nil, contract.Errorf(contract.CodeUnavailable, "密钥加密服务未启用")
	}
	shown := maskNotifyChannels(raw)
	auditArgs, _ := json.Marshal(map[string]any{"key": SettingNotifyChannels, "value": shown})
	return s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		prev := map[string]string{}
		if old, err := store.GetSetting(ctx, tx, SettingNotifyChannels); err == nil {
			var olds []NotifyChannelConfig
			_ = json.Unmarshal(old, &olds)
			for _, o := range olds {
				prev[o.Name] = o.Secret
			}
		} else if !errors.Is(err, store.ErrNotFound) {
			return nil, err
		}
		for i := range chs {
			switch sec := chs[i].Secret; {
			case sec == maskedValue:
				chs[i].Secret = prev[chs[i].Name]
			case sec != "":
				enc, err := s.d.EncryptSecret(notifyChannelPurpose, sec)
				if err != nil {
					return nil, fmt.Errorf("加密渠道 %s 的密钥: %w", chs[i].Name, err)
				}
				chs[i].Secret = enc
			}
		}
		if err := store.PutSetting(ctx, tx, SettingNotifyChannels, chs, c.Principal.UserID.String(), s.d.Now()); err != nil {
			return nil, err
		}
		return &outcome{Value: map[string]any{"key": SettingNotifyChannels, "value": shown},
			Ident: map[string]any{"key": SettingNotifyChannels}, AuditArgs: auditArgs}, nil
	})
}

// NotifyChannels 返回已配置的通知渠道（密钥已解密），供流程引擎推送通知（workflow.ChannelSource，由 cmd/zeokeel 适配）。
func (s *Service) NotifyChannels(ctx context.Context) ([]NotifyChannelConfig, error) {
	var raw json.RawMessage
	err := s.platformRead(ctx, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		raw, err = store.GetSetting(ctx, tx, SettingNotifyChannels)
		if errors.Is(err, store.ErrNotFound) {
			raw, err = nil, nil
		}
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("读取通知渠道: %w", err)
	}
	if len(raw) == 0 || string(raw) == "null" {
		return nil, nil
	}
	var chs []NotifyChannelConfig
	if err := json.Unmarshal(raw, &chs); err != nil {
		return nil, fmt.Errorf("解析通知渠道: %w", err)
	}
	for i := range chs {
		if chs[i].Secret == "" {
			continue
		}
		if s.d.DecryptSecret == nil {
			return nil, contract.Errorf(contract.CodeUnavailable, "密钥解密服务未启用")
		}
		if chs[i].Secret, err = s.d.DecryptSecret(chs[i].Secret); err != nil {
			return nil, fmt.Errorf("解密渠道 %s 的密钥: %w", chs[i].Name, err)
		}
	}
	return chs, nil
}

// SentNotification 是 platform.notification.send 写入的一条站内通知（按渠道推送一次，而不是每个接收人一次）。
type SentNotification struct {
	ID    string // 去重键（本次发送的标识）
	App   string
	Kind  string
	Title string
	Body  string
}

// ChannelPusher 在写入站内通知的同一事务中入队渠道推送（workflow 实现，cmd/zeokeel 注入，第 3.3 节）。
type ChannelPusher interface {
	PushToChannels(ctx context.Context, tx pgx.Tx, n SentNotification) error
}
