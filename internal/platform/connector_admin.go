package platform

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/store"
)

// 连接器目录（管理端，第 23.5.7.5 节，ADR-382、383）：同步磁盘、开放范围、选项、使用情况与连通性。

// connectorProbeFunc 检查到某个主机 443 端口的网络（连通性检查）；测试可替换。
type connectorProbeFunc func(ctx context.Context, host string) error

var defaultConnectorProbe connectorProbeFunc = func(ctx context.Context, host string) error {
	d := net.Dialer{Timeout: 5 * time.Second}
	conn, err := d.DialContext(ctx, "tcp", net.JoinHostPort(host, "443"))
	if err != nil {
		return err
	}
	return conn.Close()
}

// SetConnectorProbe 替换连通性检查（测试用；nil 恢复默认的 TCP 443 检查）。
func (s *Service) SetConnectorProbe(fn func(ctx context.Context, host string) error) {
	s.conn.mu.Lock()
	defer s.conn.mu.Unlock()
	s.conn.probe = fn
}

func (s *Service) connectorProbe() connectorProbeFunc {
	s.conn.mu.RLock()
	defer s.conn.mu.RUnlock()
	if s.conn.probe != nil {
		return s.conn.probe
	}
	return defaultConnectorProbe
}

// syncConnectorPackagesTx 让 connector_package 与磁盘一致（ADR-382）。
func syncConnectorPackagesTx(ctx context.Context, tx pgx.Tx, all []ConnectorPackage, now time.Time) error {
	if _, err := tx.Exec(ctx, connQ("pkg_clear_current")); err != nil {
		return fmt.Errorf("同步连接器包: %w", err)
	}
	keys := []string{}
	for _, p := range all {
		m := p.Manifest
		b, err := json.Marshal(m)
		if err != nil {
			return fmt.Errorf("编码连接器清单: %w", err)
		}
		var imported *time.Time
		if !p.ImportedAt.IsZero() {
			t := p.ImportedAt
			imported = &t
		}
		if _, err := tx.Exec(ctx, connQ("pkg_upsert"), m.Name, m.Version, p.SHA256, m.License, b, p.Current, imported, now); err != nil {
			return fmt.Errorf("同步连接器包 %s %s: %w", m.Name, m.Version, err)
		}
		keys = append(keys, m.Name+"@"+m.Version)
	}
	if _, err := tx.Exec(ctx, connQ("pkg_delete_missing"), keys); err != nil {
		return fmt.Errorf("清理已删除的连接器包: %w", err)
	}
	return nil
}

func (s *Service) syncConnectorPackages(ctx context.Context) ([]ConnectorPackage, error) {
	dir := s.ConnectorsDir()
	var all []ConnectorPackage
	if dir != "" {
		var err error
		if all, err = ListConnectors(dir); err != nil {
			return nil, err
		}
	}
	err := store.InTx(ctx, s.d.DB, store.TxOptions{Role: store.RolePlatformRW}, func(ctx context.Context, tx pgx.Tx) error {
		return syncConnectorPackagesTx(ctx, tx, all, s.d.Now())
	})
	return all, mapDBError(err)
}

type connectorGrantView struct {
	SubjectType string     `json:"subjectType"`
	SubjectID   *uuid.UUID `json:"subjectId,omitempty"`
	Label       string     `json:"label"`
}

func loadConnectorGrants(ctx context.Context, tx pgx.Tx) (map[string][]connectorGrantView, error) {
	rows, err := tx.Query(ctx, connQ("grants_all"))
	if err != nil {
		return nil, fmt.Errorf("读取开放范围: %w", err)
	}
	defer rows.Close()
	out := map[string][]connectorGrantView{}
	for rows.Next() {
		var n string
		var g connectorGrantView
		if err := rows.Scan(&n, &g.SubjectType, &g.SubjectID, &g.Label); err != nil {
			return nil, err
		}
		if g.SubjectType == "all" {
			g.Label = "全员"
		} else if g.Label == "" {
			g.Label = "（已删除）"
		}
		out[n] = append(out[n], g)
	}
	return out, rows.Err()
}

// catalogItems 生成连接器目录（当前版本一行，附全部版本）。
func (s *Service) catalogItemsTx(ctx context.Context, tx pgx.Tx, all []ConnectorPackage, only string) ([]map[string]any, error) {
	grants, err := loadConnectorGrants(ctx, tx)
	if err != nil {
		return nil, err
	}
	opts, err := loadConnectorOptions(ctx, tx)
	if err != nil {
		return nil, err
	}
	apps, err := s.enterpriseAppConfiguredTx(ctx, tx)
	if err != nil {
		return nil, err
	}
	versions := map[string][]any{}
	var cur []ConnectorPackage
	for _, p := range all {
		versions[p.Manifest.Name] = append(versions[p.Manifest.Name], map[string]any{
			"version": p.Manifest.Version, "importedAt": timePtrString(nonZeroTime(p.ImportedAt)), "current": p.Current})
		if p.Current && (only == "" || p.Manifest.Name == only) {
			cur = append(cur, p)
		}
	}
	names := make([]string, 0, len(cur))
	for _, p := range cur {
		names = append(names, p.Manifest.Name)
	}
	usage := map[string][3]int64{}
	rows, err := tx.Query(ctx, connQ("usage_all"), names, s.d.Now().Add(-7*24*time.Hour))
	if err != nil {
		return nil, fmt.Errorf("读取连接器使用情况: %w", err)
	}
	for rows.Next() {
		var n string
		var u [3]int64
		if err := rows.Scan(&n, &u[0], &u[1], &u[2]); err != nil {
			rows.Close()
			return nil, err
		}
		usage[n] = u
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	items := []map[string]any{}
	for _, p := range cur {
		m := p.Manifest
		var app any
		if m.EnterpriseApp != "" {
			app = map[string]any{"kind": m.EnterpriseApp, "title": enterpriseAppItemTitle(m.EnterpriseApp), "configured": apps[m.EnterpriseApp]}
		}
		gs := grants[m.Name]
		if gs == nil {
			gs = []connectorGrantView{}
		}
		o := optionsOf(opts, m.Name)
		u := usage[m.Name]
		probs := p.Problems
		if probs == nil {
			probs = []string{}
		}
		items = append(items, map[string]any{
			"name": m.Name, "title": m.Title, "vendor": m.Vendor, "description": m.Description, "version": m.Version, "license": m.License,
			"iconData": p.IconData, "versions": versions[m.Name], "problems": probs, "enterpriseApp": app,
			"supportsPersonal": m.SupportsPersonal(), "supportsOrg": m.SupportsOrg(), "grants": gs,
			"options": map[string]any{"enabled": o.Enabled, "allowPersonalAuth": o.AllowPersonalAuth, "allowSessionRule": o.AllowSessionRule},
			"usage":   map[string]any{"connected": u[0], "calls7d": u[1], "outbound7d": u[2]},
			"skills":  connectorSkillItems(p), // 随连接器提供的技能（ADR-419）
		})
	}
	return items, nil
}

func nonZeroTime(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	return &t
}

const connectorCatalogItemSchema = `{"type":"object","properties":{"name":{"type":"string"},"title":{"type":"string"},"version":{"type":"string"},"license":{"type":"string"},` +
	`"versions":{"type":"array"},"problems":{"type":"array","items":{"type":"string"}},"enterpriseApp":{"type":["object","null"]},` +
	`"supportsPersonal":{"type":"boolean"},"supportsOrg":{"type":"boolean"},"grants":{"type":"array"},"options":{"type":"object"},"usage":{"type":"object"}},` +
	`"required":["name","title","version","license","grants","options","usage"]}`

func (s *Service) connectorAdminSpecs() []contract.CapabilitySpec {
	catalog := querySpec("platform.connector.catalog", "连接器目录",
		"列出已导入的连接器（按磁盘 connectors.dir 同步）：版本、许可证、问题、需要的企业应用、开放范围、选项与使用情况；没有导入时给出导入命令。",
		"", outSchema(`"dir":{"type":"string"},"importCommand":{"type":"string"},"items":{"type":"array","items":`+connectorCatalogItemSchema+`}`, "dir", "importCommand", "items"),
		s.connectorCatalog, ex("连接器目录", `{}`, ""))
	uiOnly(&catalog)
	grantItem := `{"type":"object","properties":{"subjectType":{"type":"string","enum":["all","department","group"]},"subjectId":` + uuidType + `},"required":["subjectType"],"additionalProperties":false}`
	grant := mutationSpec("platform.connector.grant.set", "设置连接器开放范围",
		"整体替换一个连接器的开放范围：全员、部门（含下级部门）或用户组；空列表表示全员（默认，ADR-493）。要停用连接器用 platform.connector.options.set 的 enabled。",
		contract.RiskMedium, true, connectorNameIn+","+prop("grants", `{"type":"array","maxItems":200,"items":`+grantItem+`}`),
		connectorCatalogItemSchema, []string{"name", "grants"}, s.connectorGrantSet,
		ex("开放给全员", `{"name":"demo","grants":[{"subjectType":"all"}]}`, ""))
	grant.Confirm = contract.ConfirmNone
	uiOnly(&grant)
	options := mutationSpec("platform.connector.options.set", "设置连接器选项",
		"是否启用（默认启用；关闭后员工不能授权和使用，ADR-493）、是否允许员工用个人账号授权（默认不允许，只对同时支持公司凭据与个人授权的连接器有意义）、是否允许\"这次对话里不用再问\"。",
		contract.RiskMedium, false, connectorNameIn+","+prop("enabled", `{"type":"boolean"}`)+","+prop("allowPersonalAuth", `{"type":"boolean"}`)+","+prop("allowSessionRule", `{"type":"boolean"}`),
		connectorCatalogItemSchema, []string{"name"}, s.connectorOptionsSet, ex("允许员工个人授权", `{"name":"demo","allowPersonalAuth":true}`, ""))
	options.Confirm = contract.ConfirmNone
	uiOnly(&options)
	check := querySpec("platform.connector.check", "检查连接器连通性",
		"从平台服务器检查到连接器厂商域名的网络是否通畅（连接器运行时必须能访问厂商服务）。", connectorNameIn,
		outSchema(`"ok":{"type":"boolean"},"items":{"type":"array","items":{"type":"object","properties":{"domain":{"type":"string"},"ok":{"type":"boolean"},"message":{"type":"string"}}}}`, "ok", "items"),
		s.connectorCheck, ex("检查演示连接器", `{"name":"demo"}`, ""))
	check.Input = json.RawMessage(objSchema(connectorNameIn, "name"))
	uiOnly(&check)
	return []contract.CapabilitySpec{catalog, grant, options, check}
}

func connectorImportCommand() string {
	return "zeokeel connector import zeokeel-connectors-<日期>.tar"
}

func (s *Service) connectorCatalog(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	all, err := s.syncConnectorPackages(ctx)
	if err != nil {
		return nil, err
	}
	var items []map[string]any
	err = s.read(ctx, c, func(ctx context.Context, tx pgx.Tx) error {
		items, err = s.catalogItemsTx(ctx, tx, all, "")
		return err
	})
	if err != nil {
		return nil, err
	}
	return result(map[string]any{"dir": s.ConnectorsDir(), "importCommand": connectorImportCommand(), "items": items}), nil
}

func (s *Service) catalogItemOf(ctx context.Context, tx pgx.Tx, name string) (map[string]any, error) {
	all, err := ListConnectors(s.ConnectorsDir())
	if err != nil {
		return nil, err
	}
	items, err := s.catalogItemsTx(ctx, tx, all, name)
	if err != nil {
		return nil, err
	}
	if len(items) == 0 {
		return nil, notFound("连接器")
	}
	return items[0], nil
}

func (s *Service) requireImportedConnector(name string) (*ConnectorPackage, error) {
	pkgs, err := s.currentConnectors()
	if err != nil {
		return nil, err
	}
	p, ok := pkgs[name]
	if !ok {
		return nil, notFound("连接器")
	}
	return &p, nil
}

func (s *Service) connectorGrantSet(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		Name   string `json:"name"`
		Grants []struct {
			SubjectType string     `json:"subjectType"`
			SubjectID   *uuid.UUID `json:"subjectId"`
		} `json:"grants"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	if _, err := s.requireImportedConnector(in.Name); err != nil {
		return nil, err
	}
	for _, g := range in.Grants {
		if (g.SubjectType == "all") != (g.SubjectID == nil) {
			return nil, validation("grants", reasonInvalid, "全员不需要指定对象；部门、用户组必须指定是哪一个")
		}
	}
	return s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		if _, err := tx.Exec(ctx, connQ("grants_clear"), in.Name); err != nil {
			return nil, fmt.Errorf("清除开放范围: %w", err)
		}
		now := s.d.Now()
		var summary []string
		for _, g := range in.Grants {
			if g.SubjectID != nil {
				var ok bool
				if err := tx.QueryRow(ctx, connQ("subject_exists"), g.SubjectType, *g.SubjectID).Scan(&ok); err != nil {
					return nil, fmt.Errorf("校验开放对象: %w", err)
				}
				if !ok {
					return nil, validation("grants", reasonInvalid, "要开放的部门或用户组不存在（可能已被删除）")
				}
				summary = append(summary, g.SubjectType+":"+g.SubjectID.String())
			} else {
				summary = append(summary, "all")
			}
			if _, err := tx.Exec(ctx, connQ("grant_insert"), in.Name, g.SubjectType, g.SubjectID, c.Principal.UserID, now); err != nil {
				return nil, fmt.Errorf("保存开放范围: %w", err)
			}
		}
		item, err := s.catalogItemOf(ctx, tx, in.Name)
		if err != nil {
			return nil, err
		}
		sum := map[string]any{"name": in.Name, "grants": strings.Join(summary, ",")}
		return &outcome{Value: item, Ident: sum, Summary: sum}, nil
	})
}

func (s *Service) connectorOptionsSet(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		Name              string `json:"name"`
		Enabled           *bool  `json:"enabled"`
		AllowPersonalAuth *bool  `json:"allowPersonalAuth"`
		AllowSessionRule  *bool  `json:"allowSessionRule"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	if _, err := s.requireImportedConnector(in.Name); err != nil {
		return nil, err
	}
	return s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		opts, err := loadConnectorOptions(ctx, tx)
		if err != nil {
			return nil, err
		}
		o := optionsOf(opts, in.Name)
		if in.Enabled != nil {
			o.Enabled = *in.Enabled
		}
		if in.AllowPersonalAuth != nil {
			o.AllowPersonalAuth = *in.AllowPersonalAuth
		}
		if in.AllowSessionRule != nil {
			o.AllowSessionRule = *in.AllowSessionRule
		}
		if _, err := tx.Exec(ctx, connQ("option_upsert"), in.Name, o.AllowPersonalAuth, o.AllowSessionRule, c.Principal.UserID, s.d.Now(), o.Enabled); err != nil {
			return nil, fmt.Errorf("保存连接器选项: %w", err)
		}
		item, err := s.catalogItemOf(ctx, tx, in.Name)
		if err != nil {
			return nil, err
		}
		sum := map[string]any{"name": in.Name, "enabled": o.Enabled, "allowPersonalAuth": o.AllowPersonalAuth, "allowSessionRule": o.AllowSessionRule}
		return &outcome{Value: item, Ident: sum, Summary: sum}, nil
	})
}

func (s *Service) connectorCheck(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		Name string `json:"name"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	p, err := s.requireImportedConnector(in.Name)
	if err != nil {
		return nil, err
	}
	items := []any{}
	ok := true
	probe := s.connectorProbe()
	for _, d := range p.Manifest.Domains {
		pctx, cancel := context.WithTimeout(ctx, 6*time.Second)
		perr := probe(pctx, d)
		cancel()
		msg := "可以访问"
		if perr != nil {
			ok = false
			msg = "服务器访问不到 " + d + "，请检查网络或代理设置（连接器运行时需要访问厂商服务）"
		}
		items = append(items, map[string]any{"domain": d, "ok": perr == nil, "message": msg})
	}
	return result(map[string]any{"ok": ok, "items": items}), nil
}
