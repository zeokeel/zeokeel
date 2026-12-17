package data

import (
	"bytes"
	"testing"

	"github.com/zeokeel/zeokeel/internal/crypto"
	"github.com/zeokeel/zeokeel/internal/data/model"
	"github.com/zeokeel/zeokeel/internal/data/sensitive"
)

// 流转审批保存的记录快照中加密字段为 "***"（第 5.5.10 节）。
func TestEncryptedFieldApprovalSnapshotMasked(t *testing.T) {
	e := newTestEnv(t)
	appr := &recordingApprovals{}
	e.svc.d.Approvals = appr
	kr := crypto.NewKeyring()
	if err := kr.Add(sensitive.DataKeyID(e.key), bytes.Repeat([]byte{6}, crypto.KeySize)); err != nil {
		t.Fatal(err)
	}
	signer, _ := crypto.NewSigner(bytes.Repeat([]byte{8}, crypto.KeySize))
	codec, err := sensitive.NewCodec(e.key, kr, signer)
	if err != nil {
		t.Fatal(err)
	}
	deal := e.app.Object("deal")
	deal.Fields = append(deal.Fields, &model.Field{ID: encPhoneID, Name: "phone", Title: "电话", Type: model.TypePhone,
		Sensitive: true, Encrypted: true, Crypto: codec})
	deal.CreateInput, deal.UpdateInput = createSchema(deal), updateSchema(deal)
	bcol, _ := sensitive.BlindIndexColumn(encPhoneID)
	e.owner(t, `ALTER TABLE app_`+e.key+`.deal ADD COLUMN phone text, ADD COLUMN `+bcol+` bytea`)

	d := e.seed(t, "deal", salesA, rec{"name": "d", "stage": "quoting", "amount": "5000"}).String()
	e.mustInvoke(t, salesA, "deal", "update", `{"id":"`+d+`","row_version":1,"phone":"13800000000"}`)
	res := e.mustInvoke(t, salesA, "deal", "win", `{"id":"`+d+`","row_version":2,"reason":"大单"}`)
	if res["status"] != "pending_approval" || len(appr.started) != 1 {
		t.Fatalf("应进入审批：%v %d", res, len(appr.started))
	}
	if got := appr.started[0].Record["phone"]; got != "***" {
		t.Fatalf("审批快照 phone = %v", got)
	}
	if appr.started[0].Record["name"] != "d" {
		t.Fatalf("其他字段应保留：%v", appr.started[0].Record)
	}
}
