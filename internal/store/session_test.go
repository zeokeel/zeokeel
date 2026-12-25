package store

import (
	"strings"
	"testing"
)

func TestArrayLiteral(t *testing.T) {
	if got := arrayLiteral(nil); got != "{}" {
		t.Fatalf("空数组 = %q", got)
	}
	if got := arrayLiteral([]string{"rol_admin", "rol_01JF8Z6X3T8ZK4MNT9Q2W7E4R6"}); got != "{rol_admin,rol_01JF8Z6X3T8ZK4MNT9Q2W7E4R6}" {
		t.Fatalf("got %q", got)
	}
}

func TestSessionValidate(t *testing.T) {
	good := Session{UserID: "0193b2c4-0000-7000-8000-000000000001", RoleIDs: []string{"rol_admin"},
		DeptIDs: []string{"0193b2c4-0000-7000-8000-000000000002"}, RequestID: "req-1"}
	if err := good.validate(); err != nil {
		t.Fatal(err)
	}
	bad := []Session{
		{UserID: "not-uuid"},
		{RoleIDs: []string{"rol,admin"}},
		{RoleIDs: []string{"rol admin"}},
		{RoleIDs: []string{""}},
		{RoleIDs: []string{`rol"x`}},
		{DeptIDs: []string{"x}"}},
		{RequestID: "a\x00b"}, // 准备语句以字面量发送（ADR-536），PG 文本不能含 NUL
	}
	for i, s := range bad {
		if err := s.validate(); err == nil {
			t.Errorf("case %d 应被拒绝: %+v", i, s)
		}
	}
	if err := (Session{}).validate(); err != nil {
		t.Fatalf("空会话（匿名）应允许: %v", err)
	}
}

func TestSystemSession(t *testing.T) {
	s := SystemSession("req-9")
	if s.UserID != SystemUserID || len(s.RoleIDs) != 1 || s.RoleIDs[0] != "rol_admin" || len(s.DeptIDs) != 0 || s.RequestID != "req-9" {
		t.Fatalf("系统上下文错误: %+v", s)
	}
}

func TestValidRoleName(t *testing.T) {
	for _, r := range []string{"zeokeel_platform_rw", "zeokeel_app_crm_rw"} {
		if !validRoleName(r) {
			t.Errorf("%s 应合法", r)
		}
	}
	for _, r := range []string{"", "postgres", "zeokeel_app_crm_rw; DROP", `zeokeel_"x`, "ZEOKEEL_X"} {
		if validRoleName(r) {
			t.Errorf("%q 应非法", r)
		}
	}
}

func TestEscapeLiteral(t *testing.T) {
	for in, want := range map[string]string{
		"":               `E''`,
		"r":              `E'r'`,
		`a'b`:            `E'a''b'`,
		`a\b`:            `E'a\\b'`,
		`x'; SELECT 1--`: `E'x''; SELECT 1--'`,
	} {
		if got := escapeLiteral(in); got != want {
			t.Errorf("escapeLiteral(%q) = %s，期望 %s", in, got, want)
		}
	}
}

// request_id 本身像占位符时，内联字面量不能再被替换（ADR-536）。
func TestTxBeginInlinesLiterals(t *testing.T) {
	got := txBegin(TxOptions{Role: RolePlatformRW, ReadOnly: true, Session: Session{UserID: "0193b2c4-0000-7000-8000-000000000001", RequestID: "$2$1"}})
	if !strings.HasPrefix(got, "BEGIN READ ONLY; SELECT set_config('role', E'zeokeel_platform_rw', true)") || !strings.Contains(got, `E'$2$1'`) {
		t.Fatal(got)
	}
}
