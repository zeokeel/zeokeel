package data

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/crypto"
	"github.com/zeokeel/zeokeel/internal/data/model"
	"github.com/zeokeel/zeokeel/internal/data/sensitive"
)

const encPhoneID = "fld_01JF8Z6X3T8ZK4MNT9Q2W7C0P1"

// TestEncryptedFieldEndToEnd：写入加密、等值查询经盲索引、读取解密、历史掩码（第 5.5.10 节）。
func TestEncryptedFieldEndToEnd(t *testing.T) {
	e := newTestEnv(t)
	codec, bcol := withEncryptedPhone(t, e)
	encryptedEndToEnd(t, e, codec, bcol)
}

// withEncryptedPhone 给 customer 增加加密字段 phone（含列与盲索引列），返回编解码器与盲索引列名。
func withEncryptedPhone(t *testing.T, e *testEnv) (*sensitive.Codec, string) {
	t.Helper()
	kr := crypto.NewKeyring()
	if err := kr.Add(sensitive.DataKeyID(e.key), bytes.Repeat([]byte{6}, crypto.KeySize)); err != nil {
		t.Fatal(err)
	}
	signer, _ := crypto.NewSigner(bytes.Repeat([]byte{8}, crypto.KeySize))
	codec, err := sensitive.NewCodec(e.key, kr, signer)
	if err != nil {
		t.Fatal(err)
	}
	cust := e.app.Object("customer")
	cust.Fields = append(cust.Fields, &model.Field{ID: encPhoneID, Name: "phone", Title: "电话", Type: model.TypePhone,
		Sensitive: true, Encrypted: true, Crypto: codec})
	cust.CreateInput, cust.UpdateInput = createSchema(cust), updateSchema(cust)
	bcol, _ := sensitive.BlindIndexColumn(encPhoneID)
	e.owner(t, `ALTER TABLE app_`+e.key+`.customer ADD COLUMN phone text, ADD COLUMN `+bcol+` bytea`)
	return codec, bcol
}

func encryptedEndToEnd(t *testing.T, e *testEnv, codec *sensitive.Codec, bcol string) {

	created := e.mustInvoke(t, adminUser, "customer", "create", `{"name":"甲","phone":"13800000000"}`)
	id := created["id"].(string)
	if got := e.mustInvoke(t, adminUser, "customer", "get", `{"id":"`+id+`"}`); got["phone"] != "13800000000" {
		t.Fatalf("get 应返回明文：%v", got)
	}
	e.mustInvoke(t, adminUser, "customer", "create", `{"name":"乙","phone":"13900000000"}`)
	e.mustInvoke(t, adminUser, "customer", "create", `{"name":"丙"}`)

	raw := func() (string, []byte) {
		var ct *string
		var bi []byte
		e.migrator(t, func(ctx context.Context, tx pgx.Tx) error {
			return tx.QueryRow(ctx, `SELECT phone, `+bcol+` FROM app_`+e.key+`.customer WHERE id = $1`, id).Scan(&ct, &bi)
		})
		if ct == nil {
			t.Fatal("密文列为空")
		}
		return *ct, bi
	}
	ct, bi := raw()
	if !strings.HasPrefix(ct, "v1:"+sensitive.DataKeyID(e.key)+":") || strings.Contains(ct, "13800000000") {
		t.Fatalf("列中应只有密文：%s", ct)
	}
	if !bytes.Equal(bi, codec.BlindIndex(encPhoneID, "13800000000")) {
		t.Fatal("盲索引列不对")
	}

	items := func(filter string) []any {
		t.Helper()
		page := e.mustInvoke(t, adminUser, "customer", "query", `{"filter":`+filter+`}`)
		return page["items"].([]any)
	}
	got := items(`{"field":"phone","op":"eq","value":"13800000000"}`)
	if len(got) != 1 || got[0].(map[string]any)["phone"] != "13800000000" || got[0].(map[string]any)["name"] != "甲" {
		t.Fatalf("等值查询结果：%v", got)
	}
	if got := items(`{"field":"phone","op":"in","value":["13800000000","13900000000"]}`); len(got) != 2 {
		t.Fatalf("in 查询结果：%v", got)
	}
	if got := items(`{"field":"phone","op":"ne","value":"13800000000"}`); len(got) != 2 {
		t.Fatalf("ne 应包含 null：%v", got)
	}
	if got := items(`{"field":"phone","op":"eq","value":"1380000000"}`); len(got) != 0 {
		t.Fatalf("不应匹配：%v", got)
	}
	_, err := e.invoke(t, adminUser, "customer", "query", `{"filter":{"field":"phone","op":"contains","value":"138"}}`)
	if codeOf(err) != contract.CodeInvalidInput {
		t.Fatalf("contains 应为 invalid_input：%v", err)
	}
	_, err = e.invoke(t, adminUser, "customer", "query", `{"sort":[{"field":"phone"}]}`)
	if codeOf(err) != contract.CodeInvalidInput {
		t.Fatalf("排序应为 invalid_input：%v", err)
	}

	cur := e.mustInvoke(t, adminUser, "customer", "get", `{"id":"`+id+`"}`)
	e.mustInvoke(t, adminUser, "customer", "update",
		`{"id":"`+id+`","row_version":`+jsonNum(cur["row_version"])+`,"phone":"13700000000"}`)
	if _, bi := raw(); !bytes.Equal(bi, codec.BlindIndex(encPhoneID, "13700000000")) {
		t.Fatal("更新后盲索引应随之更新")
	}
	if got := items(`{"field":"phone","op":"eq","value":"13700000000"}`); len(got) != 1 {
		t.Fatalf("更新后等值查询：%v", got)
	}
	if got := e.mustInvoke(t, adminUser, "customer", "get", `{"id":"`+id+`"}`); got["phone"] != "13700000000" {
		t.Fatalf("get = %v", got)
	}

	// 历史：加密字段一律为 "***"。
	var changes []string
	e.migrator(t, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT (changes -> $1)::text FROM app_`+e.key+`_sys.record_history WHERE record_id = $2 ORDER BY at`, encPhoneID, id)
		if err != nil {
			return err
		}
		changes, err = pgx.CollectRows(rows, pgx.RowTo[string])
		return err
	})
	if len(changes) != 2 || changes[0] != `[null, "***"]` || changes[1] != `["***", "***"]` {
		t.Fatalf("历史 = %v", changes)
	}
	// 事件 outbox 的 record 中加密字段为 "***"；幂等结果不含字段值。
	evs := e.sysRows(t, `SELECT event FROM SYS.outbox WHERE event->'data'->'record'->>'id' = $1`, id)
	if len(evs) < 2 {
		t.Fatalf("应有创建与更新事件：%d", len(evs))
	}
	for _, ev := range evs {
		b, _ := json.Marshal(ev)
		if bytes.Contains(b, []byte("1380000")) || bytes.Contains(b, []byte("1370000")) {
			t.Fatalf("事件含明文：%s", b)
		}
		if rec := ev["data"].(map[string]any)["record"].(map[string]any); rec["phone"] != "***" {
			t.Fatalf("事件 record.phone = %v", rec["phone"])
		}
	}
	e.mustInvoke(t, adminUser, "customer", "create", `{"name":"丙","phone":"13600000000","idempotency_key":"idem-enc-1"}`)
	idem := e.sysRows(t, `SELECT result FROM SYS.idempotency WHERE key = 'idem-enc-1'`)
	if len(idem) != 1 || idem[0]["id"] == nil || strings.Contains(fmt.Sprint(idem[0]), "13600000000") {
		t.Fatalf("幂等结果 = %v", idem)
	}
	// 值为 null（未填写）：两列都为 NULL。
	nid := e.mustInvoke(t, adminUser, "customer", "create", `{"name":"丁"}`)["id"].(string)
	var isNull bool
	e.migrator(t, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT phone IS NULL AND `+bcol+` IS NULL FROM app_`+e.key+`.customer WHERE id = $1`, nid).Scan(&isNull)
	})
	if !isNull {
		t.Fatal("null 时密文列与盲索引列都应为 NULL")
	}
}

func jsonNum(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

// 任务 payload（platform.job）不落加密字段明文：过滤值与 bulk_update 的值以密文保存，执行时解密（第 5.5.10 节）。
func TestEncryptedFieldJobPayload(t *testing.T) {
	e := newTestEnv(t)
	withEncryptedPhone(t, e)
	a := e.mustInvoke(t, adminUser, "customer", "create", `{"name":"甲","phone":"13800000000"}`)["id"].(string)
	e.mustInvoke(t, adminUser, "customer", "create", `{"name":"乙","phone":"13900000000"}`)
	res := e.mustInvoke(t, adminUser, "customer", "bulk_update",
		`{"filter":{"or":[{"field":"phone","op":"eq","value":"13800000000"},{"field":"phone","op":"in","value":["13811111111"]}]},"values":{"phone":"13722222222"}}`)
	if res["matched"] != 1.0 {
		t.Fatalf("matched = %v", res["matched"])
	}
	jobID := res["jobId"].(string)
	b, _ := json.Marshal(e.platformRows(t, `SELECT payload FROM platform.job WHERE id = $1`, jobID))
	for _, plain := range []string{"13800000000", "13811111111", "13722222222"} {
		if bytes.Contains(b, []byte(plain)) {
			t.Fatalf("payload 含明文 %s：%s", plain, b)
		}
	}
	out, err := e.runJob(t, jobID, nil)
	if err != nil || out["succeeded"] != 1.0 {
		t.Fatalf("执行：%v %v", out, err)
	}
	if got := e.mustInvoke(t, adminUser, "customer", "get", `{"id":"`+a+`"}`); got["phone"] != "13722222222" {
		t.Fatalf("执行后 = %v", got)
	}
}
