package data

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/data/model"
)

// noCreateDecider 在 fakeDecider 基础上不授予普通用户对 object 的 create。
type noCreateDecider struct {
	fakeDecider
	object string
}

func (d noCreateDecider) Entries(ctx context.Context, app string, s *model.Subject, object, action, alias string) ([]model.Entry, error) {
	if !s.Admin && object == d.object && action == "create" {
		return nil, nil
	}
	return d.fakeDecider.Entries(ctx, app, s, object, action, alias)
}

type convFixture struct {
	*testEnv
	req    uuid.UUID
	l1, l2 uuid.UUID
}

func newConvFixture(t *testing.T, owner uuid.UUID, state string) *convFixture {
	e := newPostingEnv(t)
	f := &convFixture{testEnv: e}
	f.req = e.seed(t, "purchase_request", owner, rec{"title": "办公用品", "state": state})
	f.l1 = e.seed(t, "request_line", owner, rec{"request": f.req, "item_name": "打印纸", "qty": "10", "unit_price": "25.00"})
	f.l2 = e.seed(t, "request_line", owner, rec{"request": f.req, "item_name": "墨盒", "qty": "5", "unit_price": "80.00"})
	return f
}

func (f *convFixture) converted(t *testing.T, line uuid.UUID) string {
	t.Helper()
	return f.scalar(t, "SELECT converted_qty::text FROM app_"+f.key+".request_line WHERE id = $1", line)
}

func (f *convFixture) convert(t *testing.T, u uuid.UUID, args string) (map[string]any, error) {
	t.Helper()
	return f.invoke(t, u, "purchase_request", "to_order", args)
}

// TestConversionPartialAndRemaining：部分转换回写已转数量并记台账；不传 lines 时按剩余数量转换；
// 超过剩余返回 422；全部转完后再转报 "没有可以…的明细"。
func TestConversionPartialAndRemaining(t *testing.T) {
	f := newConvFixture(t, adminUser, "approved")
	out, err := f.convert(t, adminUser, fmt.Sprintf(`{"id":%q,"lines":[{"source":%q,"qty":4}]}`, f.req, f.l1))
	if err != nil {
		t.Fatal(err)
	}
	if out["object"] != "purchase_order" {
		t.Fatalf("输出 %+v", out)
	}
	po := uuid.MustParse(out["id"].(string))
	if got := f.scalar(t, `SELECT title || '/' || request::text || '/' || state FROM app_`+f.key+`.purchase_order WHERE id = $1`, po); got != "办公用品/"+f.req.String()+"/draft" {
		t.Fatalf("目标表头 = %s", got)
	}
	if got := f.scalar(t, `SELECT string_agg(item_name || ':' || quantity::text || ':' || unit_price::text || ':' || source_line::text, ',') FROM app_`+f.key+`.order_line WHERE "order" = $1`, po); got != "打印纸:4.000:25.00:"+f.l1.String() {
		t.Fatalf("目标明细 = %s", got)
	}
	if got := f.converted(t, f.l1); got != "4.000" {
		t.Fatalf("已转数量 = %s", got)
	}
	if got := f.scalar(t, "SELECT kind || ':' || (deltas->>'converted_qty') || ':' || target_id::text FROM app_"+f.key+"_sys.posting_entry WHERE source_line_id = $1", f.l1); got != "conversion:4.000:"+po.String() {
		t.Fatalf("台账 = %s", got)
	}
	if got := f.scalar(t, "SELECT count(*)::text FROM app_"+f.key+"_sys.outbox WHERE event->>'type' LIKE '%record.converted'"); got != "1" {
		t.Fatalf("converted 事件 = %s", got)
	}
	// 超过剩余（剩余 6）
	_, err = f.convert(t, adminUser, fmt.Sprintf(`{"id":%q,"lines":[{"source":%q,"qty":7}]}`, f.req, f.l1))
	if codeOf(err) != contract.CodeRuleViolated || !strings.Contains(err.Error(), "超过剩余数量") {
		t.Fatalf("超过剩余应 422: %v", err)
	}
	// 不属于该单据的明细
	_, err = f.convert(t, adminUser, fmt.Sprintf(`{"id":%q,"lines":[{"source":%q}]}`, f.req, uuid.New()))
	if codeOf(err) != contract.CodeNotFound {
		t.Fatalf("不属于该单据的明细应 404: %v", err)
	}
	// 剩余全部转换，表头字段可由 values 覆盖
	out2, err := f.convert(t, adminUser, fmt.Sprintf(`{"id":%q,"values":{"title":"补单"}}`, f.req))
	if err != nil {
		t.Fatal(err)
	}
	po2 := uuid.MustParse(out2["id"].(string))
	if got := f.scalar(t, `SELECT title FROM app_`+f.key+`.purchase_order WHERE id = $1`, po2); got != "补单" {
		t.Fatalf("values 覆盖 = %s", got)
	}
	if got := f.scalar(t, `SELECT string_agg(quantity::text, ',' ORDER BY quantity) FROM app_`+f.key+`.order_line WHERE "order" = $1`, po2); got != "5.000,6.000" {
		t.Fatalf("剩余转换 = %s", got)
	}
	if f.converted(t, f.l1) != "10.000" || f.converted(t, f.l2) != "5.000" {
		t.Fatalf("已转数量 %s %s", f.converted(t, f.l1), f.converted(t, f.l2))
	}
	_, err = f.convert(t, adminUser, fmt.Sprintf(`{"id":%q}`, f.req))
	if codeOf(err) != contract.CodeRuleViolated || !strings.Contains(err.Error(), "没有可以生成采购订单的明细") {
		t.Fatalf("全部转完: %v", err)
	}
}

// TestConversionReverse：删除目标单据冲回已转数量；目标执行 reverseOn 流转（作废）同样冲回；冲回后可再次转换。
func TestConversionReverse(t *testing.T) {
	f := newConvFixture(t, adminUser, "approved")
	out, err := f.convert(t, adminUser, fmt.Sprintf(`{"id":%q}`, f.req))
	if err != nil {
		t.Fatal(err)
	}
	po := uuid.MustParse(out["id"].(string))
	if _, err := f.invoke(t, adminUser, "purchase_order", "delete", fmt.Sprintf(`{"id":%q,"row_version":1}`, po)); err != nil {
		t.Fatal(err)
	}
	if f.converted(t, f.l1) != "0.000" || f.converted(t, f.l2) != "0.000" {
		t.Fatalf("删除目标后应冲回: %s %s", f.converted(t, f.l1), f.converted(t, f.l2))
	}
	if got := f.scalar(t, "SELECT count(*)::text FROM app_"+f.key+"_sys.posting_entry WHERE target_id = $1 AND reversed_at IS NULL", po); got != "0" {
		t.Fatalf("台账应全部冲销: %s", got)
	}
	out, err = f.convert(t, adminUser, fmt.Sprintf(`{"id":%q,"lines":[{"source":%q,"qty":"2.5"}]}`, f.req, f.l2))
	if err != nil {
		t.Fatal(err)
	}
	po2 := uuid.MustParse(out["id"].(string))
	if f.converted(t, f.l2) != "2.500" {
		t.Fatalf("再次转换 = %s", f.converted(t, f.l2))
	}
	if err := f.transition(t, adminUser, "purchase_order", po2, "cancel"); err != nil {
		t.Fatal(err)
	}
	if f.converted(t, f.l2) != "0.000" {
		t.Fatalf("作废后应冲回: %s", f.converted(t, f.l2))
	}
	if got := f.scalar(t, "SELECT string_agg(DISTINCT action, ',' ORDER BY action) FROM app_"+f.key+"_sys.record_history WHERE object_id = 'obj_request_line'"); got != "conversion,conversion_reverse" {
		t.Fatalf("源明细历史 = %s", got)
	}
}

// TestConversionConditionsAndAuthz：源单据不满足 when 时 422；无目标 create 权限时 403（整体回滚，源明细不变）。
func TestConversionConditionsAndAuthz(t *testing.T) {
	f := newConvFixture(t, salesA, "draft")
	_, err := f.convert(t, salesA, fmt.Sprintf(`{"id":%q}`, f.req))
	if codeOf(err) != contract.CodeRuleViolated || !strings.Contains(err.Error(), "生成采购订单") {
		t.Fatalf("草稿不能转换: %v", err)
	}
	f.migrator(t, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, "UPDATE app_"+f.key+".purchase_request SET state = 'approved' WHERE id = $1", f.req)
		return err
	})
	if _, err := f.convert(t, salesB, fmt.Sprintf(`{"id":%q}`, f.req)); codeOf(err) != contract.CodeNotFound {
		t.Fatalf("看不到源单据应 404: %v", err)
	}
	f.svc.d.Decider = noCreateDecider{object: "purchase_order"}
	if _, err := f.convert(t, salesA, fmt.Sprintf(`{"id":%q}`, f.req)); codeOf(err) != contract.CodeForbidden {
		t.Fatalf("无目标 create 权限应 403: %v", err)
	}
	if f.converted(t, f.l1) != "0.000" {
		t.Fatalf("应整体回滚: %s", f.converted(t, f.l1))
	}
	f.svc.d.Decider = fakeDecider{}
	if _, err := f.convert(t, salesA, fmt.Sprintf(`{"id":%q}`, f.req)); err != nil {
		t.Fatalf("有权限时可转换: %v", err)
	}
}

// TestConversionRestoreTarget：恢复已删除的目标单据时按删除时冲销的台账重新回写已转数量；
// 若期间源明细已被再次转换、剩余不足，恢复失败（rule_violated）并整体回滚。
func TestConversionRestoreTarget(t *testing.T) {
	f := newConvFixture(t, adminUser, "approved")
	out, err := f.convert(t, adminUser, fmt.Sprintf(`{"id":%q}`, f.req))
	if err != nil {
		t.Fatal(err)
	}
	po := uuid.MustParse(out["id"].(string))
	if _, err := f.invoke(t, adminUser, "purchase_order", "delete", fmt.Sprintf(`{"id":%q,"row_version":1}`, po)); err != nil {
		t.Fatal(err)
	}
	if _, err := f.invoke(t, adminUser, "purchase_order", "restore", fmt.Sprintf(`{"id":%q}`, po)); err != nil {
		t.Fatal(err)
	}
	if f.converted(t, f.l1) != "10.000" || f.converted(t, f.l2) != "5.000" {
		t.Fatalf("恢复后应重新回写: %s %s", f.converted(t, f.l1), f.converted(t, f.l2))
	}
	if got := f.scalar(t, "SELECT count(*)::text FROM app_"+f.key+"_sys.posting_entry WHERE target_id = $1 AND reversed_at IS NULL", po); got != "2" {
		t.Fatalf("恢复后有效台账 = %s", got)
	}
	// 再删除、期间重新转换 l1 的一部分，恢复时剩余不足
	rv := f.scalar(t, "SELECT row_version::text FROM app_"+f.key+".purchase_order WHERE id = $1", po)
	if _, err := f.invoke(t, adminUser, "purchase_order", "delete", fmt.Sprintf(`{"id":%q,"row_version":%s}`, po, rv)); err != nil {
		t.Fatal(err)
	}
	if _, err := f.convert(t, adminUser, fmt.Sprintf(`{"id":%q,"lines":[{"source":%q,"qty":1}]}`, f.req, f.l1)); err != nil {
		t.Fatal(err)
	}
	_, err = f.invoke(t, adminUser, "purchase_order", "restore", fmt.Sprintf(`{"id":%q}`, po))
	if codeOf(err) != contract.CodeRuleViolated || !strings.Contains(err.Error(), "转换数量超过剩余数量") {
		t.Fatalf("剩余不足时恢复应失败: %v", err)
	}
	if f.converted(t, f.l1) != "1.000" || f.converted(t, f.l2) != "0.000" {
		t.Fatalf("恢复失败应整体回滚: %s %s", f.converted(t, f.l1), f.converted(t, f.l2))
	}
}
