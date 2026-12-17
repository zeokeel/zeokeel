package query

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/zeokeel/zeokeel/internal/data/model"
	"github.com/zeokeel/zeokeel/internal/expr/sqlgen"
)

const testUser = "01900000-0000-7000-8000-0000000000aa"

func testApp() *model.App {
	opp := &model.Object{
		ID: "obj_01JF8Z6X3T8ZK4MNT9Q2W7E4R5", Name: "opportunity", Title: "商机", TitleField: "name",
		Fields: []*model.Field{
			{ID: "fld_name", Name: "name", Type: model.TypeText, NotNull: true},
			{ID: "fld_stage", Name: "stage", Type: model.TypeEnum, Enum: []string{"quoting", "negotiating", "won", "lost"}},
			{ID: "fld_total", Name: "total", Type: model.TypeMoney, Scale: 2},
			{ID: "fld_customer", Name: "customer", Type: model.TypeRef, Ref: &model.Ref{Object: "customer"}},
			{ID: "fld_close", Name: "close_date", Type: model.TypeDate},
			{ID: "fld_tags", Name: "tags", Type: model.TypeMultienum, Enum: []string{"a", "b", "c"}},
			{ID: "fld_members", Name: "members", Type: model.TypeMultiuser},
			{ID: "fld_dept", Name: "dept", Type: model.TypeDepartment},
			{ID: "fld_note", Name: "note", Type: model.TypeLongtext},
			{ID: "fld_secret", Name: "secret", Type: model.TypeText},
			{ID: "fld_score", Name: "score", Type: model.TypeInteger},
			{ID: "fld_rate", Name: "rate", Type: model.TypePercent},
			{ID: "fld_active", Name: "active", Type: model.TypeBoolean},
			{ID: "fld_at", Name: "at_time", Type: model.TypeTime},
			{ID: "fld_closed_at", Name: "closed_at", Type: model.TypeDatetime},
			{ID: "fld_payload", Name: "payload", Type: model.TypeJSON},
			{ID: "fld_files", Name: "files", Type: model.TypeMultifile},
			{ID: "fld_contract", Name: "contract", Type: model.TypeRef, Ref: &model.Ref{Object: "contract"}},
			{ID: "fld_calc", Name: "calc", Type: model.TypeMoney, Formula: "self.total * 2.0", Backfilling: true},
		},
		Aliases:       map[string]string{"title": "name"},
		Indexes:       [][]string{{"close_date"}},
		EstimatedRows: 100,
	}
	cust := &model.Object{
		ID: "obj_01JF8Z6X3T8ZK4MNT9Q2W7E4C1", Name: "customer", Title: "客户", TitleField: "name",
		Fields: []*model.Field{
			{ID: "fld_cname", Name: "name", Type: model.TypeText},
			{ID: "fld_level", Name: "level", Type: model.TypeEnum, Enum: []string{"A", "B"}},
			{ID: "fld_vip", Name: "vip_note", Type: model.TypeText},
		},
	}
	secret := &model.Object{ID: "obj_01JF8Z6X3T8ZK4MNT9Q2W7E4S1", Name: "contract", TitleField: "code",
		Fields: []*model.Field{{ID: "fld_code", Name: "code", Type: model.TypeText}}}
	return &model.App{Key: "crm", SnapshotNo: 3, TimeZone: "Asia/Shanghai", Objects: []*model.Object{opp, cust, secret}}
}

// fakeEntries：opportunity 两个读条目（一个 deny secret），customer 一个读条目（deny vip_note），contract 无条目。
func fakeEntries(_ context.Context, o *model.Object, action, alias string) ([]model.Entry, error) {
	if action != "read" && action != "delete" {
		return nil, nil
	}
	switch o.Name {
	case "opportunity":
		if action == "delete" {
			return []model.Entry{{Rows: sqlgen.Fragment{SQL: alias + `."owner_id" = $1`, Args: []any{testUser}}}}, nil
		}
		return []model.Entry{
			{Rows: sqlgen.Fragment{SQL: alias + `."owner_id" = $1`, Args: []any{testUser}}, Deny: []string{"secret"}},
			{Rows: sqlgen.Fragment{SQL: alias + `."stage" = $1`, Args: []any{"won"}}},
		}, nil
	case "customer":
		if action == "delete" {
			return nil, nil
		}
		return []model.Entry{{Rows: sqlgen.Fragment{SQL: "true"}, Deny: []string{"vip_note"}}}, nil
	}
	return nil, nil
}

func testEnv() *Env {
	loc, _ := time.LoadLocation("Asia/Shanghai")
	return &Env{
		App:     testApp(),
		User:    &model.Subject{UserID: testUser, DeptIDs: []string{"01900000-0000-7000-8000-0000000000d1"}, PrimaryDept: "01900000-0000-7000-8000-0000000000d1"},
		Now:     time.Date(2026, 12, 10, 10, 0, 0, 0, loc),
		Entries: fakeEntries,
		Signer:  fakeSigner{},
	}
}

type fakeSigner struct{}

func (fakeSigner) Sign(_ Purpose, msg []byte) []byte {
	return []byte("sig:" + string(msg[:min(4, len(msg))]))
}
func (f fakeSigner) Verify(p Purpose, msg, mac []byte) bool {
	return string(f.Sign(p, msg)) == string(mac)
}

func norm(s string) string { return strings.Join(strings.Fields(s), " ") }

// shareSQL 是第 8.9 节共享谓词的期望文本，参数从 $n 起。
func shareSQL(alias string, n int) string {
	return fmt.Sprintf(`EXISTS (SELECT 1 FROM "app_crm_sys"."record_share" s WHERE s.object_id = $%d AND s.record_id = %s."id" AND (s.expires_at IS NULL OR s.expires_at > now()) AND ((s.subject_type = 'user' AND s.subject_id = $%d::uuid) OR (s.subject_type = 'group' AND s.subject_id IN (SELECT gm.group_id FROM platform.group_member gm WHERE gm.user_id = $%d::uuid)) OR (s.subject_type = 'department' AND s.subject_id = ANY($%d::uuid[]))))`,
		n, alias, n+1, n+2, n+3)
}
