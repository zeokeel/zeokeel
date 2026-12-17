package platform

import (
	"context"
	_ "embed"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 岗位与职级（ADR-070，第 9 章）：platform.position 与 platform.user_position；用户职级 users.level 为主岗位
// level 的冗余，由 set_positions 与 position.update 在同一事务内维护。

type positionOut struct {
	ID          uuid.UUID `json:"id"`
	Code        string    `json:"code"`
	Name        string    `json:"name"`
	Level       int       `json:"level"`
	Status      string    `json:"status"`
	HolderCount int       `json:"holderCount"`
}

// userPosition 是用户所任岗位（user.get / list 的 positions）。
type userPosition struct {
	PositionID   uuid.UUID  `json:"positionId"`
	Code         string     `json:"code"`
	Name         string     `json:"name"`
	Level        int        `json:"level"`
	DepartmentID *uuid.UUID `json:"departmentId"`
	IsPrimary    bool       `json:"isPrimary"`
}

const (
	positionActive   = "active"
	positionArchived = "archived"
)

const positionProps = `"id":{"type":"string","format":"uuid"},"code":{"type":"string"},"name":{"type":"string"},"level":{"type":"integer"},` +
	`"status":{"type":"string","enum":["active","archived"]},"holderCount":{"type":"integer","minimum":0}`

var positionOutSchema = outSchema(positionProps, "id", "code", "name", "level", "status", "holderCount")

const userPositionSchema = `{"type":"object","properties":{"positionId":{"type":"string","format":"uuid"},"code":{"type":"string"},"name":{"type":"string"},` +
	`"level":{"type":"integer"},"departmentId":{"type":["string","null"],"format":"uuid"},"isPrimary":{"type":"boolean"}},` +
	`"required":["positionId","code","name","level","isPrimary"]}`

// 示例中的固定岗位 ID（契约测试按这些 ID 准备数据）。
const (
	exPositionCFO = "0193a5c0-0000-7000-8000-000000000a01"
	exPositionMgr = "0193a5c0-0000-7000-8000-000000000a02"
)

func (s *Service) positionSpecs() []contract.CapabilitySpec {
	codeS := `{"type":"string","pattern":"^[A-Za-z0-9_.-]{1,64}$","description":"岗位编码（审批中按编码引用岗位），字母、数字、_ . -"}`
	nameS := `{"type":"string","minLength":1,"maxLength":100}`
	levelS := `{"type":"integer","minimum":0,"maximum":100,"description":"职级，数值越大越高"}`
	list := querySpec("platform.position.list", "岗位列表", "列出岗位（编码、名称、职级）与任职人数；默认不含已归档岗位。",
		prop("includeArchived", `{"type":"boolean","default":false}`),
		outSchema(`"items":{"type":"array","items":`+positionOutSchema+`}`, "items"), s.positionList, ex("全部岗位", `{}`, ""))
	create := mutationSpec("platform.position.create", "新建岗位", "新建岗位。编码唯一，审批流程中按编码指定岗位审批人。",
		contract.RiskHigh, false, prop("code", codeS)+","+prop("name", nameS)+","+prop("level", levelS),
		positionOutSchema, []string{"code", "name"}, s.positionCreate,
		ex("新建人事业务伙伴岗位", `{"code":"HRBP","name":"人事业务伙伴","level":4}`, ""))
	create.Annotations = contract.Annotations{}
	update := mutationSpec("platform.position.update", "修改岗位", "修改岗位编码、名称或职级。修改职级时，以该岗位为主岗位的人员职级随之更新。",
		contract.RiskHigh, true, prop("id", uuidType)+","+prop("code", codeS)+","+prop("name", nameS)+","+prop("level", levelS),
		positionOutSchema, []string{"id"}, s.positionUpdate,
		ex("调整职级", `{"id":"`+exPositionMgr+`","level":6}`, ""))
	archive := mutationSpec("platform.position.archive", "归档岗位", "归档岗位：不再出现在岗位列表中，也不能再任命；已任职人员保持不变。",
		contract.RiskHigh, true, prop("id", uuidType), positionOutSchema, []string{"id"}, s.positionArchive,
		ex("归档岗位", `{"id":"`+exPositionCFO+`"}`, ""))
	assignS := `{"type":"array","maxItems":20,"description":"所任岗位（整体替换）；只能有一个主岗位，未指定时第一个为主岗位","items":{"type":"object","properties":{` +
		`"positionId":{"type":"string","format":"uuid"},"departmentId":{"type":["string","null"],"format":"uuid","description":"任职部门（可省略）"},` +
		`"isPrimary":{"type":"boolean"}},"required":["positionId"],"additionalProperties":false}}`
	set := mutationSpec("platform.user.set_positions", "设置人员岗位", "整体替换人员所任岗位（可多岗，可指定任职部门）。人员职级取主岗位的职级；岗位清空时职级为 0。",
		contract.RiskHigh, true, prop("userId", uuidType)+","+prop("positions", assignS),
		outSchema(`"userId":{"type":"string","format":"uuid"},"level":{"type":"integer"},"positions":{"type":"array","items":`+userPositionSchema+`}`,
			"userId", "level", "positions"),
		[]string{"userId", "positions"}, s.userSetPositions,
		ex("任命为部门经理", `{"userId":"`+exUserZhang+`","positions":[{"positionId":"`+exPositionMgr+`","departmentId":"`+exDeptSales+`","isPrimary":true}]}`, ""))
	return []contract.CapabilitySpec{list, create, update, archive, set}
}

//go:embed positions.sql
var positionSQLText string

var positionSQL = parseNamedSQL(positionSQLText)

// positionQ 返回 positions.sql 中的语句。
func positionQ(name string) string { return namedQ(positionSQL, "positions.sql", name) }

func scanPosition(row pgx.Row) (*positionOut, error) {
	var p positionOut
	err := row.Scan(&p.ID, &p.Code, &p.Name, &p.Level, &p.Status, &p.HolderCount)
	return &p, err
}

func loadPosition(ctx context.Context, tx pgx.Tx, id uuid.UUID, lock bool) (*positionOut, error) {
	q := positionQ("position_get")
	if lock {
		q = positionQ("position_get_for_update")
	}
	p, err := scanPosition(tx.QueryRow(ctx, q, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, notFound("岗位")
	}
	return p, err
}

// duplicateCode 把岗位编码唯一约束冲突转换为字段错误。
func duplicateCode(err error) error {
	var pe *pgconn.PgError
	if errors.As(err, &pe) && pe.Code == "23505" {
		return validation("code", reasonDuplicate, "岗位编码已存在")
	}
	return err
}

func (s *Service) positionList(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		IncludeArchived bool `json:"includeArchived"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	items := []*positionOut{}
	err := s.read(ctx, c, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, positionQ("position_list"), in.IncludeArchived)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			p, err := scanPosition(rows)
			if err != nil {
				return err
			}
			items = append(items, p)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	return result(map[string]any{"items": items}), nil
}

func (s *Service) positionCreate(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		Code  string `json:"code"`
		Name  string `json:"name"`
		Level int    `json:"level"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	return s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		id, now := s.d.NewID(), s.d.Now()
		if _, err := tx.Exec(ctx, positionQ("position_insert"), id, in.Code, in.Name, in.Level, now); err != nil {
			return nil, duplicateCode(err)
		}
		p, err := loadPosition(ctx, tx, id, false)
		if err != nil {
			return nil, err
		}
		return &outcome{Value: p, Ident: map[string]any{"id": id}}, nil
	})
}

func (s *Service) positionUpdate(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		ID    uuid.UUID `json:"id"`
		Code  *string   `json:"code"`
		Name  *string   `json:"name"`
		Level *int      `json:"level"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	return s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		if _, err := loadPosition(ctx, tx, in.ID, true); err != nil {
			return nil, err
		}
		if _, err := tx.Exec(ctx, positionQ("position_update"), in.ID, in.Code, in.Name, in.Level, s.d.Now()); err != nil {
			return nil, duplicateCode(err)
		}
		if in.Level != nil {
			if _, err := tx.Exec(ctx, positionQ("position_sync_primary_level"), in.ID, *in.Level, s.d.Now()); err != nil {
				return nil, err
			}
		}
		p, err := loadPosition(ctx, tx, in.ID, false)
		if err != nil {
			return nil, err
		}
		return &outcome{Value: p, Ident: map[string]any{"id": in.ID}}, nil
	})
}

func (s *Service) positionArchive(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	id, err := decodeID(c)
	if err != nil {
		return nil, err
	}
	return s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		if _, err := loadPosition(ctx, tx, id, true); err != nil {
			return nil, err
		}
		if _, err := tx.Exec(ctx, positionQ("position_archive"), id, s.d.Now()); err != nil {
			return nil, err
		}
		p, err := loadPosition(ctx, tx, id, false)
		if err != nil {
			return nil, err
		}
		return &outcome{Value: p, Ident: map[string]any{"id": id}}, nil
	})
}

type positionAssign struct {
	PositionID   uuid.UUID  `json:"positionId"`
	DepartmentID *uuid.UUID `json:"departmentId"`
	IsPrimary    bool       `json:"isPrimary"`
}

func (s *Service) userSetPositions(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		UserID    uuid.UUID        `json:"userId"`
		Positions []positionAssign `json:"positions"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	primaries := 0
	for _, p := range in.Positions {
		if p.IsPrimary {
			primaries++
		}
	}
	if primaries > 1 {
		return nil, validation("positions", reasonInvalid, "只能有一个主岗位")
	}
	if primaries == 0 && len(in.Positions) > 0 {
		in.Positions[0].IsPrimary = true
	}
	return s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		if _, _, err := lockUser(ctx, tx, in.UserID); err != nil {
			return nil, err
		}
		level := 0
		for _, p := range in.Positions {
			var status string
			var lv int
			err := tx.QueryRow(ctx, positionQ("position_status_level"), p.PositionID).Scan(&status, &lv)
			if errors.Is(err, pgx.ErrNoRows) || (err == nil && status != positionActive) {
				return nil, validation("positions", reasonNotFound, "岗位不存在或已归档")
			}
			if err != nil {
				return nil, err
			}
			if p.DepartmentID != nil {
				var ok bool
				if err := tx.QueryRow(ctx, positionQ("department_active_exists"), *p.DepartmentID).Scan(&ok); err != nil {
					return nil, err
				}
				if !ok {
					return nil, validation("positions", reasonNotFound, "任职部门不存在或已归档")
				}
			}
			if p.IsPrimary {
				level = lv
			}
		}
		if _, err := tx.Exec(ctx, positionQ("user_positions_clear"), in.UserID); err != nil {
			return nil, err
		}
		for _, p := range in.Positions {
			if _, err := tx.Exec(ctx, positionQ("user_position_insert"), in.UserID, p.PositionID, p.DepartmentID, p.IsPrimary); err != nil {
				return nil, err
			}
		}
		if _, err := tx.Exec(ctx, positionQ("user_level_set"), in.UserID, level, s.d.Now()); err != nil {
			return nil, err
		}
		ps, err := loadUserPositions(ctx, tx, []uuid.UUID{in.UserID})
		if err != nil {
			return nil, err
		}
		list := ps[in.UserID]
		if list == nil {
			list = []userPosition{}
		}
		return &outcome{Value: map[string]any{"userId": in.UserID, "level": level, "positions": list},
			Ident: map[string]any{"userId": in.UserID, "level": level}}, nil
	})
}

// loadUserPositions 读取用户所任岗位：主岗位在前，其后按职级从高到低。
func loadUserPositions(ctx context.Context, tx pgx.Tx, ids []uuid.UUID) (map[uuid.UUID][]userPosition, error) {
	rows, err := tx.Query(ctx, positionQ("user_positions_load"), ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[uuid.UUID][]userPosition{}
	for rows.Next() {
		var uid uuid.UUID
		var p userPosition
		if err := rows.Scan(&uid, &p.PositionID, &p.Code, &p.Name, &p.Level, &p.DepartmentID, &p.IsPrimary); err != nil {
			return nil, err
		}
		out[uid] = append(out[uid], p)
	}
	return out, rows.Err()
}

// SyncPosition 是组织同步得到的一个岗位（按编码引用，ADR-078 的 positionMap 映射结果）。
type SyncPosition struct {
	Code    string
	DeptID  *uuid.UUID // 任职部门，可空
	Primary bool
}

// SyncSetUserPositions 以 system 身份整体替换用户的岗位（组织同步用，审计 source = org_sync）：
// 编码不存在的岗位自动新建（名称取编码、职级 0，管理员可再修改）；已归档岗位的编码跳过；
// 未标主岗位时第一个为主岗位；users.level 取主岗位职级（没有岗位为 0）。与现状相同时不写入。
// ps 为空表示清空该用户的岗位；调用方只应在目录配置了岗位映射时调用，避免覆盖手工维护的岗位。
func (s *Service) SyncSetUserPositions(ctx context.Context, userID uuid.UUID, ps []SyncPosition) error {
	type key struct {
		code string
		dept uuid.UUID
	}
	norm := func(list []SyncPosition) []SyncPosition {
		seen := map[key]bool{}
		var out []SyncPosition
		for _, p := range list {
			k := key{p.Code, uuid.Nil}
			if p.DeptID != nil {
				k.dept = *p.DeptID
			}
			if p.Code == "" || seen[k] {
				continue
			}
			seen[k] = true
			out = append(out, p)
		}
		primary := -1
		for i := range out {
			if out[i].Primary && primary < 0 {
				primary = i
			}
			out[i].Primary = false
		}
		if primary < 0 && len(out) > 0 {
			primary = 0
		}
		if primary >= 0 {
			out[primary].Primary = true
		}
		return out
	}
	// 先读：去掉已归档岗位，与现状比较
	var want []SyncPosition
	same := false
	if err := s.syncRead(ctx, func(ctx context.Context, tx pgx.Tx) error {
		codes := make([]string, 0, len(ps))
		for _, p := range ps {
			codes = append(codes, p.Code)
		}
		archived := map[string]bool{}
		rows, err := tx.Query(ctx, positionQ("position_archived_codes"), codes)
		if err != nil {
			return err
		}
		for rows.Next() {
			var c string
			if err := rows.Scan(&c); err != nil {
				rows.Close()
				return err
			}
			archived[c] = true
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		var kept []SyncPosition
		for _, p := range ps {
			if !archived[p.Code] {
				kept = append(kept, p)
			}
		}
		want = norm(kept)
		cur, err := loadUserPositions(ctx, tx, []uuid.UUID{userID})
		if err != nil {
			return err
		}
		have := map[key]bool{}
		for _, p := range cur[userID] {
			k := key{p.Code, uuid.Nil}
			if p.DepartmentID != nil {
				k.dept = *p.DepartmentID
			}
			have[k] = p.IsPrimary
		}
		if len(have) != len(want) {
			return nil
		}
		for _, p := range want {
			k := key{p.Code, uuid.Nil}
			if p.DeptID != nil {
				k.dept = *p.DeptID
			}
			if pr, ok := have[k]; !ok || pr != p.Primary {
				return nil
			}
		}
		same = true
		return nil
	}); err != nil {
		return fmt.Errorf("读取用户岗位: %w", err)
	}
	if same {
		return nil
	}
	codes := make([]string, 0, len(want))
	for _, p := range want {
		codes = append(codes, p.Code)
	}
	return s.syncWrite(ctx, "platform.user.set_positions", map[string]any{"id": userID, "positions": codes}, func(ctx context.Context, tx pgx.Tx) (any, error) {
		if _, _, err := lockUser(ctx, tx, userID); err != nil {
			return nil, err
		}
		now := s.d.Now()
		level := 0
		ids := make([]uuid.UUID, len(want))
		for i, p := range want {
			var lv int
			err := tx.QueryRow(ctx, positionQ("position_upsert_by_code"),
				s.d.NewID(), p.Code, now).Scan(&ids[i], &lv)
			if err != nil {
				return nil, err
			}
			if p.Primary {
				level = lv
			}
		}
		if _, err := tx.Exec(ctx, positionQ("user_positions_clear"), userID); err != nil {
			return nil, err
		}
		for i, p := range want {
			if _, err := tx.Exec(ctx, positionQ("user_position_insert"), userID, ids[i], p.DeptID, p.Primary); err != nil {
				return nil, err
			}
		}
		if _, err := tx.Exec(ctx, positionQ("user_level_set"), userID, level, now); err != nil {
			return nil, err
		}
		return map[string]any{"id": userID, "level": level}, nil
	})
}
