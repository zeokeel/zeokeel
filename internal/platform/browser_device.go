package platform

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/store"
)

// 浏览器插件长期配对设备、全局开关与连接概况（第 20.6.5 节，ADR-191、194）。
//
// 设备表 platform.browser_device 只存令牌 SHA-256；连接码与在线状态在 internal/browser 的内存中
// （经 BrowserDevices 接口由 cmd/zeokeel 适配注入，platform 不 import 第 1 层的 browser）。

const (
	// SettingBrowserEnabled 是浏览器连接总开关（默认 true；只能经 platform.browser.policy.set 修改）。
	SettingBrowserEnabled = "browser.enabled"

	// BrowserExtensionDownloadPath 是平台内嵌的插件安装包下载地址（ADR-194）。
	BrowserExtensionDownloadPath = "/browser/extension.zip"

	browserDeviceStaleAfter = 90 * 24 * time.Hour
)

// BrowserExtensionVersion 是平台内嵌插件包的版本（cmd/zeokeel 启动时按 manifest.json 设置）。
var BrowserExtensionVersion = ""

// ErrBrowserDeviceNotFound 表示设备令牌未登记、设备已移除、员工停用或长期未连接。
var ErrBrowserDeviceNotFound = errors.New("浏览器设备不存在或已失效")

//go:embed browser_device.sql
var browserDeviceSQLText string

var browserDeviceSQL = parseNamedSQL(browserDeviceSQLText)

func browserDeviceQ(name string) string { return namedQ(browserDeviceSQL, "browser_device.sql", name) }

// BrowserPairing 是一次性连接码。
type BrowserPairing struct {
	Code      string
	ExpiresAt time.Time
	BridgeURL string
}

// BrowserConnection 是一条在线插件连接。
type BrowserConnection struct {
	SessionID   string
	UserID      uuid.UUID
	DeviceID    uuid.UUID // 一次性令牌会话为零
	DeviceName  string
	Browser     string
	ExtVersion  string
	ConnectedAt time.Time
	// Instance 是承接该连接的平台实例（多实例共享在线状态时填写，ADR-294）。
	Instance string
}

// BrowserTab 是员工浏览器中的一个网页标签。
type BrowserTab struct {
	TabID  int    `json:"tabId"`
	URL    string `json:"url"`
	Title  string `json:"title"`
	Active bool   `json:"active,omitempty"`
}

// BrowserEvaluate 是 Agent 浏览器工具发起的一次页面脚本执行。
type BrowserEvaluate struct {
	SessionID      string
	UserID         uuid.UUID
	TaskID         string
	Purpose        string
	TabID          int
	ExpectedOrigin string
	Script         string
	TimeoutMS      int
	// Granted：员工已在对话中允许本任务在该站点操作（ADR-293）；桥不再同步询问域级授权，只写授权审计。
	Granted bool
}

// BrowserEvaluateResult 是执行成功的结果。
type BrowserEvaluateResult struct {
	Value      json.RawMessage
	URL        string
	Title      string
	DurationMS int
}

// BrowserActionError 是浏览器动作失败（桥/插件错误码 + 业务化说明）。
type BrowserActionError struct {
	Code    string
	Message string
}

func (e *BrowserActionError) Error() string { return e.Code + ": " + e.Message }

// BrowserDevices 是长期配对、连接列表、全局开关与 Agent 浏览器工具所需的桥接口（BrowserBridge 的可选扩展；
// cmd/zeokeel 的 browserRuntime 同时实现两者）。
type BrowserDevices interface {
	StartPairing(ctx context.Context, userID uuid.UUID) (BrowserPairing, error)
	// BrowserConnections 返回在线连接（userID 为零时返回全员），最近连接的在前。
	BrowserConnections(ctx context.Context, userID uuid.UUID) []BrowserConnection
	DisconnectBrowserDevice(ctx context.Context, deviceID uuid.UUID)
	SetBrowserEnabled(ctx context.Context, enabled bool)
	ListBrowserTabs(ctx context.Context, userID uuid.UUID, sessionID string) ([]BrowserTab, error)
	OpenBrowserTab(ctx context.Context, userID uuid.UUID, sessionID, rawURL, taskID string) (BrowserTab, error)
	EvaluateBrowser(ctx context.Context, in BrowserEvaluate) (BrowserEvaluateResult, error)
}

// BrowserPageAction 是一次结构化页面动作（第 21.10.2 节，ADR-471）：read / screenshot / wait / click / type / select /
// press / scroll / back / close。写操作（click / type / select / press）由调用方先确认站点授权（ADR-293）。
type BrowserPageAction struct {
	SessionID      string
	UserID         uuid.UUID
	TaskID         string
	TabID          int
	ExpectedOrigin string
	Action         string
	Args           json.RawMessage
	Purpose        string
}

// BrowserPageActionResult 是页面动作的结果（Data 为插件返回的 data 对象）。
type BrowserPageActionResult struct {
	Data       json.RawMessage
	URL        string
	Title      string
	DurationMS int
}

// BrowserPageActor 是 BrowserDevices 的可选扩展：支持结构化页面动作（cmd/zeokeel 的 browserRuntime 实现）。
type BrowserPageActor interface {
	PageActionBrowser(ctx context.Context, in BrowserPageAction) (BrowserPageActionResult, error)
}

func (s *Service) browserDevices() BrowserDevices {
	if s.d.Browser == nil {
		return nil
	}
	d, _ := s.d.Browser.(BrowserDevices)
	return d
}

// ---------------------------------------------------------------------------
// 设备表（browser.DeviceStore 的平台实现，由 cmd/zeokeel 适配）
// ---------------------------------------------------------------------------

// BrowserDeviceRegistration 是配对成功时登记设备的参数。
type BrowserDeviceRegistration struct {
	UserID     uuid.UUID
	Name       string
	Browser    string
	ExtVersion string
	TokenHash  [32]byte
	Replaces   uuid.UUID
}

// BrowserDeviceRecord 是一台有效设备。
type BrowserDeviceRecord struct {
	ID       uuid.UUID
	UserID   uuid.UUID
	UserName string
	Name     string
	Browser  string
}

// CreateBrowserDevice 登记设备（只存令牌哈希）；Replaces 属于同一员工时一并移除旧设备。
func (s *Service) CreateBrowserDevice(ctx context.Context, reg BrowserDeviceRegistration) (BrowserDeviceRecord, error) {
	if reg.UserID == uuid.Nil {
		return BrowserDeviceRecord{}, errors.New("缺少设备所属员工")
	}
	browser := reg.Browser
	if browser != "edge" {
		browser = "chrome"
	}
	id := uuid.Must(uuid.NewV7())
	now := s.d.Now()
	var out BrowserDeviceRecord
	err := s.platformWrite(ctx, func(ctx context.Context, tx pgx.Tx) error {
		if reg.Replaces != uuid.Nil {
			if _, err := tx.Exec(ctx, browserDeviceQ("device_replace"), reg.Replaces, reg.UserID, now); err != nil {
				return fmt.Errorf("移除旧浏览器设备: %w", err)
			}
		}
		if _, err := tx.Exec(ctx, browserDeviceQ("device_insert"), id, reg.UserID, reg.Name, browser, reg.ExtVersion, reg.TokenHash[:], now); err != nil {
			return fmt.Errorf("登记浏览器设备: %w", err)
		}
		var userName string
		if err := tx.QueryRow(ctx, `SELECT coalesce(nullif(display_name, ''), username) FROM platform.users WHERE id = $1`, reg.UserID).Scan(&userName); err != nil {
			return fmt.Errorf("读取员工姓名: %w", err)
		}
		out = BrowserDeviceRecord{ID: id, UserID: reg.UserID, UserName: userName, Name: reg.Name, Browser: browser}
		return nil
	})
	return out, err
}

// LookupBrowserDevice 按令牌哈希查找有效设备；无效时返回 ErrBrowserDeviceNotFound。
func (s *Service) LookupBrowserDevice(ctx context.Context, tokenHash [32]byte) (BrowserDeviceRecord, error) {
	var out BrowserDeviceRecord
	err := s.platformRead(ctx, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, browserDeviceQ("device_lookup"), tokenHash[:], s.d.Now().Add(-browserDeviceStaleAfter)).
			Scan(&out.ID, &out.UserID, &out.UserName, &out.Name, &out.Browser)
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return BrowserDeviceRecord{}, ErrBrowserDeviceNotFound
	}
	if err != nil {
		return BrowserDeviceRecord{}, fmt.Errorf("查询浏览器设备: %w", err)
	}
	return out, nil
}

// TouchBrowserDevice 记录设备最近在线时间与插件版本。
func (s *Service) TouchBrowserDevice(ctx context.Context, deviceID uuid.UUID, at time.Time, extVersion string) error {
	return s.platformWrite(ctx, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, browserDeviceQ("device_touch"), deviceID, at, extVersion)
		return err
	})
}

// BrowserEnabled 读取浏览器连接总开关（未设置时为 true）。
func (s *Service) BrowserEnabled(ctx context.Context) (bool, error) {
	var on = true
	err := s.platformRead(ctx, func(ctx context.Context, tx pgx.Tx) error {
		v, err := readBrowserEnabledTx(ctx, tx)
		on = v
		return err
	})
	return on, err
}

// BrowserStartupPolicy 返回启动时下发给浏览器桥的站点黑名单与总开关。
func (s *Service) BrowserStartupPolicy(ctx context.Context) ([]string, bool, error) {
	list := DefaultBrowserSiteBlocklist()
	enabled := true
	err := s.platformRead(ctx, func(ctx context.Context, tx pgx.Tx) error {
		raw, err := store.GetSetting(ctx, tx, SettingBrowserSiteBlocklist)
		switch {
		case errors.Is(err, store.ErrNotFound):
		case err != nil:
			return err
		default:
			l, perr := ParseBrowserSiteBlocklist(raw)
			if perr != nil {
				return perr
			}
			list = l
		}
		enabled, err = readBrowserEnabledTx(ctx, tx)
		return err
	})
	return list, enabled, err
}

func readBrowserEnabledTx(ctx context.Context, tx pgx.Tx) (bool, error) {
	raw, err := store.GetSetting(ctx, tx, SettingBrowserEnabled)
	if errors.Is(err, store.ErrNotFound) {
		return true, nil
	}
	if err != nil {
		return true, err
	}
	var v bool
	if err := json.Unmarshal(raw, &v); err != nil {
		return true, fmt.Errorf("设置 %s 格式非法: %w", SettingBrowserEnabled, err)
	}
	return v, nil
}

// ---------------------------------------------------------------------------
// 能力：pair.start / device.list / device.revoke / admin.overview
// ---------------------------------------------------------------------------

func (s *Service) browserDeviceSpecs() []contract.CapabilitySpec {
	pairOut := outSchema(`"code":{"type":"string"},"expiresAt":`+dateTime+`,"bridgeUrl":{"type":"string"}`, "code", "expiresAt", "bridgeUrl")
	pair := mutationSpec("platform.browser.pair.start", "生成浏览器连接码",
		"为本人生成连接这台浏览器的一次性连接码（10 分钟有效，新码作废旧码）。员工在浏览器插件里确认后，插件凭连接码换取长期设备凭据；"+
			"平台只保存凭据的哈希。管理员关闭浏览器连接或未启用浏览器桥时返回 unavailable。",
		contract.RiskLow, false, "", pairOut, nil, s.browserPairStart,
		ex("生成连接码", `{}`, ""))
	pair.Expose = contract.Exposure{UI: true, MCP: false}
	pair.Tier = contract.TierHidden

	deviceSchema := `{"type":"object","properties":{"id":` + uuidType + `,"name":{"type":"string"},"browser":{"type":"string","enum":["chrome","edge"]},` +
		`"extVersion":{"type":"string"},"online":{"type":"boolean"},"connectedAt":` + dateTime + `,"lastSeenAt":` + dateTime + `,"createdAt":` + dateTime +
		`},"required":["id","name","browser","online","createdAt"]}`
	listOut := outSchema(`"enabled":{"type":"boolean"},"available":{"type":"boolean"},"devices":{"type":"array","items":`+deviceSchema+`},`+
		`"extension":{"type":"object","properties":{"version":{"type":"string"},"downloadUrl":{"type":"string"}}}`,
		"enabled", "available", "devices", "extension")
	list := querySpec("platform.browser.device.list", "查询我的浏览器连接",
		"列出本人已配对的浏览器（名称、浏览器、在线/最近在线、配对时间）、浏览器连接是否开启与插件安装包下载地址（/me/browser）。",
		"", listOut, s.browserDeviceList, ex("我的浏览器", `{}`, ""))
	list.Expose = contract.Exposure{UI: true, MCP: false}
	list.Tier = contract.TierHidden

	revoke := mutationSpec("platform.browser.device.revoke", "移除浏览器连接",
		"移除一台已配对的浏览器并立即断开它的连接；之后该浏览器需要重新连接。本人或平台管理员可操作；他人设备按不存在处理。",
		contract.RiskLow, false, prop("deviceId", uuidType), outSchema(`"revoked":{"type":"boolean"}`, "revoked"),
		[]string{"deviceId"}, s.browserDeviceRevoke, ex("移除一台浏览器", `{"deviceId":"0193a5c0-0000-7000-8000-00000000b001"}`, `{"revoked":true}`))
	revoke.Expose = contract.Exposure{UI: true, MCP: false}
	revoke.Tier = contract.TierHidden

	ovItem := `{"type":"object","properties":{"deviceId":` + uuidType + `,"userId":` + uuidType + `,"userName":{"type":"string"},"name":{"type":"string"},` +
		`"browser":{"type":"string"},"extVersion":{"type":"string"},"online":{"type":"boolean"},"lastSeenAt":` + dateTime + `,"createdAt":` + dateTime +
		`},"required":["deviceId","userId","userName","name","browser","online","createdAt"]}`
	ovOut := outSchema(`"enabled":{"type":"boolean"},"available":{"type":"boolean"},"reason":{"type":"string"},"summary":{"type":"object","properties":{"users":{"type":"integer"},"devices":{"type":"integer"},"online":{"type":"integer"}}},`+
		`"items":{"type":"array","items":`+ovItem+`}`, "enabled", "available", "summary", "items")
	overview := querySpec("platform.browser.admin.overview", "浏览器连接概况",
		"管理员查看全员已配对的浏览器与在线状态（不含浏览内容）；平台管理员与审计员可用。",
		"", ovOut, s.browserAdminOverview, ex("全员浏览器连接", `{}`, ""))
	overview.Expose = contract.Exposure{UI: true, MCP: false}
	overview.Tier = contract.TierHidden
	return []contract.CapabilitySpec{overview, list, revoke, pair}
}

func (s *Service) browserPairStart(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	devs := s.browserDevices()
	if devs == nil {
		return nil, contract.Errorf(contract.CodeUnavailable, "浏览器连接未启用（平台未配置公网地址）")
	}
	on, err := s.BrowserEnabled(ctx)
	if err != nil {
		return nil, err
	}
	if !on {
		return nil, contract.Errorf(contract.CodeUnavailable, "管理员已关闭浏览器连接功能")
	}
	res, err := s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		pp, perr := devs.StartPairing(ctx, c.Principal.UserID)
		if perr != nil {
			return nil, contract.Errorf(contract.CodeUnavailable, "生成连接码失败：%v", perr)
		}
		val := map[string]any{"code": pp.Code, "expiresAt": pp.ExpiresAt, "bridgeUrl": pp.BridgeURL}
		// 连接码是一次性短期凭据：不进幂等记录与审计。
		ident := map[string]any{"expiresAt": pp.ExpiresAt}
		return &outcome{Value: val, Ident: ident, Summary: ident, AuditArgs: json.RawMessage(`{}`)}, nil
	})
	return res, err
}

type browserDeviceRow struct {
	ID         uuid.UUID
	UserID     uuid.UUID
	UserName   string
	Name       string
	Browser    string
	ExtVersion string
	CreatedAt  time.Time
	LastSeenAt *time.Time
}

func scanBrowserDevices(rows pgx.Rows) ([]browserDeviceRow, error) {
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (browserDeviceRow, error) {
		var d browserDeviceRow
		return d, r.Scan(&d.ID, &d.UserID, &d.UserName, &d.Name, &d.Browser, &d.ExtVersion, &d.CreatedAt, &d.LastSeenAt)
	})
}

func browserConnByDevice(conns []BrowserConnection) map[uuid.UUID]BrowserConnection {
	out := map[uuid.UUID]BrowserConnection{}
	for _, c := range conns {
		if c.DeviceID != uuid.Nil {
			if _, ok := out[c.DeviceID]; !ok {
				out[c.DeviceID] = c
			}
		}
	}
	return out
}

func browserExtensionInfo() map[string]any {
	return map[string]any{"version": BrowserExtensionVersion, "downloadUrl": BrowserExtensionDownloadPath}
}

func (s *Service) browserDeviceList(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var rows []browserDeviceRow
	err := s.read(ctx, c, func(ctx context.Context, tx pgx.Tx) error {
		r, err := tx.Query(ctx, browserDeviceQ("device_list_user"), c.Principal.UserID)
		if err != nil {
			return err
		}
		rows, err = scanBrowserDevices(r)
		return err
	})
	if err != nil {
		return nil, err
	}
	enabled, err := s.BrowserEnabled(ctx)
	if err != nil {
		return nil, err
	}
	devs := s.browserDevices()
	online := map[uuid.UUID]BrowserConnection{}
	if devs != nil {
		online = browserConnByDevice(devs.BrowserConnections(ctx, c.Principal.UserID))
	}
	items := make([]map[string]any, 0, len(rows))
	for _, d := range rows {
		m := map[string]any{"id": d.ID, "name": d.Name, "browser": d.Browser, "extVersion": d.ExtVersion, "createdAt": d.CreatedAt, "online": false}
		if d.LastSeenAt != nil {
			m["lastSeenAt"] = *d.LastSeenAt
		}
		if conn, ok := online[d.ID]; ok {
			m["online"] = true
			m["connectedAt"] = conn.ConnectedAt
			if conn.ExtVersion != "" {
				m["extVersion"] = conn.ExtVersion
			}
		}
		items = append(items, m)
	}
	return result(map[string]any{"enabled": enabled, "available": devs != nil, "devices": items, "extension": browserExtensionInfo()}), nil
}

func (s *Service) browserDeviceRevoke(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		DeviceID uuid.UUID `json:"deviceId"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	admin, err := s.isPlatformAdmin(ctx, c.Principal.UserID)
	if err != nil {
		return nil, err
	}
	auditArgs, _ := json.Marshal(map[string]any{"deviceId": in.DeviceID})
	res, err := s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		var owner uuid.UUID
		qerr := tx.QueryRow(ctx, browserDeviceQ("device_revoke"), in.DeviceID, c.Principal.UserID, admin, s.d.Now()).Scan(&owner)
		if errors.Is(qerr, pgx.ErrNoRows) {
			return nil, notFound("浏览器连接")
		}
		if qerr != nil {
			return nil, fmt.Errorf("移除浏览器设备: %w", qerr)
		}
		val := map[string]any{"revoked": true}
		return &outcome{Value: val, Ident: val, Summary: map[string]any{"deviceId": in.DeviceID, "userId": owner}, AuditArgs: auditArgs}, nil
	})
	if err != nil {
		return nil, err
	}
	if devs := s.browserDevices(); devs != nil {
		devs.DisconnectBrowserDevice(ctx, in.DeviceID)
	}
	return res, nil
}

func (s *Service) browserAdminOverview(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var rows []browserDeviceRow
	err := s.read(ctx, c, func(ctx context.Context, tx pgx.Tx) error {
		r, err := tx.Query(ctx, browserDeviceQ("device_list_all"))
		if err != nil {
			return err
		}
		rows, err = scanBrowserDevices(r)
		return err
	})
	if err != nil {
		return nil, err
	}
	enabled, err := s.BrowserEnabled(ctx)
	if err != nil {
		return nil, err
	}
	devs := s.browserDevices()
	online := map[uuid.UUID]BrowserConnection{}
	if devs != nil {
		online = browserConnByDevice(devs.BrowserConnections(ctx, uuid.Nil))
	}
	users := map[uuid.UUID]bool{}
	onlineCount := 0
	items := make([]map[string]any, 0, len(rows))
	for _, d := range rows {
		users[d.UserID] = true
		m := map[string]any{"deviceId": d.ID, "userId": d.UserID, "userName": d.UserName, "name": d.Name, "browser": d.Browser,
			"extVersion": d.ExtVersion, "createdAt": d.CreatedAt, "online": false}
		if d.LastSeenAt != nil {
			m["lastSeenAt"] = *d.LastSeenAt
		}
		if _, ok := online[d.ID]; ok {
			m["online"] = true
			onlineCount++
		}
		items = append(items, m)
	}
	sort.SliceStable(items, func(i, j int) bool { return items[i]["online"] == true && items[j]["online"] != true })
	out := map[string]any{
		"enabled": enabled, "available": devs != nil,
		"summary": map[string]any{"users": len(users), "devices": len(rows), "online": onlineCount},
		"items":   items,
	}
	// 桥没能启动（如站点地址不是 https）：不可用并给出原因（ADR-550）
	if a, ok := s.d.Browser.(BrowserAvailability); ok && a.BrowserUnavailable() != "" {
		out["available"], out["reason"] = false, a.BrowserUnavailable()
	}
	return result(out), nil
}
