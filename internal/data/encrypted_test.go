package data

import (
	"testing"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/data/model"
)

func TestSealedPayloadWithoutCrypto(t *testing.T) {
	o := &model.Object{Name: "c", Fields: []*model.Field{{ID: "fld_01JF8Z6X3T8ZK4MNT9Q2W7C0P1", Name: "phone", Type: model.TypePhone, Encrypted: true}}}
	_, _, err := sealedPayload(o, []string{"phone"}, map[string]any{"phone": "1"})
	if ce := contract.AsError(err); err == nil || ce.Code != contract.CodeInternal {
		t.Fatalf("未配置密钥时应为 internal：%v", err)
	}
}

func TestSealedPayloadPlainUnchanged(t *testing.T) {
	o := &model.Object{Name: "c", Fields: []*model.Field{{ID: "fld_01JF8Z6X3T8ZK4MNT9Q2W7C0P2", Name: "name", Type: model.TypeText}}}
	cols, payload, err := sealedPayload(o, []string{"name"}, map[string]any{"name": "甲"})
	if err != nil || len(cols) != 1 || string(payload) != `{"name":"甲"}` {
		t.Fatalf("无加密字段时不应改变：%v %s %v", cols, payload, err)
	}
}

// 事件 outbox 的 record 中加密字段一律为 "***"（null 保持 null），不修改原记录（第 5.5.10 节）。
func TestMaskEncryptedRecord(t *testing.T) {
	o := &model.Object{Name: "c", Fields: []*model.Field{
		{ID: "fld_01JF8Z6X3T8ZK4MNT9Q2W7C0P3", Name: "phone", Type: model.TypePhone, Encrypted: true},
		{ID: "fld_01JF8Z6X3T8ZK4MNT9Q2W7C0P4", Name: "mail", Type: model.TypeEmail, Encrypted: true},
		{ID: "fld_01JF8Z6X3T8ZK4MNT9Q2W7C0P5", Name: "name", Type: model.TypeText},
	}}
	rec := map[string]any{"phone": "137", "mail": nil, "name": "甲"}
	got := maskEncrypted(o, rec)
	if got["phone"] != "***" || got["mail"] != nil || got["name"] != "甲" {
		t.Fatalf("掩码 = %v", got)
	}
	if rec["phone"] != "137" {
		t.Fatal("不得修改原记录")
	}
	if maskEncrypted(o, nil) != nil {
		t.Fatal("nil 记录应保持 nil")
	}
	plain := &model.Object{Name: "p", Fields: []*model.Field{o.Fields[2]}}
	if r := map[string]any{"name": "甲"}; maskEncrypted(plain, r)["name"] != "甲" {
		t.Fatal("无加密字段不变")
	}
}
