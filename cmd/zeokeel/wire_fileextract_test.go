package main

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/files"
	"github.com/zeokeel/zeokeel/internal/workflow/queue"
)

type fakeExtractor struct {
	app string
	id  uuid.UUID
}

func (f *fakeExtractor) RunExtraction(_ context.Context, app string, id uuid.UUID) error {
	f.app, f.id = app, id
	return nil
}

type fakeLinkIndexer struct{ calls []string }

func (f *fakeLinkIndexer) Reindex(_ context.Context, app, objectID string, recordID uuid.UUID) error {
	f.calls = append(f.calls, app+"/"+objectID+"/"+recordID.String())
	return nil
}

func TestFileExtractJob(t *testing.T) {
	id := uuid.New()
	j := fileExtractJob("crm", id)
	if j.Queue != queue.QueueDefault || j.Kind != fileExtractJobKind || j.AppKey != "crm" || j.UniqueKey != fileExtractJobKind+":"+id.String() {
		t.Fatalf("%+v", j)
	}
	ex := &fakeExtractor{}
	if err := runFileExtraction(t.Context(), j.Payload, ex); err != nil || ex.app != "crm" || ex.id != id {
		t.Fatalf("%v %+v", err, ex)
	}
	if err := runFileExtraction(t.Context(), json.RawMessage(`x`), ex); err == nil {
		t.Fatal("载荷无效应报错")
	}
}

// 提取完成：每条关联记录重建一次检索索引（file: 行，第 13.1.6 节）。
func TestReindexLinkedRecords(t *testing.T) {
	r1, r2 := uuid.New(), uuid.New()
	idx := &fakeLinkIndexer{}
	links := []files.Link{{ObjectID: "obj_a", RecordID: r1, FieldID: "f1"}, {ObjectID: "obj_a", RecordID: r1, FieldID: "f2"}, {ObjectID: "obj_a", RecordID: r2}}
	if err := reindexLinkedRecords(t.Context(), idx, "crm", links); err != nil || len(idx.calls) != 2 {
		t.Fatalf("%v %v", err, idx.calls)
	}
	if err := reindexLinkedRecords(t.Context(), nil, "crm", links); err != nil {
		t.Fatal("检索未启用时跳过")
	}
	if err := reindexLinkedRecords(t.Context(), errIndexer{}, "crm", links); err == nil {
		t.Fatal("应返回错误")
	}
}

type errIndexer struct{}

func (errIndexer) Reindex(context.Context, string, string, uuid.UUID) error { return errors.New("x") }
