package main

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/data"
	"github.com/zeokeel/zeokeel/internal/data/model"
	"github.com/zeokeel/zeokeel/internal/workflow"
)

func (f *fakeApprovedRunner) ApplyApproverFields(_ context.Context, af data.ApproverFields) error {
	f.fields = af
	return nil
}

// 审批人填写字段经 workflow → data 注入边（ADR-073）。
func TestApproverFieldsAdapter(t *testing.T) {
	r := &fakeApprovedRunner{}
	m := &model.App{Key: "crm"}
	tr := wfTransitions{run: r, model: func(context.Context, string) (*model.App, error) { return m, nil }}
	var w workflow.ApproverFieldsWriter = tr
	called := false
	f := workflow.ApproverFields{App: "crm", ObjectID: "obj_1", RecordID: uuid.New(), Actor: uuid.New(), Values: map[string]any{"pay_date": "2026-12-31"},
		Claim: func(context.Context, pgx.Tx) (bool, error) { called = true; return true, nil }}
	require.NoError(t, w.ApplyApproverFields(context.Background(), f))
	assert.Same(t, m, r.fields.App)
	assert.Equal(t, f.RecordID, r.fields.RecordID)
	assert.Equal(t, f.Actor, r.fields.Actor)
	assert.Equal(t, "2026-12-31", r.fields.Values["pay_date"])
	_, _ = r.fields.Claim(context.Background(), nil)
	assert.True(t, called)
}

type fakeSchemaRecorder struct{ fakeRecorder }

func (fakeSchemaRecorder) ApproverFieldSchema(app *model.App, objectID string, fields, required []string) (map[string]any, error) {
	return map[string]any{"app": app.Key, "object": objectID, "fields": fields, "required": required}, nil
}

func TestApproverFieldSchemaAdapter(t *testing.T) {
	m := &model.App{Key: "crm"}
	r := wfRecords{get: func() approvalRecorder { return &fakeSchemaRecorder{} }, model: func(context.Context, string) (*model.App, error) { return m, nil }}
	var fs workflow.ApproverFieldSchemas = r
	s, err := fs.ApproverFieldSchema(context.Background(), "crm", "obj_1", []string{"a"}, []string{"a"})
	require.NoError(t, err)
	assert.Equal(t, "crm", s["app"])
	// 数据服务不支持时返回空（不给 fieldSchema）
	r.get = func() approvalRecorder { return &fakeRecorder{} }
	s, err = r.ApproverFieldSchema(context.Background(), "crm", "obj_1", nil, nil)
	assert.NoError(t, err)
	assert.Nil(t, s)
	_ = contract.CodeUnavailable
}
