package platform

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 模型渠道（ADR-491，第 21.15 节）：渠道保存接入方式（协议、地址、密钥），模型挂在渠道下只保存模型名与参数。
// 默认渠道（DefaultAIChannelKey）是 assistant.provider / base_url / api_key 设置，默认模型始终在默认渠道；
// 其他渠道存 platform.ai_channel，密钥与默认渠道同一加密用途（密文可在两者之间原样搬移）。

// DefaultAIChannelKey 是默认渠道的 key（不在 ai_channel 表中）。
const DefaultAIChannelKey = "default"

const maxAIChannels = 20

type aiChannel struct {
	Key       string
	Title     string
	Provider  string
	BaseURL   string
	KeyCipher string
	Models    int
}

// defaultAIChannelTx 读取默认渠道（assistant.* 设置）。
func defaultAIChannelTx(ctx context.Context, tx pgx.Tx) (*aiChannel, error) {
	c := &aiChannel{Key: DefaultAIChannelKey}
	for key, dst := range map[string]*string{settingAssistantProvider: &c.Provider, settingAssistantBaseURL: &c.BaseURL,
		settingAssistantAPIKey: &c.KeyCipher} {
		v, err := settingStr(ctx, tx, key)
		if err != nil {
			return nil, err
		}
		*dst = v
	}
	return c, nil
}

// getAIChannelTx 读取渠道；默认渠道读设置；不存在返回 nil。
func getAIChannelTx(ctx context.Context, tx pgx.Tx, key string) (*aiChannel, error) {
	if key == DefaultAIChannelKey {
		return defaultAIChannelTx(ctx, tx)
	}
	var c aiChannel
	err := tx.QueryRow(ctx, aiModelQ("channel_get"), key).Scan(&c.Key, &c.Title, &c.Provider, &c.BaseURL, &c.KeyCipher)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("读取渠道 %s: %w", key, err)
	}
	return &c, nil
}

// listAIChannelsTx 返回默认渠道（第一个）与其他渠道，各带其下模型数（默认渠道含默认模型）。
func listAIChannelsTx(ctx context.Context, tx pgx.Tx) ([]*aiChannel, error) {
	def, err := defaultAIChannelTx(ctx, tx)
	if err != nil {
		return nil, err
	}
	var n int
	if err := tx.QueryRow(ctx, aiModelQ("default_channel_models")).Scan(&n); err != nil {
		return nil, fmt.Errorf("统计默认渠道模型: %w", err)
	}
	def.Models = n + 1
	out := []*aiChannel{def}
	rows, err := tx.Query(ctx, aiModelQ("channel_list"))
	if err != nil {
		return nil, fmt.Errorf("读取渠道列表: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var c aiChannel
		if err := rows.Scan(&c.Key, &c.Title, &c.Provider, &c.BaseURL, &c.KeyCipher, &c.Models); err != nil {
			return nil, fmt.Errorf("读取渠道列表: %w", err)
		}
		out = append(out, &c)
	}
	return out, rows.Err()
}

func aiChannelView(c *aiChannel) map[string]any {
	return map[string]any{"key": c.Key, "title": c.Title, "provider": c.Provider, "baseUrl": c.BaseURL,
		"apiKeySet": c.KeyCipher != "", "isDefault": c.Key == DefaultAIChannelKey, "models": c.Models}
}

const aiChannelViewSchema = `{"type":"object","properties":{"key":{"type":"string"},"title":{"type":"string"},` +
	`"provider":{"type":"string"},"baseUrl":{"type":"string"},"apiKeySet":{"type":"boolean"},` +
	`"isDefault":{"type":"boolean","description":"默认渠道（assistant.* 设置，默认模型所在）"},` +
	`"models":{"type":"integer","description":"渠道下的模型数"}},"required":["key","provider","baseUrl","isDefault"]}`

// channelTitleOf 是自动建渠道时的名称：地址的主机名（最长 40 字）。
func channelTitleOf(baseURL string) string {
	u, err := url.Parse(baseURL)
	if err != nil {
		return ""
	}
	h := u.Hostname()
	if r := []rune(h); len(r) > maxAIModelTitle {
		h = string(r[:maxAIModelTitle])
	}
	return h
}

// newChannelKey 生成渠道 key（c + 8 位）。
func (s *Service) newChannelKey() string {
	id := strings.ReplaceAll(s.d.NewID().String(), "-", "")
	return "c" + id[len(id)-8:]
}

// validateChannelConn 校验渠道的协议与地址（与默认模型设置同一规则）。
func validateChannelConn(provider, baseURL string) *contract.Error {
	if _, msg := validateAssistantSetting(settingAssistantProvider, provider); msg != "" {
		return validation("provider", reasonInvalid, msg)
	}
	if _, msg := validateAssistantSetting(settingAssistantBaseURL, baseURL); msg != "" {
		return validation("baseUrl", reasonInvalid, msg)
	}
	return nil
}

// encryptModelKey 以默认模型同一用途加密 API Key；空串返回空串。
func (s *Service) encryptModelKey(apiKey string) (string, error) {
	if apiKey == "" {
		return "", nil
	}
	if s.d.EncryptSecret == nil {
		return "", contract.Errorf(contract.CodeUnavailable, "密钥加密服务未启用")
	}
	enc, err := s.d.EncryptSecret(aiModelSecretPurpose, apiKey)
	if err != nil {
		return "", fmt.Errorf("加密模型 API Key: %w", err)
	}
	return enc, nil
}

// insertAIChannelTx 新建渠道（数量上限内），返回 key。
func (s *Service) insertAIChannelTx(ctx context.Context, tx pgx.Tx, c *contract.Call, title, provider, baseURL, cipher string) (string, error) {
	var n int
	if err := tx.QueryRow(ctx, aiModelQ("channel_count")).Scan(&n); err != nil {
		return "", err
	}
	if n >= maxAIChannels {
		return "", validation("key", reasonInvalid, fmt.Sprintf("最多添加 %d 个渠道", maxAIChannels))
	}
	key := s.newChannelKey()
	if _, err := tx.Exec(ctx, aiModelQ("channel_insert"), key, title, provider, baseURL, cipher, c.Principal.UserID, s.d.Now()); err != nil {
		return "", fmt.Errorf("新增渠道: %w", err)
	}
	return key, nil
}

func (s *Service) aiChannelSpecs() []contract.CapabilitySpec {
	keyS := `{"type":"string","pattern":"^[a-z][a-z0-9_-]{0,31}$"}`
	saveIn := prop("key", keyS) + "," + prop("title", `{"type":"string","maxLength":40}`) + "," +
		prop("provider", `{"type":"string","enum":["openai_compatible","anthropic"]}`) + "," +
		prop("baseUrl", `{"type":"string","maxLength":500}`) + "," +
		prop("apiKey", `{"type":"string","minLength":1,"maxLength":4096}`)
	save := mutationSpec("platform.ai_channel.save", "保存模型渠道",
		"新增（不给 key）或修改（给 key）一个模型渠道：接入协议、服务地址与 API Key；渠道下的模型都用这套接入方式。新增时 apiKey 必填，修改时省略 apiKey 保留原密钥。密钥加密保存、永不回显。默认渠道请用 platform.settings.update 修改 assistant.*。",
		contract.RiskMedium, false, saveIn, aiChannelViewSchema, []string{"provider", "baseUrl"}, s.aiChannelSave,
		ex("新增渠道", `{"title":"阿里云百炼","provider":"openai_compatible","baseUrl":"https://dashscope.aliyuncs.com/compatible-mode/v1","apiKey":"sk-..."}`, ""))
	save.SecretInput = []string{"apiKey"}
	uiOnly(&save)
	del := mutationSpec("platform.ai_channel.delete", "删除模型渠道",
		"删除一个没有模型的渠道（先删除或移走渠道下的模型）。默认渠道不能删除。",
		contract.RiskMedium, true, prop("key", keyS), outSchema(prop("key", `{"type":"string"}`), "key"), []string{"key"}, s.aiChannelDelete,
		ex("删除渠道", `{"key":"c0a1b2c3e"}`, ""))
	uiOnly(&del)
	return []contract.CapabilitySpec{save, del}
}

func (s *Service) aiChannelSave(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		Key      string `json:"key"`
		Title    string `json:"title"`
		Provider string `json:"provider"`
		BaseURL  string `json:"baseUrl"`
		APIKey   string `json:"apiKey"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	in.Title, in.BaseURL, in.APIKey = strings.TrimSpace(in.Title), strings.TrimSpace(in.BaseURL), strings.TrimSpace(in.APIKey)
	if in.Key == DefaultAIChannelKey {
		return nil, validation("key", reasonInvalid, "默认渠道请在默认模型的接入设置中修改")
	}
	if e := validateChannelConn(in.Provider, in.BaseURL); e != nil {
		return nil, e
	}
	if len([]rune(in.Title)) > maxAIModelTitle {
		return nil, validation("title", reasonInvalid, "名称最长 40 个字")
	}
	if in.Key == "" && in.APIKey == "" {
		return nil, validation("apiKey", reasonRequired, "新增渠道需要填写 API Key")
	}
	cipher, err := s.encryptModelKey(in.APIKey)
	if err != nil {
		return nil, err
	}
	audit := map[string]any{"key": in.Key, "title": in.Title, "provider": in.Provider, "baseUrl": in.BaseURL}
	if cipher != "" {
		audit["apiKey"] = maskedValue
	}
	logArgs, _ := json.Marshal(audit)
	var view map[string]any
	res, err := s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		key := in.Key
		if key == "" {
			if key, err = s.insertAIChannelTx(ctx, tx, c, in.Title, in.Provider, in.BaseURL, cipher); err != nil {
				return nil, err
			}
		} else {
			tag, err := tx.Exec(ctx, aiModelQ("channel_update"), key, in.Title, in.Provider, in.BaseURL, cipher, c.Principal.UserID, s.d.Now())
			if err != nil {
				return nil, fmt.Errorf("修改渠道: %w", err)
			}
			if tag.RowsAffected() == 0 {
				return nil, contract.Errorf(contract.CodeNotFound, "渠道 %s 不存在或已删除", key)
			}
		}
		ch, err := getAIChannelTx(ctx, tx, key)
		if err != nil {
			return nil, err
		}
		if err := tx.QueryRow(ctx, aiModelQ("channel_models"), key).Scan(&ch.Models); err != nil {
			return nil, err
		}
		view = aiChannelView(ch)
		sum := map[string]any{"key": key, "baseUrl": in.BaseURL}
		return &outcome{Value: view, Ident: sum, Summary: sum, AuditArgs: logArgs}, nil
	})
	if err != nil || res != nil {
		return res, err
	}
	return result(view), nil
}

func (s *Service) aiChannelDelete(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		Key string `json:"key"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	if in.Key == DefaultAIChannelKey {
		return nil, validation("key", reasonInvalid, "默认渠道不能删除")
	}
	return s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		ch, err := getAIChannelTx(ctx, tx, in.Key)
		if err != nil {
			return nil, err
		}
		if ch == nil {
			return nil, contract.Errorf(contract.CodeNotFound, "渠道 %s 不存在或已删除", in.Key)
		}
		var n int
		if err := tx.QueryRow(ctx, aiModelQ("channel_models"), in.Key).Scan(&n); err != nil {
			return nil, err
		}
		if n > 0 {
			return nil, validation("key", reasonInvalid, fmt.Sprintf("渠道下还有 %d 个模型，请先删除这些模型", n))
		}
		if _, err := tx.Exec(ctx, aiModelQ("channel_delete"), in.Key); err != nil {
			return nil, fmt.Errorf("删除渠道: %w", err)
		}
		out := map[string]any{"key": in.Key}
		return &outcome{Value: out, Summary: map[string]any{"key": in.Key, "baseUrl": ch.BaseURL}}, nil
	})
}
