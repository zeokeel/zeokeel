package main

import (
	"context"
	"testing"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/data"
	"github.com/zeokeel/zeokeel/internal/workflow"
)

type fakeRecorder struct{ got data.RecordView }

func (f *fakeRecorder) ApprovalRecord(_ context.Context, _ *contract.Principal, _, _ string, _ uuid.UUID, v data.RecordView) (map[string]any, error) {
	f.got = v
	return map[string]any{"id": "x"}, nil
}

// wfRecords 把 workflow.RecordView 原样转换为 data.RecordView；数据服务未就绪时返回 unavailable。
func TestWfRecords(t *testing.T) {
	var _ workflow.RecordSummaries = wfRecords{}
	if _, err := (wfRecords{get: func() approvalRecorder { return nil }}).ApprovalRecord(context.Background(), nil, "crm", "obj", uuid.New(), workflow.ViewTitle); contract.AsError(err).Code != contract.CodeUnavailable {
		t.Fatalf("未就绪应 unavailable：%v", err)
	}
	for _, c := range []struct {
		in  workflow.RecordView
		out data.RecordView
	}{{workflow.ViewAssignee, data.RecordViewAssignee}, {workflow.ViewTitle, data.RecordViewTitle}, {workflow.ViewSelf, data.RecordViewSelf}, {workflow.ViewAdmin, data.RecordViewAdmin}} {
		f := &fakeRecorder{}
		r := wfRecords{get: func() approvalRecorder { return f }}
		m, err := r.ApprovalRecord(context.Background(), nil, "crm", "obj", uuid.New(), c.in)
		if err != nil || m["id"] != "x" || f.got != c.out {
			t.Fatalf("%s → %s：%v %v", c.in, f.got, m, err)
		}
	}
}
