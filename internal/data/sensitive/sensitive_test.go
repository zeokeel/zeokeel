package sensitive

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/crypto"
)

const fieldID = "fld_01JF8Z7K3T8ZK4MNT9Q2W7E4R6"

var macKey = bytes.Repeat([]byte{7}, crypto.KeySize)

func newCodec(t *testing.T, app string) (*Codec, *crypto.Keyring) {
	t.Helper()
	kr := crypto.NewKeyring()
	if err := kr.Add(DataKeyID(app), bytes.Repeat([]byte{1}, crypto.KeySize)); err != nil {
		t.Fatal(err)
	}
	signer, err := crypto.NewSigner(macKey)
	if err != nil {
		t.Fatal(err)
	}
	c, err := NewCodec(app, kr, signer)
	if err != nil {
		t.Fatal(err)
	}
	return c, kr
}

func TestDataKeyID(t *testing.T) {
	if got := DataKeyID("crm"); got != "dek_app_crm" {
		t.Fatalf("DataKeyID = %q", got)
	}
	if !crypto.ValidDataKeyID(DataKeyID("crm2")) {
		t.Fatal("应用 DEK ID 必须符合 [a-z0-9_]")
	}
	if DataKeyPurpose != "app_fields" {
		t.Fatalf("DataKeyPurpose = %q", DataKeyPurpose)
	}
}

func TestNewCodecRejectsBadInput(t *testing.T) {
	kr := crypto.NewKeyring()
	s, _ := crypto.NewSigner(macKey)
	for _, tc := range []struct {
		name string
		app  string
		c    Cipher
		m    MAC
	}{
		{"空应用 key", "", kr, s},
		{"非法应用 key", "Bad-Key", kr, s},
		{"缺少 Cipher", "crm", nil, s},
		{"缺少 MAC", "crm", kr, nil},
	} {
		if _, err := NewCodec(tc.app, tc.c, tc.m); err == nil {
			t.Errorf("%s：应当失败", tc.name)
		}
	}
}

func TestBlindIndexColumn(t *testing.T) {
	got, err := BlindIndexColumn(fieldID)
	if err != nil || got != "_bidx_t9q2w7e4r6" {
		t.Fatalf("BlindIndexColumn = %q, %v", got, err)
	}
	idx, err := BlindIndexIndexName("obj_01JF8Z6X3T8ZK4MNT9Q2W7E4R5", fieldID)
	if err != nil || idx != "bx_t9q2w7e4r5_t9q2w7e4r6" {
		t.Fatalf("BlindIndexIndexName = %q, %v", idx, err)
	}
	for _, bad := range []string{"", "fld_", "fld_SHORT", "nounderscore01JF8Z7K3T8ZK4MNT9Q2W7E4R6"} {
		if _, err := BlindIndexColumn(bad); err == nil {
			t.Errorf("BlindIndexColumn(%q) 应当失败", bad)
		}
	}
}

func TestTypeAllowed(t *testing.T) {
	for _, ok := range []string{"text", "longtext", "email", "phone", "url"} {
		if !TypeAllowed(ok) {
			t.Errorf("%s 应当允许加密", ok)
		}
	}
	for _, no := range []string{"integer", "decimal", "money", "date", "enum", "richtext", "ref", "json", "autonumber", "boolean"} {
		if TypeAllowed(no) {
			t.Errorf("%s 不应允许加密", no)
		}
	}
}

func TestSealOpenRoundTrip(t *testing.T) {
	c, _ := newCodec(t, "crm")
	ct, bidx, err := c.Seal(fieldID, "13800138000")
	if err != nil {
		t.Fatal(err)
	}
	s, ok := ct.(string)
	if !ok || !strings.HasPrefix(s, "v1:dek_app_crm:") {
		t.Fatalf("密文格式不对：%v", ct)
	}
	if strings.Contains(s, "13800138000") {
		t.Fatal("密文中出现明文")
	}
	b, ok := bidx.([]byte)
	if !ok || len(b) != 32 {
		t.Fatalf("盲索引应为 32 字节：%v", bidx)
	}
	got, err := c.Open(ct)
	if err != nil || got != "13800138000" {
		t.Fatalf("Open = %v, %v", got, err)
	}
}

func TestSealUsesFreshNonce(t *testing.T) {
	c, _ := newCodec(t, "crm")
	a, ia, _ := c.Seal(fieldID, "同一个值")
	b, ib, _ := c.Seal(fieldID, "同一个值")
	if a == b {
		t.Fatal("相同明文两次加密的密文不应相同")
	}
	if !bytes.Equal(ia.([]byte), ib.([]byte)) {
		t.Fatal("相同明文的盲索引必须相同")
	}
}

func TestSealNull(t *testing.T) {
	c, _ := newCodec(t, "crm")
	ct, bidx, err := c.Seal(fieldID, nil)
	if err != nil || ct != nil || bidx != nil {
		t.Fatalf("null 应当两列都为 NULL：%v %v %v", ct, bidx, err)
	}
	v, err := c.Open(nil)
	if err != nil || v != nil {
		t.Fatalf("Open(nil) = %v, %v", v, err)
	}
}

func TestSealRejectsNonString(t *testing.T) {
	c, _ := newCodec(t, "crm")
	for _, v := range []any{12, true, []any{"a"}, map[string]any{}} {
		if _, _, err := c.Seal(fieldID, v); err == nil {
			t.Errorf("Seal(%v) 应当失败", v)
		}
	}
	if _, _, err := c.Seal("", "x"); err == nil {
		t.Error("空字段 ID 应当失败")
	}
}

func TestBlindIndexSpec(t *testing.T) {
	c, _ := newCodec(t, "crm")
	m := hmac.New(sha256.New, macKey)
	m.Write([]byte("sensitive_bidx:" + fieldID + ":abc@example.com"))
	want := m.Sum(nil)
	if got := c.BlindIndex(fieldID, "abc@example.com"); !bytes.Equal(got, want) {
		t.Fatalf("盲索引与规格公式不一致：%x != %x", got, want)
	}
	if bytes.Equal(c.BlindIndex(fieldID, "a"), c.BlindIndex("fld_01JF8Z7K3T8ZK4MNT9Q2W7E4R7", "a")) {
		t.Fatal("同一值在不同字段中的盲索引必须不同")
	}
	if bytes.Equal(c.BlindIndex(fieldID, "A"), c.BlindIndex(fieldID, "a")) {
		t.Fatal("盲索引区分大小写")
	}
}

func TestBlindIndexPurposeSeparated(t *testing.T) {
	s, _ := crypto.NewSigner(macKey)
	c, _ := newCodec(t, "crm")
	tok := s.Sign(crypto.PurposeCursor, []byte(fieldID+":x"))
	if bytes.Equal(tok, c.BlindIndex(fieldID, "x")) {
		t.Fatal("盲索引必须带用途前缀，与其他用途的签名不同")
	}
	if PurposeBlindIndex != "sensitive_bidx" {
		t.Fatalf("用途标签 = %q", PurposeBlindIndex)
	}
}

func TestOpenRejectsOtherAppCiphertext(t *testing.T) {
	crm, kr := newCodec(t, "crm")
	if err := kr.Add(DataKeyID("hr"), bytes.Repeat([]byte{2}, crypto.KeySize)); err != nil {
		t.Fatal(err)
	}
	s, _ := crypto.NewSigner(macKey)
	hr, err := NewCodec("hr", kr, s)
	if err != nil {
		t.Fatal(err)
	}
	ct, _, err := hr.Seal(fieldID, "x")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := crm.Open(ct); err == nil {
		t.Fatal("其他应用 DEK 的密文必须拒绝")
	}
}

func TestOpenErrors(t *testing.T) {
	c, _ := newCodec(t, "crm")
	for _, v := range []any{12, "plain", "v1:dek_app_crm:AAAA:BBBB"} {
		if _, err := c.Open(v); err == nil {
			t.Errorf("Open(%v) 应当失败", v)
		}
	}
}

type failingCipher struct{}

func (failingCipher) Encrypt(string, []byte) (string, error) { return "", errors.New("boom") }
func (failingCipher) Decrypt(string) ([]byte, error)         { return nil, errors.New("boom") }

func TestSealPropagatesCipherError(t *testing.T) {
	s, _ := crypto.NewSigner(macKey)
	c, err := NewCodec("crm", failingCipher{}, s)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := c.Seal(fieldID, "x"); err == nil {
		t.Fatal("加密失败必须返回错误")
	}
}

// params 模拟查询编译器的参数构造器：返回 $n 并记录参数。
type params struct{ vals []any }

func (p *params) add(v any) string {
	p.vals = append(p.vals, v)
	return fmt.Sprintf("$%d", len(p.vals))
}

func TestPredicate(t *testing.T) {
	c, _ := newCodec(t, "crm")
	col, bcol := `t."phone"`, `t."_bidx_t9q2w7e4r6"`
	bi := func(v string) []byte { return c.BlindIndex(fieldID, v) }
	cases := []struct {
		op   string
		v    any
		sql  string
		vals []any
	}{
		{"eq", "138", bcol + " = $1::bytea", []any{bi("138")}},
		{"ne", "138", bcol + " IS DISTINCT FROM $1::bytea", []any{bi("138")}},
		{"in", []any{"1", "2"}, bcol + " = ANY($1::bytea[])", []any{[][]byte{bi("1"), bi("2")}}},
		{"nin", []any{"1"}, "(" + bcol + " IS NULL OR " + bcol + " <> ALL($1::bytea[]))", []any{[][]byte{bi("1")}}},
		{"is_null", true, col + " IS NULL", nil},
		{"is_null", false, col + " IS NOT NULL", nil},
	}
	for _, tc := range cases {
		p := &params{}
		got, err := c.Predicate(fieldID, col, bcol, tc.op, tc.v, p.add)
		if err != nil {
			t.Errorf("%s: %v", tc.op, err)
			continue
		}
		if got != tc.sql {
			t.Errorf("%s: SQL = %s，期望 %s", tc.op, got, tc.sql)
		}
		if fmt.Sprint(p.vals) != fmt.Sprint(tc.vals) {
			t.Errorf("%s: 参数 = %v，期望 %v", tc.op, p.vals, tc.vals)
		}
	}
}

func TestPredicateRejects(t *testing.T) {
	c, _ := newCodec(t, "crm")
	many := make([]any, MaxInItems+1)
	for i := range many {
		many[i] = "x"
	}
	cases := []struct {
		op string
		v  any
	}{
		{"contains", "1"}, {"starts_with", "1"}, {"gt", "1"}, {"between", []any{"1", "2"}}, {"has_any", []any{"1"}},
		{"eq", 1}, {"eq", nil}, {"in", "x"}, {"in", []any{1}}, {"in", many}, {"is_null", "yes"},
	}
	for _, tc := range cases {
		p := &params{}
		_, err := c.Predicate(fieldID, "c", "b", tc.op, tc.v, p.add)
		if err == nil {
			t.Errorf("%s %v 应当失败", tc.op, tc.v)
			continue
		}
		if ce := contract.AsError(err); ce.Code != contract.CodeInvalidInput {
			t.Errorf("%s: 错误码 = %s", tc.op, ce.Code)
		}
	}
}

func TestFilterOpAllowed(t *testing.T) {
	for _, op := range []string{"eq", "ne", "in", "nin", "is_null"} {
		if !FilterOpAllowed(op) {
			t.Errorf("%s 应当允许", op)
		}
	}
	for _, op := range []string{"contains", "starts_with", "gt", "lte", "between", "relative_date", ""} {
		if FilterOpAllowed(op) {
			t.Errorf("%s 不应允许", op)
		}
	}
}

// Reindex 解密密文并重算盲索引（从回收站恢复字段后的回填，第 5.5.10 节）。
func TestReindex(t *testing.T) {
	c, _ := newCodec(t, "crm")
	ct, bi, err := c.Seal(fieldID, "13800000000")
	if err != nil {
		t.Fatal(err)
	}
	got, err := c.Reindex(fieldID, ct.(string))
	if err != nil || !bytes.Equal(got, bi.([]byte)) {
		t.Fatalf("Reindex = %x %v", got, err)
	}
	if _, err := c.Reindex(fieldID, "v1:dek_app_other:x:y"); err == nil {
		t.Fatal("其他应用的密文应失败")
	}
}
