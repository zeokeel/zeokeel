package schema_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/schema"
	st "github.com/zeokeel/zeokeel/internal/schema/schematest"
	"github.com/zeokeel/zeokeel/internal/store"
)

// 候选中的新资源：都不带稳定 ID（AI 候选只给内容）。
const (
	contactSrc = `apiVersion: zeokeel.com/v1
kind: Object
metadata:
  name: contact
  title: 联系人
spec:
  titleField: name
  schema:
    type: object
    properties:
      name: {type: string, title: 姓名}
      customer: {type: string, format: uuid, title: 客户, x-zeokeel-ref: {object: customer}}
`
	contactViewSrc = `apiVersion: zeokeel.com/v1
kind: View
metadata:
  name: contact_list
  title: 联系人
spec:
  object: contact
  type: table
  table: {columns: [name]}
`
	salesRoleSrc = `apiVersion: zeokeel.com/v1
kind: Role
metadata:
  name: sales
  title: 销售
spec:
  permissions:
    - {objects: [customer, contact], actions: [read]}
`
	promoteApprovalSrc = `apiVersion: zeokeel.com/v1
kind: Approval
metadata:
  name: promote_approval
  title: 升级审批
spec:
  object: customer
  steps:
    - {name: s1, title: 销售, assignees: [{role: sales}]}
`
)

// customerWithFlow 是去掉全部稳定 ID 并加上带审批的流转的客户对象。
func customerWithFlow() string {
	c := regexp.MustCompile(`(?m)(, x-zeokeel-id: \w+|^\s+(x-zeokeel-)?id: \w+\n)`).ReplaceAllString(st.Customer, "")
	return c + `  stateMachine:
    field: level
    initial: B
    transitions:
      - {name: promote, title: 升级, from: [B], to: A, approval: {name: promote_approval}}
`
}

func versionRows(t *testing.T, a *svcApp) int {
	t.Helper()
	var n int
	err := store.InTx(context.Background(), a.env.Runtime, store.TxOptions{Role: a.names.RWRole, Session: store.SystemSession("t")},
		func(ctx context.Context, tx pgx.Tx) error {
			return tx.QueryRow(ctx, `SELECT count(*) FROM `+pgx.Identifier{a.names.SysSchema, "dsl_version"}.Sanitize()).Scan(&n)
		})
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func sha(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

func changeOf(t *testing.T, c *schema.Candidate, key string) schema.CandidateChange {
	t.Helper()
	for _, ch := range c.Changes {
		if ch.Kind+"/"+ch.Name == key {
			return ch
		}
	}
	t.Fatalf("候选变更中没有 %s：%+v", key, c.Changes)
	return schema.CandidateChange{}
}

// 第 5.17 节 v2：候选校验 / 计划不保存；按资源保存与 ifContentHash；draft.revert。
func TestDraftCandidateSaveAndRevert(t *testing.T) {
	a := newSvcApp(t)
	ctx := context.Background()
	a.publish(st.Join(st.Application, st.Customer), schema.PublishOptions{})
	pub, err := a.svc.GetDSL(ctx, a.key, 0)
	if err != nil {
		t.Fatal(err)
	}
	edit := schema.DraftEdit{Sources: []string{contactSrc, contactViewSrc, salesRoleSrc, customerWithFlow(), promoteApprovalSrc}}

	// 候选校验：没有草稿时以发布版本为基线；不写 dsl_version。
	rows := versionRows(t, a)
	v, err := a.svc.ValidateCandidate(ctx, a.key, edit)
	if err != nil {
		t.Fatal(err)
	}
	if !v.Valid || v.Candidate == nil {
		t.Fatalf("候选应有效：%+v", v.Diagnostics)
	}
	c := v.Candidate
	if c.BaseContentHash != pub.ContentHash || c.ContentHash == "" || c.ContentHash == pub.ContentHash {
		t.Fatalf("哈希：%+v", c)
	}
	if len(c.Changes) != 5 {
		t.Fatalf("变更项：%+v", c.Changes)
	}
	cust := changeOf(t, c, "Object/customer")
	if cust.Change != "modified" || cust.ID != st.CustomerID || cust.Before == nil || *cust.Before != pub.Sources[st.CustomerID] {
		t.Fatalf("修改项：%+v", cust)
	}
	if !strings.Contains(*cust.After, "x-zeokeel-id: "+st.CustNameID) || !strings.Contains(*cust.After, "id: "+st.CustomerID) {
		t.Fatalf("修改项应沿用已有稳定 ID：\n%s", *cust.After)
	}
	contact := changeOf(t, c, "Object/contact")
	if contact.Change != "added" || contact.Before != nil || !strings.HasPrefix(contact.ID, "obj_") || !strings.Contains(*contact.After, "id: "+contact.ID) {
		t.Fatalf("新增项应分配稳定 ID：%+v", contact)
	}
	if contact.Title != "联系人" {
		t.Fatalf("title 取 metadata.title：%q", contact.Title)
	}
	if contact.AfterHash != sha(*contact.After) {
		t.Fatal("afterHash = sha256(after)")
	}
	// requires：视图依赖新对象、流转依赖新审批、角色引用新对象。
	for item, dep := range map[string]string{
		"View/contact_list": "Object/contact", "Object/customer": "Approval/promote_approval", "Role/sales": "Object/contact",
	} {
		if r := changeOf(t, c, item).Requires; !slices.Contains(r, dep) {
			t.Fatalf("%s.requires = %v，应含 %s", item, r, dep)
		}
	}
	if r := changeOf(t, c, "Approval/promote_approval").Requires; !slices.Equal(r, []string{"Object/customer", "Role/sales"}) {
		t.Fatalf("审批 requires = %v", r)
	}

	// 候选计划（以规范化后的 after 为候选，稳定 ID 不再重新分配）：contentHash 为候选哈希；与 rehearse 不能同时使用。
	var afters []string
	for _, ch := range c.Changes {
		afters = append(afters, *ch.After)
	}
	p, err := a.svc.PlanCandidate(ctx, a.key, schema.DraftEdit{Sources: afters}, schema.PlanOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if p.ContentHash != c.ContentHash || len(p.Changes) != 5 {
		t.Fatalf("候选计划：%s %+v", p.ContentHash, p.Changes)
	}
	if _, err := a.svc.PlanCandidate(ctx, a.key, edit, schema.PlanOptions{Rehearse: true}); !isCode(err, contract.CodeInvalidInput) {
		t.Fatalf("rehearse + sources 应 invalid_input：%v", err)
	}
	if versionRows(t, a) != rows {
		t.Fatal("候选校验与计划不得写 dsl_version")
	}
	if _, err := a.svc.GetDraft(ctx, a.key); !isCode(err, contract.CodeNotFound) {
		t.Fatal("候选不保存草稿")
	}

	// 接受（按资源保存 after）：ifContentHash 不一致 → conflict 且不保存。
	if _, err := a.svc.SaveDraftWith(ctx, a.key, a.actor, schema.SaveInput{Resources: afters, IfContentHash: "stale"}); !isCode(err, contract.CodeConflict) {
		t.Fatalf("ifContentHash 不一致应 conflict：%v", err)
	}
	if _, err := a.svc.GetDraft(ctx, a.key); !isCode(err, contract.CodeNotFound) {
		t.Fatal("conflict 时不保存")
	}
	saved, err := a.svc.SaveDraftWith(ctx, a.key, a.actor, schema.SaveInput{Resources: afters, IfContentHash: c.BaseContentHash})
	if err != nil || !saved.Valid {
		t.Fatalf("接受：%v %+v", err, saved)
	}
	if saved.ContentHash != c.ContentHash {
		t.Fatal("接受全部项后草稿哈希应等于候选哈希")
	}
	d, _ := a.svc.GetDraft(ctx, a.key)
	for _, ch := range c.Changes {
		if sha(d.Sources[ch.ID]) != ch.AfterHash {
			t.Fatalf("接受状态由哈希推导：%s 的草稿文本\n%s\n≠ after\n%s", ch.Name, d.Sources[ch.ID], *ch.After)
		}
	}

	// 按资源删除（Kind/name 或稳定 ID）。
	if _, err := a.svc.SaveDraftWith(ctx, a.key, a.actor, schema.SaveInput{Remove: []string{"View/contact_list"}, IfContentHash: saved.ContentHash}); err != nil {
		t.Fatal(err)
	}
	d, _ = a.svc.GetDraft(ctx, a.key)
	if _, ok := d.Sources[changeOf(t, c, "View/contact_list").ID]; ok {
		t.Fatal("视图应已删除")
	}
	if _, err := a.svc.SaveDraftWith(ctx, a.key, a.actor, schema.SaveInput{Remove: []string{"View/nope"}}); !isCode(err, contract.CodeInvalidInput) {
		t.Fatalf("删除不存在的资源应 invalid_input：%v", err)
	}

	// draft.revert：恢复为发布版本；发布版本中没有的资源从草稿删除；ifContentHash 不一致 → conflict。
	if _, err := a.svc.RevertDraft(ctx, a.key, a.actor, []string{"Object/customer"}, "stale"); !isCode(err, contract.CodeConflict) {
		t.Fatalf("revert ifContentHash 不一致应 conflict：%v", err)
	}
	r, err := a.svc.RevertDraft(ctx, a.key, a.actor, []string{st.CustomerID, "Approval/promote_approval"}, "")
	if err != nil {
		t.Fatal(err)
	}
	d, _ = a.svc.GetDraft(ctx, a.key)
	if d.Sources[st.CustomerID] != pub.Sources[st.CustomerID] || r.ContentHash != d.ContentHash || d.Status != "draft" {
		t.Fatalf("客户应恢复为发布版本：\n%s", d.Sources[st.CustomerID])
	}
	if _, err := a.svc.RevertDraft(ctx, a.key, a.actor, []string{"Object/contact", "Role/sales"}, d.ContentHash); err != nil {
		t.Fatal(err)
	}
	if _, err := a.svc.GetDraft(ctx, a.key); !isCode(err, contract.CodeNotFound) {
		t.Fatal("草稿与发布版本相同时应置为 discarded")
	}
	if _, err := a.svc.RevertDraft(ctx, a.key, a.actor, []string{"Object/customer"}, ""); !isCode(err, contract.CodeNotFound) {
		t.Fatalf("没有草稿时 revert 应 not_found：%v", err)
	}

	// 没有草稿时 ifContentHash 与发布版本比较。
	if _, err := a.svc.SaveDraftWith(ctx, a.key, a.actor, schema.SaveInput{Resources: []string{contactSrc}, IfContentHash: pub.ContentHash}); err != nil {
		t.Fatal(err)
	}
}

func (a *svcApp) invoke(id, args string) (map[string]any, error) {
	a.t.Helper()
	for _, s := range a.svc.AppSpecs(a.key) {
		if s.ID == a.key+"."+id {
			res, err := s.Handler(context.Background(), a.call(id, args))
			if err != nil {
				return nil, err
			}
			b, _ := json.Marshal(res.Value)
			var m map[string]any
			_ = json.Unmarshal(b, &m)
			return m, nil
		}
	}
	a.t.Fatalf("能力 %s 不存在", id)
	return nil, nil
}

func jsonArgs(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

// 能力输入：draft.validate / plan 的 sources / remove，draft.save 的 resources / remove / ifContentHash，draft.revert。
func TestDraftEditCapabilities(t *testing.T) {
	a := newSvcApp(t)
	a.publish(st.Join(st.Application, st.Customer), schema.PublishOptions{})
	v, err := a.invoke("dsl.draft.validate", jsonArgs(map[string]any{"sources": []string{contactSrc}}))
	if err != nil || v["valid"] != true {
		t.Fatalf("候选校验：%v %v", v, err)
	}
	cand := v["candidate"].(map[string]any)
	ch := cand["changes"].([]any)[0].(map[string]any)
	after := ch["after"].(string)
	if v, err := a.invoke("dsl.draft.validate", `{}`); err == nil {
		t.Fatalf("没有草稿时不带候选的校验应 not_found：%v", v)
	}
	p, err := a.invoke("dsl.draft.plan", jsonArgs(map[string]any{"sources": []string{after}}))
	if err != nil || p["contentHash"] != cand["contentHash"] {
		t.Fatalf("候选计划：%v %v", p, err)
	}
	if _, err := a.invoke("dsl.draft.plan", jsonArgs(map[string]any{"remove": []string{"Object/customer"}, "rehearse": true})); !isCode(err, contract.CodeInvalidInput) {
		t.Fatalf("rehearse + remove：%v", err)
	}
	if _, err := a.invoke("dsl.draft.save", jsonArgs(map[string]any{"resources": []string{after}, "ifContentHash": "x"})); !isCode(err, contract.CodeConflict) {
		t.Fatalf("ifContentHash：%v", err)
	}
	s, err := a.invoke("dsl.draft.save", jsonArgs(map[string]any{"resources": []string{after}, "ifContentHash": cand["baseContentHash"]}))
	if err != nil || s["contentHash"] != cand["contentHash"] || s["valid"] != true {
		t.Fatalf("按资源保存：%v %v", s, err)
	}
	r, err := a.invoke("dsl.draft.revert", jsonArgs(map[string]any{"resources": []string{"Object/contact"}, "ifContentHash": s["contentHash"]}))
	if err != nil || r["valid"] != true {
		t.Fatalf("revert：%v %v", r, err)
	}
	if _, err := a.svc.GetDraft(context.Background(), a.key); !isCode(err, contract.CodeNotFound) {
		t.Fatal("revert 后草稿应为 discarded")
	}
}

// 第 17.3 节 e2e 13：已存在的资源按名字引用总能解析到基线版本，只有对象的修改（可能新增字段）会被引用方依赖。
// 修改的对象流转引用修改的审批 → 对象不依赖审批；修改的审批引用修改的对象 → 审批依赖对象。
func TestCandidateRequiresModifiedOnlyThroughObjects(t *testing.T) {
	a := newSvcApp(t)
	ctx := context.Background()
	a.publish(st.Join(st.Application, customerWithFlow(), promoteApprovalSrc, strings.Replace(salesRoleSrc, "customer, contact", "customer", 1)), schema.PublishOptions{})
	cust := strings.Replace(customerWithFlow(), "title: 升级,", "title: 升级客户,", 1)
	appr := strings.Replace(promoteApprovalSrc, "title: 升级审批", "title: 客户升级审批", 1)
	v, err := a.svc.ValidateCandidate(ctx, a.key, schema.DraftEdit{Sources: []string{cust, appr}})
	if err != nil {
		t.Fatal(err)
	}
	if !v.Valid || v.Candidate == nil {
		t.Fatalf("候选应有效：%+v", v.Diagnostics)
	}
	if ch := changeOf(t, v.Candidate, "Object/customer"); ch.Change != "modified" || len(ch.Requires) != 0 {
		t.Fatalf("修改的对象不应依赖修改的审批：%+v", ch)
	}
	if ch := changeOf(t, v.Candidate, "Approval/promote_approval"); ch.Change != "modified" || !slices.Equal(ch.Requires, []string{"Object/customer"}) {
		t.Fatalf("修改的审批应依赖修改的对象：%+v", ch)
	}
}

// 按路径修改（ADR-511）：patches 对基线中的资源文本按 JSON Pointer 改写，保留其余文本；ifHash 为该资源文本的哈希。
func TestDraftPatches(t *testing.T) {
	a := newSvcApp(t)
	ctx := context.Background()
	a.publish(st.Join(st.Application, st.Customer), schema.PublishOptions{})
	pub, err := a.svc.GetDSL(ctx, a.key, 0)
	if err != nil {
		t.Fatal(err)
	}
	before := pub.Sources[st.CustomerID]
	patch := func(ifHash string, ops ...map[string]any) map[string]any {
		return map[string]any{"resource": "Object/customer", "ifHash": ifHash, "ops": ops}
	}
	setTitle := map[string]any{"op": "set", "path": "/spec/schema/properties/name/title", "value": "客户全称"}
	v, err := a.invoke("dsl.draft.validate", jsonArgs(map[string]any{"patches": []any{patch(sha(before), setTitle)}}))
	if err != nil || v["valid"] != true {
		t.Fatalf("按路径修改的候选：%v %v", v, err)
	}
	chs := v["candidate"].(map[string]any)["changes"].([]any)
	after := chs[0].(map[string]any)["after"].(string)
	if len(chs) != 1 || !strings.Contains(after, "title: 客户全称") || strings.Contains(after, "客户名称") {
		t.Fatalf("变更：%v\n%s", chs, after)
	}
	// 其余行不变。
	if strings.Count(after, "\n") != strings.Count(before, "\n") {
		t.Fatalf("应只改一处：\n%s\n----\n%s", before, after)
	}
	if _, err := a.invoke("dsl.draft.validate", jsonArgs(map[string]any{"patches": []any{patch("deadbeef", setTitle)}})); !isCode(err, contract.CodeConflict) {
		t.Fatalf("ifHash 不一致应 conflict：%v", err)
	}
	bad := map[string]any{"op": "remove", "path": "/spec/nope"}
	if _, err := a.invoke("dsl.draft.validate", jsonArgs(map[string]any{"patches": []any{patch("", bad)}})); !isCode(err, contract.CodeInvalidInput) {
		t.Fatalf("路径不存在应 invalid_input：%v", err)
	}
	if _, err := a.invoke("dsl.draft.validate", jsonArgs(map[string]any{"patches": []any{map[string]any{"resource": "Object/nope", "ops": []any{setTitle}}}})); !isCode(err, contract.CodeInvalidInput) {
		t.Fatalf("资源不存在应 invalid_input：%v", err)
	}
	if _, err := a.invoke("dsl.draft.validate", jsonArgs(map[string]any{"patches": []any{patch("", setTitle)}, "remove": []string{"Object/customer"}})); !isCode(err, contract.CodeInvalidInput) {
		t.Fatalf("改已删除的资源应 invalid_input：%v", err)
	}
	// 同一次修改中新增的资源也能按路径改（patches 在 sources 之后执行）。
	v2, err := a.invoke("dsl.draft.validate", jsonArgs(map[string]any{"sources": []string{contactSrc},
		"patches": []any{map[string]any{"resource": "Object/contact", "ops": []any{map[string]any{"op": "set", "path": "/metadata/title", "value": "联络人"}}}}}))
	if err != nil || v2["valid"] != true || !strings.Contains(jsonArgs(v2), "联络人") {
		t.Fatalf("改本次新增的资源：%v %v", v2, err)
	}
	s, err := a.invoke("dsl.draft.save", jsonArgs(map[string]any{"patches": []any{patch(sha(before), setTitle)}}))
	if err != nil || s["valid"] != true || s["contentHash"] != v["candidate"].(map[string]any)["contentHash"] {
		t.Fatalf("按路径保存：%v %v", s, err)
	}
	d, err := a.svc.GetDraft(ctx, a.key)
	if err != nil || d.Sources[st.CustomerID] != after {
		t.Fatalf("草稿中的资源文本应与候选 after 相同：%v", err)
	}
	// 基于旧哈希再改：资源已变，conflict。
	if _, err := a.invoke("dsl.draft.save", jsonArgs(map[string]any{"patches": []any{patch(sha(before), setTitle)}})); !isCode(err, contract.CodeConflict) {
		t.Fatalf("资源已变应 conflict：%v", err)
	}
}
