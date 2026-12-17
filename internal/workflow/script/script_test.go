package script

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// runOK 执行脚本并要求成功，返回输出 JSON 字符串。
func runOK(t *testing.T, req Request) *Result {
	t.Helper()
	res, err := NewRunner(0).Run(context.Background(), req)
	if err != nil {
		t.Fatalf("执行失败: %v", err)
	}
	return res
}

// wantCode 断言错误为指定 contract 错误码。
func wantCode(t *testing.T, err error, code contract.Code) *contract.Error {
	t.Helper()
	if err == nil {
		t.Fatalf("期望错误 %s，实际成功", code)
	}
	var ce *contract.Error
	if !errors.As(err, &ce) {
		t.Fatalf("期望 *contract.Error，实际 %T: %v", err, err)
	}
	if ce.Code != code {
		t.Fatalf("期望错误码 %s，实际 %s: %s", code, ce.Code, ce.Message)
	}
	return ce
}

func jsonEq(t *testing.T, got json.RawMessage, want string) {
	t.Helper()
	var g, w any
	if err := json.Unmarshal(got, &g); err != nil {
		t.Fatalf("输出不是 JSON: %q", got)
	}
	if err := json.Unmarshal([]byte(want), &w); err != nil {
		t.Fatalf("期望不是 JSON: %q", want)
	}
	gb, _ := json.Marshal(g)
	wb, _ := json.Marshal(w)
	if string(gb) != string(wb) {
		t.Fatalf("输出 %s，期望 %s", gb, wb)
	}
}

func TestSyncMain(t *testing.T) {
	res := runOK(t, Request{Source: `function main(ctx, input) { return {a: 1, b: "x"}; }`})
	jsonEq(t, res.Output, `{"a":1,"b":"x"}`)
}

func TestAsyncMain(t *testing.T) {
	res := runOK(t, Request{Source: `async function main(ctx, input) { const v = await Promise.resolve(41); return v + 1; }`})
	jsonEq(t, res.Output, `42`)
}

func TestUndefinedOutputIsNull(t *testing.T) {
	res := runOK(t, Request{Source: `async function main() {}`})
	jsonEq(t, res.Output, `null`)
}

func TestInput(t *testing.T) {
	res := runOK(t, Request{
		Source: `function main(ctx, input) { return {sum: input.a + input.b}; }`,
		Input:  json.RawMessage(`{"a": 2, "b": 3}`),
	})
	jsonEq(t, res.Output, `{"sum":5}`)
}

func TestEmptyInputIsObject(t *testing.T) {
	res := runOK(t, Request{Source: `function main(ctx, input) { return typeof input === "object" && input !== null && Object.keys(input).length === 0; }`})
	jsonEq(t, res.Output, `true`)
}

func TestCtxFields(t *testing.T) {
	now := time.Date(2026, 12, 10, 8, 30, 0, 0, time.UTC)
	res := runOK(t, Request{
		Source:   `function main(ctx) { return {record: ctx.record, user: ctx.user, now: ctx.now}; }`,
		RecordID: "rec_1",
		User:     User{ID: "u1", Roles: []string{"admin"}, Departments: []string{"d1", "d2"}, PrimaryDepartment: "d1"},
		Now:      now,
	})
	jsonEq(t, res.Output, `{"record":{"id":"rec_1"},"user":{"id":"u1","roles":["admin"],"departments":["d1","d2"],"primaryDepartment":"d1","companies":[]},"now":"2026-12-10T08:30:00Z"}`)
}

func TestCtxNoRecordNoPrimaryDepartment(t *testing.T) {
	res := runOK(t, Request{
		Source: `function main(ctx) { return {hasRecord: "record" in ctx, hasPD: "primaryDepartment" in ctx.user, roles: ctx.user.roles, deps: ctx.user.departments}; }`,
		User:   User{ID: "u1"},
	})
	jsonEq(t, res.Output, `{"hasRecord":false,"hasPD":false,"roles":[],"deps":[]}`)
}

// 多公司（ADR-095）：ctx.user.company 为主公司（没有时不出现），companies 为所属公司列表，同 CEL 的 user。
func TestCtxUserCompany(t *testing.T) {
	res := runOK(t, Request{
		Source: `function main(ctx) { return {company: ctx.user.company, companies: ctx.user.companies}; }`,
		User:   User{ID: "u1", Company: "c1", Companies: []string{"c1", "c2"}},
	})
	jsonEq(t, res.Output, `{"company":"c1","companies":["c1","c2"]}`)
	res = runOK(t, Request{
		Source: `function main(ctx) { return {has: "company" in ctx.user, companies: ctx.user.companies}; }`,
		User:   User{ID: "u1"},
	})
	jsonEq(t, res.Output, `{"has":false,"companies":[]}`)
}
