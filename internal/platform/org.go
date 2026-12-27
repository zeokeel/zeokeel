package platform

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
)

type deptOut struct {
	ID       uuid.UUID  `json:"id"`
	ParentID *uuid.UUID `json:"parentId"`
	Name     string     `json:"name"`
	Code     *string    `json:"code"`
	LeaderID *uuid.UUID `json:"leaderId"`
	// SupervisorID 是分管领导（ADR-070）。
	SupervisorID *uuid.UUID `json:"supervisorId"`
	Sort         int        `json:"sort"`
	Status       string     `json:"status"`
	// IsCompany 表示部门是公司（ADR-095）。
	IsCompany bool `json:"isCompany"`
}

type treeNode struct {
	deptOut
	Depth   int          `json:"depth"`
	Members []treeMember `json:"members,omitempty"`
}

// treeMember 只含 ID、显示名、职务（第 8.11 节：org.tree / search 不返回 email、phone）。
type treeMember struct {
	ID          uuid.UUID `json:"id"`
	DisplayName string    `json:"displayName"`
	Title       *string   `json:"title,omitempty"`
	IsPrimary   bool      `json:"isPrimary"`
}

const deptProps = `"id":{"type":"string","format":"uuid"},"parentId":{"type":["string","null"],"format":"uuid"},"name":{"type":"string"},` +
	`"code":{"type":["string","null"]},"leaderId":{"type":["string","null"],"format":"uuid"},"supervisorId":{"type":["string","null"],"format":"uuid"},"sort":{"type":"integer"},` +
	`"status":{"type":"string","enum":["active","archived"]},"isCompany":{"type":"boolean","description":"是否公司（法人）"}`

var deptOutSchema = outSchema(deptProps, "id", "parentId", "name", "status")

func (s *Service) orgSpecs() []contract.CapabilitySpec {
	memberSchema := `{"type":"object","properties":{"id":{"type":"string","format":"uuid"},"displayName":{"type":"string"},"title":{"type":"string"},"isPrimary":{"type":"boolean"}},"required":["id","displayName"]}`
	tree := querySpec("platform.org.tree", "组织架构", "返回部门树（扁平列表，按 parentId 组装），可从指定部门开始、可附带每个部门的成员（只含显示名与职务）。用于人员与部门选择。",
		prop("rootId", uuidType)+","+prop("includeArchived", `{"type":"boolean","default":false}`)+","+prop("includeMembers", `{"type":"boolean","default":false}`),
		outSchema(`"departments":{"type":"array","items":`+outSchema(deptProps+`,"depth":{"type":"integer","minimum":0},"members":{"type":"array","items":`+memberSchema+`}`, "id", "name", "depth")+`}`, "departments"),
		s.orgTree, ex("整棵部门树", `{}`, ""), ex("销售部及其成员", `{"rootId":"`+exDeptSales+`","includeMembers":true}`, ""))
	search := querySpec("platform.org.search", "搜索人员与部门", "按姓名或登录名搜索在职人员，按名称搜索部门；未给关键词时按姓名列前 limit 位在职人员与按名称列部门（选人控件的默认列表，第 12.2 节）。人员结果只含 ID、显示名、部门与职务。",
		prop("query", `{"type":"string","maxLength":100}`)+","+prop("limit", `{"type":"integer","minimum":1,"maximum":50,"default":20}`),
		outSchema(`"users":{"type":"array","items":{"type":"object","properties":{"id":{"type":"string","format":"uuid"},"displayName":{"type":"string"},`+
			`"departments":{"type":"array","items":{"type":"object","properties":{"id":{"type":"string","format":"uuid"},"name":{"type":"string"},"title":{"type":"string"},"isPrimary":{"type":"boolean"}},"required":["id","name"]}}},"required":["id","displayName","departments"]}},`+
			`"departments":{"type":"array","items":`+deptOutSchema+`}`, "users", "departments"),
		s.orgSearch, ex("搜索同事", `{"query":"张"}`, ""))
	search.Input = json.RawMessage(objSchema(prop("query", `{"type":"string","maxLength":100}`) + "," +
		prop("limit", `{"type":"integer","minimum":1,"maximum":50,"default":20}`)))
	search.Tier = contract.TierCore

	nameS := `{"type":"string","minLength":1,"maxLength":100}`
	create := mutationSpec("platform.department.create", "新建部门", "在指定上级部门下（省略时为根部门）新建部门。",
		contract.RiskHigh, false,
		prop("name", nameS)+","+prop("parentId", uuidType)+","+prop("code", `{"type":"string","maxLength":64,"description":"外部系统编码"}`)+","+
			prop("leaderId", uuidType)+","+prop("sort", `{"type":"integer","default":0}`),
		deptOutSchema, []string{"name"}, s.deptCreate,
		ex("新建华南销售部", `{"name":"华南销售部","parentId":"`+exDeptSales+`","code":"SALES-S","sort":2}`, ""))
	create.Annotations = contract.Annotations{}
	update := mutationSpec("platform.department.update", "修改部门", "修改部门名称、编码、负责人、分管领导与排序；code、leaderId、supervisorId 传 null 表示清空。调整上级请用 department.move。",
		contract.RiskHigh, true,
		prop("id", uuidType)+","+prop("name", nameS)+","+prop("code", `{"type":["string","null"],"maxLength":64}`)+","+
			prop("leaderId", `{"type":["string","null"],"format":"uuid"}`)+","+
			prop("supervisorId", `{"type":["string","null"],"format":"uuid","description":"分管领导（如分管副总）"}`)+","+prop("sort", `{"type":"integer"}`),
		deptOutSchema, []string{"id"}, s.deptUpdate,
		ex("设置负责人", `{"id":"`+exDeptEast+`","leaderId":"`+exUserWang+`"}`, ""))
	move := mutationSpec("platform.department.move", "移动部门", "把部门（连同其下级部门）移到新的上级部门下；parentId 为 null 时成为根部门。不能移到自身或自身的下级部门下。",
		contract.RiskHigh, true,
		prop("id", uuidType)+","+prop("parentId", `{"type":["string","null"],"format":"uuid"}`),
		deptOutSchema, []string{"id", "parentId"}, s.deptMove,
		ex("调整到研发部下", `{"id":"`+exDeptEast+`","parentId":"`+exDeptRD+`"}`, ""))
	archive := mutationSpec("platform.department.archive", "归档部门", "归档部门（不删除，保留历史关联）。部门下还有未归档的下级部门时拒绝。",
		contract.RiskHigh, true, prop("id", uuidType),
		outSchema(`"id":{"type":"string","format":"uuid"},"status":{"type":"string"}`, "id", "status"), []string{"id"}, s.deptArchive,
		ex("归档培训部", `{"id":"`+exDeptTrain+`"}`, `{"id":"`+exDeptTrain+`","status":"archived"}`))
	return []contract.CapabilitySpec{tree, search, create, update, move, archive}
}

func scanDept(row pgx.Row) (*deptOut, error) {
	var d deptOut
	err := row.Scan(&d.ID, &d.ParentID, &d.Name, &d.Code, &d.LeaderID, &d.SupervisorID, &d.Sort, &d.Status, &d.IsCompany)
	return &d, err
}

const deptCols = `d.id, d.parent_id, d.name, d.code, d.leader_id, d.supervisor_id, d.sort, d.status, d.is_company`

func loadDept(ctx context.Context, tx pgx.Tx, id uuid.UUID, lock bool) (*deptOut, error) {
	q := `SELECT ` + deptCols + ` FROM platform.department d WHERE d.id = $1`
	if lock {
		q += ` FOR UPDATE`
	}
	d, err := scanDept(tx.QueryRow(ctx, q, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, notFound("部门")
	}
	return d, err
}

func (s *Service) orgTree(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		RootID          *uuid.UUID `json:"rootId"`
		IncludeArchived bool       `json:"includeArchived"`
		IncludeMembers  bool       `json:"includeMembers"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	nodes := []*treeNode{}
	err := s.read(ctx, c, func(ctx context.Context, tx pgx.Tx) error {
		var rows pgx.Rows
		var err error
		if in.RootID != nil {
			if _, err := loadDept(ctx, tx, *in.RootID, false); err != nil {
				return err
			}
			rows, err = tx.Query(ctx, `SELECT `+deptCols+`, dc.depth FROM platform.department d
JOIN platform.department_closure dc ON dc.descendant_id = d.id AND dc.ancestor_id = $1
WHERE ($2 OR d.status = 'active') ORDER BY dc.depth, d.sort, d.name`, *in.RootID, in.IncludeArchived)
		} else {
			rows, err = tx.Query(ctx, `SELECT `+deptCols+`, coalesce((SELECT max(depth) FROM platform.department_closure dc WHERE dc.descendant_id = d.id), 0)
FROM platform.department d WHERE ($1 OR d.status = 'active') ORDER BY 10, d.sort, d.name`, in.IncludeArchived)
		}
		if err != nil {
			return err
		}
		byID := map[uuid.UUID]*treeNode{}
		for rows.Next() {
			var n treeNode
			if err := rows.Scan(&n.ID, &n.ParentID, &n.Name, &n.Code, &n.LeaderID, &n.SupervisorID, &n.Sort, &n.Status, &n.IsCompany, &n.Depth); err != nil {
				rows.Close()
				return err
			}
			nodes = append(nodes, &n)
			byID[n.ID] = &n
		}
		if err := rows.Err(); err != nil || !in.IncludeMembers || len(nodes) == 0 {
			return err
		}
		ids := make([]uuid.UUID, 0, len(nodes))
		for _, n := range nodes {
			ids = append(ids, n.ID)
			n.Members = []treeMember{}
		}
		mrows, err := tx.Query(ctx, `SELECT ud.dept_id, u.id, u.display_name, ud.title, ud.is_primary
FROM platform.user_department ud JOIN platform.users u ON u.id = ud.user_id
WHERE ud.dept_id = ANY($1) AND u.status = 'active' AND NOT u.is_service ORDER BY u.display_name`, ids)
		if err != nil {
			return err
		}
		defer mrows.Close()
		for mrows.Next() {
			var did uuid.UUID
			var m treeMember
			if err := mrows.Scan(&did, &m.ID, &m.DisplayName, &m.Title, &m.IsPrimary); err != nil {
				return err
			}
			byID[did].Members = append(byID[did].Members, m)
		}
		return mrows.Err()
	})
	if err != nil {
		return nil, err
	}
	return result(map[string]any{"departments": nodes}), nil
}

func (s *Service) orgSearch(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		Query string `json:"query"`
		Limit int    `json:"limit"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	if in.Limit <= 0 {
		in.Limit = 20
	}
	type sDept struct {
		ID        uuid.UUID `json:"id"`
		Name      string    `json:"name"`
		Title     *string   `json:"title,omitempty"`
		IsPrimary bool      `json:"isPrimary"`
	}
	type sUser struct {
		ID          uuid.UUID `json:"id"`
		DisplayName string    `json:"displayName"`
		Departments []sDept   `json:"departments"`
	}
	users := []*sUser{}
	depts := []*deptOut{}
	pat := likePattern(in.Query)
	err := s.read(ctx, c, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT u.id, u.display_name FROM platform.users u
WHERE u.status = 'active' AND NOT u.is_service AND (u.display_name ILIKE $1 OR u.username ILIKE $1)
ORDER BY u.display_name, u.id LIMIT $2`, pat, in.Limit)
		if err != nil {
			return err
		}
		byID := map[uuid.UUID]*sUser{}
		var ids []uuid.UUID
		for rows.Next() {
			u := &sUser{Departments: []sDept{}}
			if err := rows.Scan(&u.ID, &u.DisplayName); err != nil {
				rows.Close()
				return err
			}
			users = append(users, u)
			byID[u.ID] = u
			ids = append(ids, u.ID)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		if len(ids) > 0 {
			drows, err := tx.Query(ctx, `SELECT ud.user_id, d.id, d.name, ud.title, ud.is_primary FROM platform.user_department ud
JOIN platform.department d ON d.id = ud.dept_id WHERE ud.user_id = ANY($1) ORDER BY ud.is_primary DESC, d.name`, ids)
			if err != nil {
				return err
			}
			for drows.Next() {
				var uid uuid.UUID
				var d sDept
				if err := drows.Scan(&uid, &d.ID, &d.Name, &d.Title, &d.IsPrimary); err != nil {
					drows.Close()
					return err
				}
				byID[uid].Departments = append(byID[uid].Departments, d)
			}
			if err := drows.Err(); err != nil {
				return err
			}
		}
		drows, err := tx.Query(ctx, `SELECT `+deptCols+` FROM platform.department d WHERE d.status = 'active' AND d.name ILIKE $1 ORDER BY d.name LIMIT $2`, pat, in.Limit)
		if err != nil {
			return err
		}
		defer drows.Close()
		for drows.Next() {
			d, err := scanDept(drows)
			if err != nil {
				return err
			}
			depts = append(depts, d)
		}
		return drows.Err()
	})
	if err != nil {
		return nil, err
	}
	return result(map[string]any{"users": users, "departments": depts}), nil
}

// checkActiveParent 校验上级部门存在且未归档。
func checkActiveParent(ctx context.Context, tx pgx.Tx, parent *uuid.UUID) error {
	if parent == nil {
		return nil
	}
	var status string
	err := tx.QueryRow(ctx, `SELECT status FROM platform.department WHERE id = $1`, *parent).Scan(&status)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && status != deptActive) {
		return validation("parentId", reasonNotFound, "上级部门不存在或已归档")
	}
	return err
}

func checkUserExists(ctx context.Context, tx pgx.Tx, field string, id *uuid.UUID) error {
	if id == nil {
		return nil
	}
	var ok bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM platform.users WHERE id = $1)`, *id).Scan(&ok); err != nil {
		return err
	}
	if !ok {
		return validation(field, reasonNotFound, "用户不存在")
	}
	return nil
}

func (s *Service) deptCreate(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		Name     string     `json:"name"`
		ParentID *uuid.UUID `json:"parentId"`
		Code     *string    `json:"code"`
		LeaderID *uuid.UUID `json:"leaderId"`
		Sort     int        `json:"sort"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	return s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		sc, err := adminScope(ctx, tx, c)
		if err != nil {
			return nil, err
		}
		if sc != nil && (in.ParentID == nil || !sc.has(*in.ParentID)) { // 分级管理员只能在范围内建下级部门（ADR-096）
			return nil, errOutOfScope()
		}
		if err := checkActiveParent(ctx, tx, in.ParentID); err != nil {
			return nil, err
		}
		if err := checkUserExists(ctx, tx, "leaderId", in.LeaderID); err != nil {
			return nil, err
		}
		id := s.d.NewID()
		if _, err := tx.Exec(ctx, `INSERT INTO platform.department (id, parent_id, name, code, leader_id, sort, status) VALUES ($1, $2, $3, $4, $5, $6, 'active')`,
			id, in.ParentID, in.Name, in.Code, in.LeaderID, in.Sort); err != nil {
			return nil, err
		}
		if err := moveInClosure(ctx, tx, deptClosure, id, in.ParentID); err != nil {
			return nil, err
		}
		d, err := loadDept(ctx, tx, id, false)
		if err != nil {
			return nil, err
		}
		return &outcome{Value: d, Ident: map[string]any{"id": id}}, nil
	})
}

func (s *Service) deptUpdate(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var raw map[string]json.RawMessage
	if err := decodeArgs(c, &raw); err != nil {
		return nil, err
	}
	var id uuid.UUID
	if err := json.Unmarshal(raw["id"], &id); err != nil {
		return nil, contract.Errorf(contract.CodeInvalidInput, "id 无效")
	}
	return s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		if _, err := loadDept(ctx, tx, id, true); err != nil {
			return nil, err
		}
		if err := s.checkManagedDept(ctx, tx, c, id); err != nil {
			return nil, err
		}
		for _, f := range []struct{ key, col string }{{"leaderId", "leader_id"}, {"supervisorId", "supervisor_id"}} {
			v, ok := raw[f.key]
			if !ok {
				continue
			}
			var l *uuid.UUID
			if err := json.Unmarshal(v, &l); err != nil {
				return nil, contract.Errorf(contract.CodeInvalidInput, "%s 无效", f.key)
			}
			if err := checkUserExists(ctx, tx, f.key, l); err != nil {
				return nil, err
			}
			if _, err := tx.Exec(ctx, `UPDATE platform.department SET `+f.col+` = $2 WHERE id = $1`, id, l); err != nil {
				return nil, err
			}
		}
		for k, col := range map[string]string{"name": "name", "code": "code", "sort": "sort"} {
			v, ok := raw[k]
			if !ok {
				continue
			}
			var val any
			if err := json.Unmarshal(v, &val); err != nil {
				return nil, contract.Errorf(contract.CodeInvalidInput, "%s 无效", k)
			}
			if f, ok := val.(float64); ok {
				val = int(f)
			}
			if _, err := tx.Exec(ctx, `UPDATE platform.department SET `+col+` = $2 WHERE id = $1`, id, val); err != nil {
				return nil, err
			}
		}
		d, err := loadDept(ctx, tx, id, false)
		if err != nil {
			return nil, err
		}
		return &outcome{Value: d, Ident: map[string]any{"id": id}}, nil
	})
}

func (s *Service) deptMove(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		ID       uuid.UUID  `json:"id"`
		ParentID *uuid.UUID `json:"parentId"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	return s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		if _, err := loadDept(ctx, tx, in.ID, true); err != nil {
			return nil, err
		}
		sc, err := adminScope(ctx, tx, c)
		if err != nil {
			return nil, err
		}
		// 分级管理员：被移动的部门是严格下级，新上级在范围内（不能把部门移出范围）
		if err := sc.checkDeptManaged(in.ID); err != nil {
			return nil, err
		}
		if sc != nil && (in.ParentID == nil || !sc.has(*in.ParentID)) {
			return nil, errOutOfScope()
		}
		if err := checkActiveParent(ctx, tx, in.ParentID); err != nil {
			return nil, err
		}
		if err := moveInClosure(ctx, tx, deptClosure, in.ID, in.ParentID); err != nil {
			if errors.Is(err, errCycle) {
				return nil, validation("parentId", reasonInvalid, "不能移到自身或自身的下级部门下")
			}
			return nil, err
		}
		if _, err := tx.Exec(ctx, `UPDATE platform.department SET parent_id = $2 WHERE id = $1`, in.ID, in.ParentID); err != nil {
			return nil, err
		}
		if err := notifyRolesChanged(ctx, tx); err != nil { // 含下级部门的角色绑定随闭包变化
			return nil, err
		}
		d, err := loadDept(ctx, tx, in.ID, false)
		if err != nil {
			return nil, err
		}
		return &outcome{Value: d, Ident: map[string]any{"id": in.ID}}, nil
	})
}

func (s *Service) deptArchive(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	id, err := decodeID(c)
	if err != nil {
		return nil, err
	}
	return s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		if _, err := loadDept(ctx, tx, id, true); err != nil {
			return nil, err
		}
		if err := s.checkManagedDept(ctx, tx, c, id); err != nil {
			return nil, err
		}
		var children int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM platform.department WHERE parent_id = $1 AND status = 'active'`, id).Scan(&children); err != nil {
			return nil, err
		}
		if children > 0 {
			return nil, validation("id", reasonInvalid, fmt.Sprintf("部门下还有 %d 个未归档的下级部门", children))
		}
		if _, err := tx.Exec(ctx, `UPDATE platform.department SET status = 'archived' WHERE id = $1`, id); err != nil {
			return nil, err
		}
		return &outcome{Value: map[string]any{"id": id, "status": deptArchived}}, nil
	})
}

// checkManagedDept 是修改、归档部门的范围检查（ADR-096）：分级管理员只能修改范围的严格下级部门。
func (s *Service) checkManagedDept(ctx context.Context, tx pgx.Tx, c *contract.Call, id uuid.UUID) error {
	sc, err := adminScope(ctx, tx, c)
	if err != nil {
		return err
	}
	return sc.checkDeptManaged(id)
}
