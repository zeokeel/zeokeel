package imbot

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPBFrame_EncodeKnownBytes(t *testing.T) {
	f := FeishuFrame{SeqID: 1, LogID: 2, Service: 3, Method: 1, Headers: []FeishuHeader{{"type", "event"}}, Payload: []byte("{}")}
	want := []byte{0x08, 0x01, 0x10, 0x02, 0x18, 0x03, 0x20, 0x01,
		0x2a, 0x0d, 0x0a, 0x04, 't', 'y', 'p', 'e', 0x12, 0x05, 'e', 'v', 'e', 'n', 't',
		0x42, 0x02, '{', '}'}
	assert.Equal(t, want, f.Marshal())
}

func TestPBFrame_RequiredZeroFieldsWritten(t *testing.T) {
	// 必填字段（SeqID、LogID、service、method）即使为 0 也写出（与官方 gogo 生成代码一致）。
	assert.Equal(t, []byte{0x08, 0x00, 0x10, 0x00, 0x18, 0x00, 0x20, 0x00}, FeishuFrame{}.Marshal())
}

func TestPBFrame_RoundTrip(t *testing.T) {
	f := FeishuFrame{SeqID: 1 << 40, LogID: 99, Service: 1234567, Method: 0,
		Headers:         []FeishuHeader{{"type", "ping"}, {"message_id", "abc"}, {"sum", "1"}},
		PayloadEncoding: "gzip", PayloadType: "json", Payload: []byte("中文 payload"), LogIDNew: "L1"}
	var g FeishuFrame
	require.NoError(t, g.Unmarshal(f.Marshal()))
	assert.Equal(t, f, g)
	assert.Equal(t, "abc", g.Header("message_id"))
	assert.Equal(t, "", g.Header("missing"))
}

func TestPBFrame_NegativeServiceAndUnknownFields(t *testing.T) {
	f := FeishuFrame{Service: -5, Method: 1}
	b := f.Marshal()
	// 追加未知字段：field 15 varint、field 16 length-delimited、field 17 fixed32、field 18 fixed64。
	b = append(b, 0x78, 0x07, 0x82, 0x01, 0x02, 'x', 'y', 0x8d, 0x01, 1, 2, 3, 4, 0x91, 0x01, 1, 2, 3, 4, 5, 6, 7, 8)
	var g FeishuFrame
	require.NoError(t, g.Unmarshal(b))
	assert.Equal(t, int32(-5), g.Service)
	assert.Equal(t, int32(1), g.Method)
}

func TestPBFrame_Truncated(t *testing.T) {
	b := FeishuFrame{Payload: []byte("hello")}.Marshal()
	var g FeishuFrame
	assert.Error(t, g.Unmarshal(b[:len(b)-2]))
	assert.Error(t, g.Unmarshal([]byte{0x08}))
	assert.Error(t, g.Unmarshal([]byte{0x08, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0x01}))
}
