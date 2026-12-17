package main

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/platform"
	"github.com/zeokeel/zeokeel/internal/workflow"
)

// ADR-078：组织同步来源包含 LDAP 适配器。
func TestOrgSourcesIncludeLDAP(t *testing.T) {
	var ps []string
	for _, s := range orgSources(&serveEnv{}) {
		ps = append(ps, s.Provider())
	}
	if !slices.Contains(ps, platform.SyncProviderLDAP) || !slices.Contains(ps, platform.SyncProviderWeCom) {
		t.Fatalf("提供方 %v", ps)
	}
}

// ADR-076：交接报告列出写死此人的审批人、分支与抄送。
func TestApprovalRefs(t *testing.T) {
	u := uuid.New()
	other := uuid.New().String()
	defs := &workflow.AppDefs{Approvals: map[string]*workflow.ApprovalDef{
		"b": {Name: "claim", Title: "报销审批", Steps: []workflow.ApprovalStepDef{
			{Name: "s1", Title: "财务", Assignees: []workflow.AssigneeSpec{{User: u.String()}}},
			{Name: "s2", Parallel: []workflow.ApprovalBranchDef{{Name: "fin", Title: "财务分支", Assignees: []workflow.AssigneeSpec{{Expr: `["` + u.String() + `"]`}}}},
				CC: []workflow.AssigneeSpec{{User: strings.ToUpper(u.String())}}},
			{Name: "s3", Assignees: []workflow.AssigneeSpec{{User: other}, {Role: "admin"}}},
		}},
		"a": {Name: "leave", Steps: []workflow.ApprovalStepDef{{Name: "x", Assignees: []workflow.AssigneeSpec{{User: other}}}}},
	}}
	got := approvalRefs(defs, u)
	want := []string{
		"审批「报销审批」的步骤「财务」指定此人为审批人",
		"审批「报销审批」的步骤「s2」分支「财务分支」指定此人为审批人",
		"审批「报销审批」的步骤「s2」抄送此人",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("got %q", got)
	}
}

// 转交待办：业务原因不能转交的记入 skipped，其他错误中止。
func TestTransferEach(t *testing.T) {
	ids := []uuid.UUID{uuid.New(), uuid.New(), uuid.New()}
	moved, skipped, err := transferEach(ids, func(id uuid.UUID) error {
		if id == ids[1] {
			return contract.Errorf(contract.CodeInvalidInput, "不能转交给发起人或自己")
		}
		return nil
	})
	if err != nil || moved != 2 || len(skipped) != 1 || !strings.Contains(skipped[0], "发起人") {
		t.Fatalf("%d %v %v", moved, skipped, err)
	}
	boom := errors.New("连接断开")
	moved, _, err = transferEach(ids, func(id uuid.UUID) error {
		if id == ids[1] {
			return boom
		}
		return nil
	})
	if !errors.Is(err, boom) || moved != 1 {
		t.Fatalf("%d %v", moved, err)
	}
}
