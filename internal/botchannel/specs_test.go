package botchannel

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zeokeel/zeokeel/internal/contract"
)

type fakeStatusReader struct {
	rows []ChannelStatus
	bot  uuid.UUID
}

func (f *fakeStatusReader) Statuses(_ context.Context, bot uuid.UUID) ([]ChannelStatus, error) {
	f.bot = bot
	return f.rows, nil
}

func specByID(t *testing.T, specs []contract.CapabilitySpec, id string) contract.CapabilitySpec {
	t.Helper()
	for _, s := range specs {
		if s.ID == id {
			return s
		}
	}
	t.Fatalf("没有能力 %s", id)
	return contract.CapabilitySpec{}
}

func TestSpecs_StatusAndTest(t *testing.T) {
	e := newEnv(t, streamingAnswer(), Options{TestTimeout: 2 * time.Second}, nil)
	ch := channel(KindDingTalk)
	e.src.set(ch)
	e.creds.put(ch.ID, Credentials{AppID: "ding1", AppSecret: "dsec"})
	at := time.Unix(200, 0).UTC()
	reader := &fakeStatusReader{rows: []ChannelStatus{{ID: ch.ID, Kind: KindDingTalk, Enabled: true, Status: StatusError, LastError: "旧错误", StatusAt: &at}}}
	specs := Specs(e.mgr, reader)
	require.Len(t, specs, 2)
	for _, s := range specs {
		assert.Equal(t, contract.ScopePlatform, s.Scope)
		assert.Equal(t, contract.KindQuery, s.Kind)
		assert.True(t, s.Expose.UI)
		assert.False(t, s.Expose.MCP, "只给管理界面用")
		assert.True(t, json.Valid(s.Input))
		assert.True(t, json.Valid(s.Output))
	}

	st := specByID(t, specs, "platform.bot.channel.connection.status")
	bot := uuid.New()
	res, err := st.Handler(context.Background(), &contract.Call{Args: json.RawMessage(`{"botId":"` + bot.String() + `"}`)})
	require.NoError(t, err)
	assert.Equal(t, bot, reader.bot)
	out := res.Value.(map[string]any)["channels"].([]ChannelStatus)
	require.Len(t, out, 1)
	assert.Equal(t, "旧错误", out[0].LastError)

	_, err = st.Handler(context.Background(), &contract.Call{Args: json.RawMessage(`{"botId":"x"}`)})
	var ce *contract.Error
	require.ErrorAs(t, err, &ce)
	assert.Equal(t, contract.CodeInvalidInput, ce.Code)

	tst := specByID(t, specs, "platform.bot.channel.connection.test")
	res, err = tst.Handler(context.Background(), &contract.Call{Args: json.RawMessage(`{"channelId":"` + ch.ID.String() + `"}`)})
	require.NoError(t, err)
	tr := res.Value.(TestResult)
	assert.True(t, tr.OK, "%+v", tr)
	assert.Equal(t, StatusConnected, tr.Status)
}
