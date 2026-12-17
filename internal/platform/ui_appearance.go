package platform

import (
	"context"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"regexp"

	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 自定义背景图与全站默认外观（第八轮 r8glass，ADR-437 上传与存储、ADR-438 偏好与全站默认）。
// 存储在 platform.ui_appearance（第 4.5.1 节）：'site' 一行保存全站默认外观与全站背景图，
// 'user:<用户 ID>' 保存个人背景图。个人的外观选择（背景、模糊、暗化）仍是界面偏好（platform.ui.preferences）。

//go:embed ui_appearance.sql
var uiAppearanceSQLText string

var uiAppearanceSQL = parseNamedSQL(uiAppearanceSQLText)

func uiAppQ(name string) string { return namedQ(uiAppearanceSQL, "ui_appearance.sql", name) }

const siteAppearanceScope = "site"

// 内置背景的 ID（aurora、ridge、ripple、mist、prism、paper）由前端提供图样。
var reAppearanceBackground = regexp.MustCompile(`^(plain|custom|builtin:(aurora|ridge|ripple|mist|prism|paper))$`)

func validAppearanceBackground(s string) bool { return reAppearanceBackground.MatchString(s) }

// appearanceSchema 是外观设置的 Schema（全站默认；个人偏好由前端按同一形状保存）。
const appearanceSchema = `{"type":"object","properties":{` +
	`"background":{"type":"string","pattern":"^(plain|custom|builtin:(aurora|ridge|ripple|mist|prism|paper))$","description":"plain 纯色；custom 自定义图片；builtin:<id> 内置背景"},` +
	`"blur":{"type":"integer","minimum":0,"maximum":40,"description":"背景模糊（px）"},` +
	`"dim":{"type":"integer","minimum":0,"maximum":80,"description":"背景暗化（%）"}},` +
	`"required":["background","blur","dim"],"additionalProperties":false}`

const bgStatsSchema = `{"type":"object","properties":{"min":{"type":"number"},"max":{"type":"number"},"mean":{"type":"number"}}}`

func (s *Service) uiAppearanceSpecs() []contract.CapabilitySpec {
	scopeS := `{"type":"string","enum":["me","site"],"description":"me 本人的背景图；site 全站背景图"}`
	get := querySpec("platform.ui.background.get", "读取背景图", "读取本人或全站的自定义背景图（服务端重编码后的 JPEG）。没有图片时 dataUri 为 null。",
		prop("scope", scopeS),
		outSchema(`"dataUri":{"type":["string","null"]},"version":{"type":["string","null"]},"width":{"type":"integer"},"height":{"type":"integer"},"stats":`+bgStatsSchema, "dataUri"),
		s.backgroundGet, ex("读取本人的背景图", `{"scope":"me"}`, ""))
	get.Input = json.RawMessage(objSchema(prop("scope", scopeS), "scope"))
	uiOnly(&get)

	set := mutationSpec("platform.ui.background.set", "设置背景图",
		"上传本人（scope=me）或全站（scope=site，仅平台管理员）的背景图：PNG 或 JPEG，不超过 3 MB，长边至少 640 像素；"+
			"服务端缩放到长边不超过 1920 并重编码为 JPEG。dataUri 为 null 表示删除该图片。",
		contract.RiskLow, true,
		prop("scope", scopeS)+","+prop("dataUri", `{"type":["string","null"],"maxLength":4400000,"description":"data:image/png|jpeg;base64,…；null 删除"}`),
		outSchema(`"version":{"type":["string","null"]},"width":{"type":"integer"},"height":{"type":"integer"},"bytes":{"type":"integer"},"stats":`+bgStatsSchema, "version"),
		[]string{"scope", "dataUri"}, s.backgroundSet,
		ex("删除本人的背景图", `{"scope":"me","dataUri":null}`, `{"version":null}`))
	uiOnly(&set)
	set.Scopes = []string{"platform:write"}

	def := mutationSpec("platform.ui.appearance.default.set", "设置全站默认外观",
		"设置员工未自行选择时使用的默认外观（背景、模糊、暗化）；appearance 为 null 表示清除默认（恢复纯色）。选择自定义图片前需先上传全站背景图。",
		contract.RiskLow, true,
		prop("appearance", `{"oneOf":[{"type":"null"},`+appearanceSchema+`]}`),
		outSchema(`"appearance":{"type":["object","null"]}`, "appearance"),
		[]string{"appearance"}, s.appearanceDefaultSet,
		ex("全站默认使用内置背景", `{"appearance":{"background":"builtin:aurora","blur":16,"dim":20}}`, `{"appearance":{"background":"builtin:aurora","blur":16,"dim":20}}`))
	uiOnly(&def)
	return []contract.CapabilitySpec{get, set, def}
}

// backgroundScope 把输入的 scope 转为存储行的 scope；site 的写入要求平台管理员。
func (s *Service) backgroundScope(ctx context.Context, c *contract.Call, scope string, write bool) (string, error) {
	switch scope {
	case "me":
		return "user:" + c.Principal.UserID.String(), nil
	case "site":
		if write {
			ok, err := s.isPlatformAdmin(ctx, c.Principal.UserID)
			if err != nil {
				return "", err
			}
			if !ok {
				return "", contract.Errorf(contract.CodeForbidden, "只有平台管理员可以设置全站背景图")
			}
		}
		return siteAppearanceScope, nil
	}
	return "", validation("scope", reasonInvalid, "scope 只能是 me 或 site")
}

func (s *Service) backgroundGet(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		Scope string `json:"scope"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	scope, err := s.backgroundScope(ctx, c, in.Scope, false)
	if err != nil {
		return nil, err
	}
	out := map[string]any{"dataUri": nil}
	err = s.read(ctx, c, func(ctx context.Context, tx pgx.Tx) error {
		var data []byte
		var ver string
		var w, h int
		var stats json.RawMessage
		err := tx.QueryRow(ctx, uiAppQ("bg_get"), scope).Scan(&data, &ver, &w, &h, &stats)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		out = map[string]any{"dataUri": "data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(data),
			"version": ver, "width": w, "height": h, "stats": stats}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result(out), nil
}

func (s *Service) backgroundSet(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		Scope   string  `json:"scope"`
		DataURI *string `json:"dataUri"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	scope, err := s.backgroundScope(ctx, c, in.Scope, true)
	if err != nil {
		return nil, err
	}
	var bg *bgImage
	if in.DataURI != nil {
		// 解码与缩放在事务外完成，不占用数据库连接
		if bg, err = processBackgroundDataURI(*in.DataURI); err != nil {
			return nil, err
		}
	}
	return s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		user, now := c.Principal.UserID, s.d.Now()
		if bg == nil {
			q := uiAppQ("bg_delete_user")
			args := []any{scope}
			if scope == siteAppearanceScope {
				q, args = uiAppQ("bg_delete_site"), []any{user, now}
			}
			if _, err := tx.Exec(ctx, q, args...); err != nil {
				return nil, err
			}
			audit, _ := json.Marshal(map[string]any{"scope": in.Scope, "dataUri": nil})
			return &outcome{Value: map[string]any{"version": nil}, Ident: map[string]any{"scope": in.Scope, "version": nil}, AuditArgs: audit}, nil
		}
		stats, err := json.Marshal(bg.Stats)
		if err != nil {
			return nil, err
		}
		if _, err := tx.Exec(ctx, uiAppQ("bg_upsert"), scope, bg.Data, bg.Version, bg.Width, bg.Height, stats, user, now); err != nil {
			return nil, err
		}
		v := map[string]any{"version": bg.Version, "width": bg.Width, "height": bg.Height, "bytes": len(bg.Data), "stats": bg.Stats}
		// 审计与幂等行不保存图片数据
		audit, _ := json.Marshal(map[string]any{"scope": in.Scope, "dataUriBytes": len(*in.DataURI)})
		return &outcome{Value: v, Ident: v, AuditArgs: audit}, nil
	})
}

func (s *Service) appearanceDefaultSet(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		Appearance json.RawMessage `json:"appearance"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	var app *struct {
		Background string `json:"background"`
		Blur       int    `json:"blur"`
		Dim        int    `json:"dim"`
	}
	if len(in.Appearance) > 0 && string(in.Appearance) != "null" {
		if err := json.Unmarshal(in.Appearance, &app); err != nil {
			return nil, contract.Wrap(contract.CodeInvalidInput, err, "参数格式错误")
		}
		// inputSchema 已限定取值，此处防御直接调用
		if !validAppearanceBackground(app.Background) || app.Blur < 0 || app.Blur > 40 || app.Dim < 0 || app.Dim > 80 {
			return nil, validation("appearance", reasonInvalid, "外观设置不合法")
		}
	}
	return s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		var hasImage bool
		err := tx.QueryRow(ctx, uiAppQ("site_lock")).Scan(&hasImage)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return nil, err
		}
		var stored any // nil → SQL NULL
		var out any
		if app != nil {
			if app.Background == "custom" && !hasImage {
				return nil, validation("appearance.background", reasonInvalid, "还没有上传全站背景图，请先上传图片再选择「自定义图片」")
			}
			b, err := json.Marshal(app)
			if err != nil {
				return nil, err
			}
			stored, out = b, app
		}
		if _, err := tx.Exec(ctx, uiAppQ("site_appearance_upsert"), stored, c.Principal.UserID, s.d.Now()); err != nil {
			return nil, err
		}
		return &outcome{Value: map[string]any{"appearance": out}}, nil
	})
}

// siteAppearanceDefaults 构造 preferences.get 的 defaults：{appearance: {..., customVersion?}}；没有全站默认时为 {}。
func siteAppearanceDefaults(appearance []byte, imageVersion *string) map[string]any {
	out := map[string]any{}
	if len(appearance) == 0 {
		return out
	}
	var m map[string]any
	if json.Unmarshal(appearance, &m) != nil || m == nil {
		return out
	}
	if m["background"] == "custom" {
		if imageVersion == nil {
			m["background"] = "plain" // 防御：图片已不存在
		} else {
			m["customVersion"] = *imageVersion
		}
	}
	out["appearance"] = m
	return out
}
