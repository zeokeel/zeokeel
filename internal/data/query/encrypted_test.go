package query

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/crypto"
	"github.com/zeokeel/zeokeel/internal/data/model"
	"github.com/zeokeel/zeokeel/internal/data/sensitive"
)

const phoneID = "fld_01JF8Z7K3T8ZK4MNT9Q2W7E4P1"

// encEnv 返回在 opportunity 上加了加密字段 phone（第 5.5.10 节）的环境与编解码器。
func encEnv(t *testing.T) (*Env, *sensitive.Codec) {
	t.Helper()
	kr := crypto.NewKeyring()
	if err := kr.Add(sensitive.DataKeyID("crm"), bytes.Repeat([]byte{3}, crypto.KeySize)); err != nil {
		t.Fatal(err)
	}
	s, _ := crypto.NewSigner(bytes.Repeat([]byte{4}, crypto.KeySize))
	codec, err := sensitive.NewCodec("crm", kr, s)
	if err != nil {
		t.Fatal(err)
	}
	env := testEnv()
	o := env.App.Object("opportunity")
	o.Fields = append(o.Fields, &model.Field{ID: phoneID, Name: "phone", Type: model.TypePhone, Sensitive: true, Encrypted: true, Crypto: codec})
	return env, codec
}

func compileFilterOn(t *testing.T, env *Env, src string) (string, []any, error) {
	t.Helper()
	c, err := newCompiler(context.Background(), env, env.App.Object("opportunity"), "t")
	if err != nil {
		t.Fatal(err)
	}
	var f Filter
	if err := json.Unmarshal([]byte(src), &f); err != nil {
		t.Fatal(err)
	}
	sql, err := c.where(c.obj, "t", c.acc, &f)
	return sql, c.b.args, err
}

func wantInvalid(t *testing.T, err error) {
	t.Helper()
	if err == nil {
		t.Fatal("应当失败")
	}
	if ce := contract.AsError(err); ce.Code != contract.CodeInvalidInput {
		t.Fatalf("期望 invalid_input，得到 %s：%v", ce.Code, err)
	}
}

func TestEncryptedFilterUsesBlindIndex(t *testing.T) {
	env, codec := encEnv(t)
	sql, args, err := compileFilterOn(t, env, `{"field":"phone","op":"eq","value":"138"}`)
	if err != nil {
		t.Fatal(err)
	}
	if sql != `t."_bidx_t9q2w7e4p1" = $1::bytea` {
		t.Fatalf("SQL = %s", sql)
	}
	if len(args) != 1 || !bytes.Equal(args[0].([]byte), codec.BlindIndex(phoneID, "138")) {
		t.Fatalf("参数应为盲索引：%v", args)
	}
	sql, _, err = compileFilterOn(t, env, `{"field":"phone","op":"is_null","value":true}`)
	if err != nil || sql != `t."phone" IS NULL` {
		t.Fatalf("is_null = %s %v", sql, err)
	}
	for _, f := range []string{
		`{"field":"phone","op":"contains","value":"1"}`,
		`{"field":"phone","op":"starts_with","value":"1"}`,
		`{"field":"phone","op":"gt","value":"1"}`,
	} {
		_, _, err := compileFilterOn(t, env, f)
		wantInvalid(t, err)
	}
}

func TestEncryptedFieldWithoutCryptoIsInternal(t *testing.T) {
	env, _ := encEnv(t)
	env.App.Object("opportunity").Field("phone").Crypto = nil
	_, _, err := compileFilterOn(t, env, `{"field":"phone","op":"eq","value":"1"}`)
	if ce := contract.AsError(err); err == nil || ce.Code != contract.CodeInternal {
		t.Fatalf("未配置密钥时应为 internal：%v", err)
	}
}

func TestEncryptedSortAndAggregateRejected(t *testing.T) {
	env, _ := encEnv(t)
	o := env.App.Object("opportunity")
	_, err := CompileQuery(context.Background(), env, o, &Request{Sort: []SortItem{{Field: "phone"}}})
	wantInvalid(t, err)
	_, err = CompileAggregate(context.Background(), env, o, &AggRequest{Metrics: []Metric{{Fn: "count_distinct", Field: "phone", As: "n"}}})
	wantInvalid(t, err)
	_, err = CompileAggregate(context.Background(), env, o, &AggRequest{GroupBy: []GroupBy{{Field: "phone"}}, Metrics: []Metric{{Fn: "count", As: "n"}}})
	wantInvalid(t, err)
}

func TestRecordJSONDecrypts(t *testing.T) {
	env, codec := encEnv(t)
	o := env.App.Object("opportunity")
	ct, bidx, err := codec.Seal(phoneID, "13800000000")
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(map[string]any{"name": "甲", "phone": ct, "_bidx_t9q2w7e4p1": bidx})
	rec, err := RecordJSON(o, raw)
	if err != nil {
		t.Fatal(err)
	}
	if rec["phone"] != "13800000000" || rec["name"] != "甲" {
		t.Fatalf("记录 = %v", rec)
	}
	if _, ok := rec["_bidx_t9q2w7e4p1"]; ok {
		t.Fatal("盲索引列不应出现在记录中")
	}
	// 解密失败：该字段为 null（省略），其余字段照常。
	raw, _ = json.Marshal(map[string]any{"name": "乙", "phone": "v1:dek_app_crm:AAAA:BBBB"})
	rec, err = RecordJSON(o, raw)
	if err != nil {
		t.Fatalf("解密失败不应使整条记录失败：%v", err)
	}
	if v, ok := rec["phone"]; ok && v != nil {
		t.Fatalf("解密失败应为 null：%v", v)
	}
	if rec["name"] != "乙" {
		t.Fatal("其他字段应照常返回")
	}
}

func TestDecodeRowsDecrypts(t *testing.T) {
	env, codec := encEnv(t)
	o := env.App.Object("opportunity")
	p, err := CompileQuery(context.Background(), env, o, &Request{Fields: []string{"name", "phone"}})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(p.SQL, `"phone"`) {
		t.Fatalf("投影中应选出密文列：%s", p.SQL)
	}
	ct, _, _ := codec.Seal(phoneID, "13900000000")
	ctJSON, _ := json.Marshal(ct)
	row := make([]any, len(p.cols))
	for i, c := range p.cols {
		switch c.kind {
		case colVisible, colOK:
			row[i] = true
		case colValue:
			switch c.field.Name {
			case "phone":
				row[i] = ctJSON
			case "id":
				row[i] = []byte(`"01900000-0000-7000-8000-000000000001"`)
			case "name":
				row[i] = []byte(`"甲"`)
			}
		}
	}
	page, err := p.decodeRows([][]any{row})
	if err != nil {
		t.Fatal(err)
	}
	if got := page.Items[0]["phone"]; got != "13900000000" {
		t.Fatalf("phone = %v", got)
	}
}
