package search

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// TestPipeline 覆盖供混合检索（semantic 子包）复用的检索步骤（第 13.2.3 节第 1–4 步）。
func TestPipeline(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	r1, r2, r3, _ := f.seed(t)
	p := f.principal(f.alice)

	// 校验与第 1 步。
	if _, err := f.svc.Prepare(ctx, f.app, p, Query{Query: " "}); !isCode(err, contract.CodeInvalidInput) {
		t.Fatalf("空查询: %v", err)
	}
	pr, err := f.svc.Prepare(ctx, f.app, p, Query{Query: "采购合同"})
	if err != nil {
		t.Fatal(err)
	}
	if pr.Limit != DefaultLimit || !slices.Equal(pr.Tokens, []string{"采购", "合同"}) || pr.TSQuery != "采购 合同" ||
		!slices.Equal(pr.Allowed, []string{"obj_contract/fld_name", "obj_contract/fld_scan"}) || pr.Scopes["obj_contract"].Object != "contract" {
		t.Fatalf("Prepare: %+v", pr)
	}
	if pr.Text == "" || pr.Text != "采购合同" {
		t.Fatalf("Text: %q", pr.Text)
	}

	// 第 2 步：候选不做行级过滤（r2 行级不可见但在候选中）。
	cands, err := f.svc.TextCandidates(ctx, f.app, p, pr, 10)
	if err != nil {
		t.Fatal(err)
	}
	var got []uuid.UUID
	for _, c := range cands {
		got = append(got, c.RecordID)
		if c.ObjectID != "obj_contract" || c.Score <= 0 {
			t.Fatalf("候选: %+v", c)
		}
	}
	if !slices.Contains(got, r1) || !slices.Contains(got, r2) || slices.Contains(got, r3) {
		t.Fatalf("候选: %v", got)
	}

	// 第 3 步：行级过滤、标题取查询编译器投影，按候选顺序截取 limit 条，分数沿用候选分数。
	hits, err := f.svc.FilterVisible(ctx, f.app, p, pr, []Candidate{
		{ObjectID: "obj_contract", RecordID: r2, Score: 0.9},
		{ObjectID: "obj_contract", RecordID: r3, Score: 0.5},
		{ObjectID: "obj_contract", RecordID: r1, Score: 0.4},
		{ObjectID: "obj_unknown", RecordID: r1, Score: 0.3},
	}, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 1 || hits[0].ID != r3 || hits[0].Title != "合同三" || hits[0].Score != 0.5 || hits[0].Object != "contract" {
		t.Fatalf("FilterVisible: %+v", hits)
	}

	// 第 4 步：摘要来自允许字段中的匹配行。
	hits = []Hit{{Object: "contract", ID: r1}}
	if err := f.svc.Snippets(ctx, f.app, p, pr, hits); err != nil {
		t.Fatal(err)
	}
	if hits[0].Snippet != "华东区服务器【采购】合同" {
		t.Fatalf("Snippets: %q", hits[0].Snippet)
	}

	// 没有可检索字段时 Allowed 为空。
	pr, err = f.svc.Prepare(ctx, f.app, f.principal(f.bob), Query{Query: "合同"})
	if err != nil || len(pr.Allowed) != 0 {
		t.Fatalf("无权: %+v %v", pr, err)
	}
}

func isCode(err error, code contract.Code) bool {
	var ce *contract.Error
	return errors.As(err, &ce) && ce.Code == code
}
