package data

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
)

func TestFileVisibility(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	deal := e.app.Object("deal")
	tg, err := e.svc.UploadTarget(ctx, e.key, principal(salesA), "deal", "attachments")
	if err != nil || tg.ObjectID != deal.ID || tg.FieldID != deal.Field("attachments").ID {
		t.Fatalf("%+v %v", tg, err)
	}
	for _, c := range [][2]string{{"deal", "name"}, {"deal", "nope"}, {"nope", "attachments"}} {
		if _, err := e.svc.UploadTarget(ctx, e.key, principal(salesA), c[0], c[1]); codeOf(err) != contract.CodeInvalidInput {
			t.Errorf("%v: %v", c, err)
		}
	}
	if _, err := e.svc.UploadTarget(ctx, "nope", principal(salesA), "deal", "attachments"); codeOf(err) != contract.CodeNotFound {
		t.Errorf("%v", err)
	}
	e.svc.d.Decider = fakeDecider{writeDeny: []string{"attachments"}}
	if _, err := e.svc.UploadTarget(ctx, e.key, principal(salesA), "deal", "attachments"); codeOf(err) != contract.CodeForbidden {
		t.Errorf("%v", err)
	}
	e.svc.d.Decider = fakeDecider{}

	mine := e.seed(t, "deal", salesA, rec{"name": "m", "stage": "lead"})
	theirs := e.seed(t, "deal", salesB, rec{"name": "t", "stage": "lead"})
	f := uuid.New()
	link := func(rid uuid.UUID, field string) FileLink {
		return FileLink{FileID: f, ObjectID: deal.ID, RecordID: rid, FieldID: deal.Field(field).ID}
	}
	check := func(want bool, u uuid.UUID, links ...FileLink) {
		t.Helper()
		ok, err := e.svc.LinksReadable(ctx, e.key, principal(u), links)
		if err != nil || ok != want {
			t.Fatalf("want %v got %v %v", want, ok, err)
		}
	}
	check(true, salesA, link(mine, "attachments"))
	check(false, salesA, link(theirs, "attachments"))
	check(true, salesA, link(theirs, "attachments"), link(mine, "contract_file"))
	check(false, salesA)
	check(false, salesA, FileLink{FileID: f, ObjectID: "obj_gone", RecordID: mine, FieldID: "x"})
	check(true, adminUser, link(theirs, "attachments"))
	e.svc.d.Decider = fakeDecider{readDeny: []string{"attachments"}}
	check(false, salesA, link(mine, "attachments"))
	check(true, salesA, link(mine, "contract_file"))
	e.svc.d.Decider = fakeDecider{}
	// 共享后可读
	e.mustInvoke(t, salesB, "deal", "share", `{"id":"`+theirs.String()+`","subject_type":"user","subject_id":"`+salesA.String()+`","level":"read"}`)
	check(true, salesA, link(theirs, "attachments"))
}

func TestSearchVisibility(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	deal := e.app.Object("deal")
	sc, err := e.svc.Searchable(ctx, e.key, principal(salesA), nil)
	if err != nil || len(sc) != 1 || sc[0].Object != "deal" || sc[0].ObjectID != deal.ID || len(sc[0].Fields) != 3 {
		t.Fatalf("%+v %v", sc, err)
	}
	e.svc.d.Decider = fakeDecider{readDeny: []string{"reason"}}
	sc, _ = e.svc.Searchable(ctx, e.key, principal(salesA), []string{"deal"})
	if len(sc) != 1 || len(sc[0].Fields) != 2 || sc[0].Fields[1] != deal.Field("attachments").ID {
		t.Fatalf("%+v", sc)
	}
	e.svc.d.Decider = fakeDecider{noRead: map[string]bool{salesA.String(): true}}
	if sc, _ = e.svc.Searchable(ctx, e.key, principal(salesA), nil); len(sc) != 0 {
		t.Fatalf("没有 read 条目: %+v", sc)
	}
	e.svc.d.Decider = fakeDecider{}
	if _, err := e.svc.Searchable(ctx, e.key, principal(salesA), []string{"nope"}); codeOf(err) != contract.CodeInvalidInput {
		t.Fatalf("%v", err)
	}

	mine := e.seed(t, "deal", salesA, rec{"name": "我的", "stage": "lead", "reason": "r"})
	theirs := e.seed(t, "deal", salesB, rec{"name": "他的", "stage": "lead"})
	vis, err := e.svc.Visible(ctx, e.key, principal(salesA), "deal", []uuid.UUID{mine, theirs, uuid.New()})
	if err != nil || len(vis) != 1 || vis[mine] != "我的" {
		t.Fatalf("%v %v", vis, err)
	}
	e.svc.d.Decider = fakeDecider{readDeny: []string{"name"}}
	if vis, _ = e.svc.Visible(ctx, e.key, principal(salesA), "deal", []uuid.UUID{mine}); len(vis) != 1 || vis[mine] != "" {
		t.Fatalf("标题不可读时为空串: %v", vis)
	}
	e.svc.d.Decider = fakeDecider{}

	doc, err := e.svc.Document(ctx, e.key, deal.ID, theirs)
	if err != nil || doc == nil || doc.Title != "他的" || doc.OwnerID == nil || *doc.OwnerID != salesB || doc.RowVersion != 1 || doc.Deleted ||
		len(doc.Fields) != 1 || doc.Fields[0].FieldID != deal.Field("name").ID || len(doc.FileFields) != 1 {
		t.Fatalf("%+v %v", doc, err)
	}
	e.mustInvoke(t, salesA, "deal", "delete", `{"id":"`+mine.String()+`","row_version":1}`)
	if doc, err = e.svc.Document(ctx, e.key, deal.ID, mine); err != nil || !doc.Deleted || len(doc.Fields) != 2 {
		t.Fatalf("%+v %v", doc, err)
	}
	e.migrator(t, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `DELETE FROM app_`+e.key+`.deal WHERE id = $1`, mine)
		return err
	})
	if doc, err = e.svc.Document(ctx, e.key, deal.ID, mine); err != nil || doc != nil {
		t.Fatalf("物理删除: %+v %v", doc, err)
	}
}

// 导入文件的上传目标（field 为空，第 13.1.3 节，ADR-054）：要求 create 条目；只接受 CSV / XLSX、≤ 50 MB，不关联字段。
func TestImportUploadTarget(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	tg, err := e.svc.UploadTarget(ctx, e.key, principal(salesA), "deal", "")
	if err != nil || tg.ObjectID != "" || tg.FieldID != "" || tg.MaxSize != maxImportBytes ||
		len(tg.Accept) != 2 || tg.Accept[0] != mimeCSV || tg.Accept[1] != mimeXLSX {
		t.Fatalf("%+v %v", tg, err)
	}
	if _, err := e.svc.UploadTarget(ctx, e.key, principal(salesA), "nope", ""); codeOf(err) != contract.CodeInvalidInput {
		t.Fatalf("%v", err)
	}
	e.svc.d.Decider = fakeDecider{noRead: map[string]bool{salesA.String(): true}}
	if _, err := e.svc.UploadTarget(ctx, e.key, principal(salesA), "deal", ""); codeOf(err) != contract.CodeForbidden {
		t.Fatalf("无 create 条目: %v", err)
	}
}
