package assistant

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// purposeSettings 记录每次读取设置时上下文中的用途（多模型按用途选用，ADR-279）。
type purposeSettings struct {
	s        Settings
	purposes []string
}

func (p *purposeSettings) AssistantSettings(ctx context.Context) (Settings, error) {
	p.purposes = append(p.purposes, ModelPurposeFrom(ctx))
	return p.s, nil
}

func TestModelPurposeContext(t *testing.T) {
	ctx := context.Background()
	assert.Empty(t, ModelPurposeFrom(ctx))
	assert.Empty(t, ModelKeyFrom(ctx))
	ctx = WithModelPurpose(ctx, PurposeRoutine)
	ctx = WithModelKey(ctx, "m1")
	assert.Equal(t, PurposeRoutine, ModelPurposeFrom(ctx))
	assert.Equal(t, "m1", ModelKeyFrom(ctx))
}

// 构建助手读取设置时带上用途：应用构建 = build，数据问答 = data。
func TestChatReadsSettingsWithPurpose(t *testing.T) {
	h := newHarness(t, textReply("好的"))
	ps := &purposeSettings{s: Settings{Provider: ProviderAnthropic, BaseURL: h.model.srv.URL, APIKey: "k", MaxTokensPerDay: 1_000_000}}
	h.svc.opts.Settings = ps
	_, err := h.chat(t, ChatInput{Message: "看看客户对象"})
	require.NoError(t, err)
	require.NotEmpty(t, ps.purposes)
	assert.Equal(t, PurposeBuild, ps.purposes[0])

	h2 := newHarness(t, textReply("本月 3 条"))
	ps2 := &purposeSettings{s: ps.s}
	ps2.s.BaseURL = h2.model.srv.URL
	h2.svc.opts.Settings = ps2
	_, err = h2.chat(t, ChatInput{Message: "本月有几条", Mode: ModeData})
	require.NoError(t, err)
	require.NotEmpty(t, ps2.purposes)
	assert.Equal(t, PurposeData, ps2.purposes[0])
}
