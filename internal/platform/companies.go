package platform

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 组织内多公司（第 9.7 节，ADR-095）：公司是带标记的部门，可以嵌套（集团 → 子公司 → 孙公司）。
// 用户的公司 = 其每个所属部门向上最近的公司部门；主公司 = 主部门的公司。

// companyInfo 是公司的法人信息（platform.department.company_info）。
type companyInfo struct {
	LegalName string `json:"legalName,omitempty"`
	ShortName string `json:"shortName,omitempty"`
	TaxID     string `json:"taxId,omitempty"`
	Address   string `json:"address,omitempty"`
}

type companyOut struct {
	ID              uuid.UUID    `json:"id"`
	Name            string       `json:"name"`
	ParentID        *uuid.UUID   `json:"parentId"`        // 所在部门的上级部门
	ParentCompanyID *uuid.UUID   `json:"parentCompanyId"` // 向上最近的公司（母公司）
	Status          string       `json:"status"`
	Info            *companyInfo `json:"info,omitempty"`
}

const companyInfoSchema = `{"type":"object","additionalProperties":false,"properties":{` +
	`"legalName":{"type":"string","maxLength":200,"description":"法人全称"},"shortName":{"type":"string","maxLength":50,"description":"简称"},` +
	`"taxId":{"type":"string","maxLength":50,"description":"统一社会信用代码"},"address":{"type":"string","maxLength":300,"description":"注册地址"}}}`

const companyProps = `"id":{"type":"string","format":"uuid"},"name":{"type":"string"},"parentId":{"type":["string","null"],"format":"uuid"},` +
	`"parentCompanyId":{"type":["string","null"],"format":"uuid"},"status":{"type":"string"},"info":` + companyInfoSchema

func (s *Service) companySpecs() []contract.CapabilitySpec {
	list := querySpec("platform.company.list", "公司列表",
		"列出组织内的公司（标记为公司的部门，可嵌套；parentCompanyId 为母公司）。用于选择签约主体、所属公司等。",
		"", outSchema(`"items":{"type":"array","items":`+outSchema(companyProps, "id", "name", "parentCompanyId", "status")+`}`, "items"),
		s.companyList, ex("全部公司", `{}`, ""))
	set := mutationSpec("platform.company.set", "设置公司",
		"把部门标记为公司（或取消标记），并填写法人信息。公司下的部门与人员属于该公司；公司可以嵌套。仅平台管理员可用。",
		contract.RiskHigh, true,
		prop("departmentId", uuidType)+","+prop("isCompany", `{"type":"boolean"}`)+","+prop("info", companyInfoSchema),
		outSchema(`"id":{"type":"string","format":"uuid"},"isCompany":{"type":"boolean"},"info":`+companyInfoSchema, "id", "isCompany"),
		[]string{"departmentId", "isCompany"}, s.companySet,
		ex("把华东分公司标记为公司", `{"departmentId":"`+exDeptEast+`","isCompany":true,"info":{"legalName":"示例（上海）有限公司","shortName":"上海公司"}}`, ""))
	setApp := mutationSpec("platform.app.set_company", "设置应用归属公司",
		"修改应用的归属公司（companyId 为 null 表示不归属任何公司）。分级管理员可以在应用列表中看到归属其范围内公司的应用。仅平台管理员可用。",
		contract.RiskMedium, true, prop("key", appKeySchema)+","+prop("companyId", `{"type":["string","null"],"format":"uuid"}`),
		outSchema(`"key":{"type":"string"},"companyId":{"type":["string","null"],"format":"uuid"}`, "key", "companyId"),
		[]string{"key", "companyId"}, s.appSetCompany, ex("归属华东公司", `{"key":"crm","companyId":"`+exDeptEast+`"}`, ""))
	return []contract.CapabilitySpec{list, set, setApp}
}

func (s *Service) appSetCompany(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		Key       string     `json:"key"`
		CompanyID *uuid.UUID `json:"companyId"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	return s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		a, err := loadApp(ctx, tx, in.Key, true)
		if err != nil {
			return nil, err
		}
		if a.Status == AppDeleted {
			return nil, notFound("应用")
		}
		if in.CompanyID != nil {
			if err := checkCompanyDept(ctx, tx, "companyId", *in.CompanyID); err != nil {
				return nil, err
			}
		}
		if _, err := tx.Exec(ctx, `UPDATE platform.app SET company_id = $2 WHERE key = $1`, in.Key, in.CompanyID); err != nil {
			return nil, err
		}
		return &outcome{Value: map[string]any{"key": in.Key, "companyId": in.CompanyID}}, nil
	})
}

func (s *Service) companyList(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	items := []companyOut{}
	err := s.read(ctx, c, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT d.id, d.name, d.parent_id,
  (SELECT dc.ancestor_id FROM platform.department_closure dc JOIN platform.department p ON p.id = dc.ancestor_id AND p.is_company
    WHERE dc.descendant_id = d.id AND dc.depth > 0 ORDER BY dc.depth LIMIT 1),
  d.status, d.company_info
FROM platform.department d WHERE d.is_company ORDER BY d.sort, d.name, d.id`)
		if err != nil {
			return err
		}
		items, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (companyOut, error) {
			var o companyOut
			var info []byte
			if err := r.Scan(&o.ID, &o.Name, &o.ParentID, &o.ParentCompanyID, &o.Status, &info); err != nil {
				return o, err
			}
			if len(info) > 0 {
				o.Info = &companyInfo{}
				_ = json.Unmarshal(info, o.Info)
			}
			return o, nil
		})
		return err
	})
	if err != nil {
		return nil, err
	}
	if items == nil {
		items = []companyOut{}
	}
	return result(map[string]any{"items": items}), nil
}

func (s *Service) companySet(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		DepartmentID uuid.UUID    `json:"departmentId"`
		IsCompany    bool         `json:"isCompany"`
		Info         *companyInfo `json:"info"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	return s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		if _, err := loadDept(ctx, tx, in.DepartmentID, true); err != nil {
			return nil, err
		}
		var info []byte
		if in.IsCompany && in.Info != nil {
			info, _ = json.Marshal(in.Info)
		}
		if _, err := tx.Exec(ctx, `UPDATE platform.department SET is_company = $2,
  company_info = CASE WHEN NOT $2 THEN NULL WHEN $3::jsonb IS NULL THEN company_info ELSE $3::jsonb END WHERE id = $1`,
			in.DepartmentID, in.IsCompany, info); err != nil {
			return nil, err
		}
		// 用户所属公司随之变化：各应用的有效角色缓存（含所属公司）失效
		if err := notifyRolesChanged(ctx, tx); err != nil {
			return nil, err
		}
		var out struct {
			ID        uuid.UUID    `json:"id"`
			IsCompany bool         `json:"isCompany"`
			Info      *companyInfo `json:"info,omitempty"`
		}
		var raw []byte
		if err := tx.QueryRow(ctx, `SELECT id, is_company, company_info FROM platform.department WHERE id = $1`, in.DepartmentID).
			Scan(&out.ID, &out.IsCompany, &raw); err != nil {
			return nil, err
		}
		if len(raw) > 0 {
			out.Info = &companyInfo{}
			_ = json.Unmarshal(raw, out.Info)
		}
		return &outcome{Value: out, Ident: map[string]any{"id": out.ID}}, nil
	})
}

// userCompanies 返回用户的主公司（主部门向上最近的公司；没有时为 nil）与全部所属公司（去重，按 ID 排序）。
func userCompanies(ctx context.Context, tx pgx.Tx, userID uuid.UUID) (*uuid.UUID, []uuid.UUID, error) {
	rows, err := tx.Query(ctx, `SELECT DISTINCT ON (ud.dept_id) dc.ancestor_id, ud.is_primary
FROM platform.user_department ud
JOIN platform.department_closure dc ON dc.descendant_id = ud.dept_id
JOIN platform.department d ON d.id = dc.ancestor_id AND d.is_company
WHERE ud.user_id = $1 ORDER BY ud.dept_id, dc.depth`, userID)
	if err != nil {
		return nil, nil, err
	}
	var primary *uuid.UUID
	all := []uuid.UUID{}
	seen := map[uuid.UUID]bool{}
	var id uuid.UUID
	var isPrimary bool
	_, err = pgx.ForEachRow(rows, []any{&id, &isPrimary}, func() error {
		if isPrimary {
			p := id
			primary = &p
		}
		if !seen[id] {
			seen[id] = true
			all = append(all, id)
		}
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	return primary, all, nil
}

// primaryCompanyOf 返回用户的主公司（创建应用时的默认归属）。
func primaryCompanyOf(ctx context.Context, tx pgx.Tx, userID uuid.UUID) (*uuid.UUID, error) {
	p, _, err := userCompanies(ctx, tx, userID)
	return p, err
}

// checkCompanyDept 校验部门是公司部门。
func checkCompanyDept(ctx context.Context, tx pgx.Tx, field string, id uuid.UUID) error {
	var isCompany bool
	err := tx.QueryRow(ctx, `SELECT is_company FROM platform.department WHERE id = $1`, id).Scan(&isCompany)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && !isCompany) {
		return validation(field, reasonInvalid, "所选部门不是公司")
	}
	return err
}

// deptRefs 返回部门的 {id, name}（按名称排序）。
func deptRefs(ctx context.Context, tx pgx.Tx, ids []uuid.UUID) ([]map[string]any, error) {
	rows, err := tx.Query(ctx, `SELECT id, name FROM platform.department WHERE id = ANY($1) ORDER BY name, id`, ids)
	if err != nil {
		return nil, err
	}
	out := []map[string]any{}
	var id uuid.UUID
	var name string
	_, err = pgx.ForEachRow(rows, []any{&id, &name}, func() error {
		out = append(out, map[string]any{"id": id, "name": name})
		return nil
	})
	return out, err
}
