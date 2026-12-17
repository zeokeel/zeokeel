package platform

import (
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"fmt"
	"net/netip"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/store"
)

// 登录设备（ADR-292，第 9.2 节）：
//   - platform.me.session.list / revoke / revoke_others：本人查看与下线自己的浏览器会话（仅界面）；
//   - platform.user.session.list / revoke：管理员查看与按会话下线（平台管理员或分级管理员，范围同 revoke_sessions）。
// 会话对外句柄 = hex(SHA-256("sid:" ‖ id_hash)) 前 24 位；当前会话由 Principal.SessionHash 判定。

//go:embed me_sessions.sql
var meSessionsSQLText string

var meSessionsSQL = parseNamedSQL(meSessionsSQLText)

func meSessionsQ(name string) string { return namedQ(meSessionsSQL, "me_sessions.sql", name) }

// sessionHandle 返回会话的对外句柄（不暴露 id_hash）。
func sessionHandle(idHash string) string {
	sum := sha256.Sum256([]byte("sid:" + idHash))
	return hex.EncodeToString(sum[:])[:24]
}

type sessionOut struct {
	ID          string    `json:"id"`
	Current     *bool     `json:"current,omitempty"`
	Browser     string    `json:"browser"`
	OS          string    `json:"os"`
	DeviceType  string    `json:"deviceType"`
	IP          string    `json:"ip,omitempty"`
	IPKind      string    `json:"ipKind"`
	CreatedAt   time.Time `json:"createdAt"`
	LastSeenAt  time.Time `json:"lastSeenAt"`
	AuthMethods []string  `json:"authMethods"`
}

func (s *Service) meSessionSpecs() []contract.CapabilitySpec {
	item := outSchema(prop("id", `{"type":"string"}`)+","+prop("current", `{"type":"boolean"}`)+","+prop("browser", `{"type":"string"}`)+","+
		prop("os", `{"type":"string"}`)+","+prop("deviceType", `{"type":"string","enum":["desktop","mobile","tablet","app"]}`)+","+
		prop("ip", `{"type":"string"}`)+","+prop("ipKind", `{"type":"string","enum":["private","public","unknown"]}`)+","+
		prop("createdAt", dateTime)+","+prop("lastSeenAt", dateTime)+","+prop("authMethods", `{"type":"array","items":{"type":"string"}}`),
		"id", "browser", "os", "deviceType", "ipKind", "createdAt", "lastSeenAt", "authMethods")
	listOut := outSchema(prop("items", `{"type":"array","items":`+item+`}`), "items")
	idS := `{"type":"string","minLength":1,"maxLength":64,"description":"会话句柄（取自 list）"}`
	revokedOut := outSchema(prop("revoked", `{"type":"boolean"}`), "revoked")

	list := querySpec("platform.me.session.list", "我的登录设备",
		"列出本人未过期的浏览器登录会话：浏览器与系统、IP（内网 / 公网）、登录时间与方式、最近活动；当前设备排第一。",
		"", listOut, s.meSessionList, ex("我的登录设备", `{}`, ""))
	uiOnly(&list)
	revoke := mutationSpec("platform.me.session.revoke", "下线一个登录设备",
		"让本人的某个登录会话立即失效（该设备需要重新登录）。当前设备请用退出登录。",
		contract.RiskLow, true, prop("id", idS), revokedOut, []string{"id"}, s.meSessionRevoke,
		ex("下线旧电脑", `{"id":"3f9a0c2b7d1e4a5b6c7d8e9f"}`, ""))
	uiOnly(&revoke)
	others := mutationSpec("platform.me.session.revoke_others", "退出其他所有设备",
		"让本人除当前设备以外的全部登录会话立即失效。",
		contract.RiskLow, true, "", outSchema(prop("revoked", `{"type":"integer","minimum":0}`), "revoked"), nil, s.meSessionRevokeOthers,
		ex("退出其他所有设备", `{}`, ""))
	uiOnly(&others)

	userIn := prop("userId", uuidType)
	ulist := querySpec("platform.user.session.list", "用户的登录设备",
		"列出某用户未过期的浏览器登录会话（浏览器与系统、IP、登录时间与方式、最近活动），最近活动的在前。",
		userIn, listOut, s.userSessionList, ex("查看登录设备", `{"userId":"`+exUserZhao+`"}`, ""))
	ulist.Input = []byte(objSchema(userIn, "userId"))
	urevoke := mutationSpec("platform.user.session.revoke", "下线用户的一个登录设备",
		"让某用户的一个登录会话立即失效（不吊销其刷新令牌；全部下线请用强制下线）。",
		contract.RiskMedium, true, userIn+","+prop("id", idS), revokedOut, []string{"userId", "id"}, s.userSessionRevoke,
		ex("下线一个设备", `{"userId":"`+exUserZhao+`","id":"3f9a0c2b7d1e4a5b6c7d8e9f"}`, ""))
	return []contract.CapabilitySpec{list, revoke, others, ulist, urevoke}
}

// ipKind 把会话 IP 分为内网 / 公网 / 未知（不做地理位置，ADR-292）。
func ipKind(ip string) string {
	a, err := netip.ParseAddr(ip)
	if err != nil {
		return "unknown"
	}
	if a.IsPrivate() || a.IsLoopback() || a.IsLinkLocalUnicast() {
		return "private"
	}
	return "public"
}

// listSessionsTx 读取用户未过期的会话；cur 非空时标出当前设备并排在第一。
func (s *Service) listSessionsTx(ctx context.Context, tx pgx.Tx, user uuid.UUID, cur string, withCurrent bool) ([]sessionOut, error) {
	rows, err := tx.Query(ctx, meSessionsQ("session_list"), user, s.d.Now())
	if err != nil {
		return nil, fmt.Errorf("读取登录会话: %w", err)
	}
	defer rows.Close()
	out := []sessionOut{}
	for rows.Next() {
		var o sessionOut
		var hash, ua string
		var ip *string
		if err := rows.Scan(&hash, &o.CreatedAt, &o.LastSeenAt, &ip, &ua, &o.AuthMethods); err != nil {
			return nil, err
		}
		o.ID = sessionHandle(hash)
		if ip != nil {
			o.IP = *ip
		}
		o.IPKind = ipKind(o.IP)
		d := parseUserAgent(ua)
		o.Browser, o.OS, o.DeviceType = d.Browser, d.OS, d.DeviceType
		if o.AuthMethods == nil {
			o.AuthMethods = []string{}
		}
		if withCurrent {
			c := cur != "" && hash == cur
			o.Current = &c
		}
		out = append(out, o)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	slices.SortStableFunc(out, func(a, b sessionOut) int {
		ac, bc := a.Current != nil && *a.Current, b.Current != nil && *b.Current
		switch {
		case ac && !bc:
			return -1
		case bc && !ac:
			return 1
		}
		return 0
	})
	return out, nil
}

// findSessionTx 按句柄找到用户的会话 id_hash；没有时返回空串（已下线或不是该用户的会话，按 "已下线" 处理，不泄露他人会话）。
func findSessionTx(ctx context.Context, tx pgx.Tx, user uuid.UUID, handle string) (string, error) {
	rows, err := tx.Query(ctx, meSessionsQ("session_hashes"), user)
	if err != nil {
		return "", fmt.Errorf("读取登录会话: %w", err)
	}
	hashes, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return "", err
	}
	for _, h := range hashes {
		if sessionHandle(h) == handle {
			return h, nil
		}
	}
	return "", nil
}

// notifySessionsRevoked 发 auth_revoked（带用户），各实例清掉该用户的会话缓存（随提交送达）。
func notifySessionsRevoked(ctx context.Context, tx pgx.Tx, user uuid.UUID) error {
	return store.NotifyEvent(ctx, tx, store.Event{Type: store.EventAuthRevoked, User: user.String()})
}

func (s *Service) meSessionList(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var items []sessionOut
	err := s.read(ctx, c, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		items, err = s.listSessionsTx(ctx, tx, c.Principal.UserID, c.Principal.SessionHash, true)
		return err
	})
	if err != nil {
		return nil, err
	}
	return result(map[string]any{"items": items}), nil
}

func (s *Service) meSessionRevoke(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		ID string `json:"id"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	user := c.Principal.UserID
	return s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		hash, err := findSessionTx(ctx, tx, user, in.ID)
		if err != nil {
			return nil, err
		}
		if hash == "" {
			return &outcome{Value: map[string]any{"revoked": false}}, nil
		}
		if hash == c.Principal.SessionHash {
			return nil, validation("id", reasonInvalid, "当前设备请用 \"退出登录\"")
		}
		if _, err := tx.Exec(ctx, meSessionsQ("session_delete"), user, hash); err != nil {
			return nil, fmt.Errorf("删除登录会话: %w", err)
		}
		if err := notifySessionsRevoked(ctx, tx, user); err != nil {
			return nil, err
		}
		return &outcome{Value: map[string]any{"revoked": true}}, nil
	})
}

func (s *Service) meSessionRevokeOthers(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	user, cur := c.Principal.UserID, c.Principal.SessionHash
	if cur == "" {
		return nil, validation("session", reasonInvalid, "只能在浏览器中退出其他设备")
	}
	return s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		tag, err := tx.Exec(ctx, meSessionsQ("session_delete_others"), user, cur)
		if err != nil {
			return nil, fmt.Errorf("删除登录会话: %w", err)
		}
		if tag.RowsAffected() > 0 {
			if err := notifySessionsRevoked(ctx, tx, user); err != nil {
				return nil, err
			}
		}
		return &outcome{Value: map[string]any{"revoked": tag.RowsAffected()}}, nil
	})
}

func (s *Service) userSessionList(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		UserID uuid.UUID `json:"userId"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	if err := checkUserTarget(c, in.UserID); err != nil {
		return nil, err
	}
	var items []sessionOut
	err := s.read(ctx, c, func(ctx context.Context, tx pgx.Tx) error {
		if err := s.checkManagedUser(ctx, tx, c, in.UserID); err != nil {
			return err
		}
		var err error
		items, err = s.listSessionsTx(ctx, tx, in.UserID, "", false)
		return err
	})
	if err != nil {
		return nil, err
	}
	return result(map[string]any{"items": items}), nil
}

func (s *Service) userSessionRevoke(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		UserID uuid.UUID `json:"userId"`
		ID     string    `json:"id"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	if err := checkUserTarget(c, in.UserID); err != nil {
		return nil, err
	}
	return s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		if err := s.checkManagedUser(ctx, tx, c, in.UserID); err != nil {
			return nil, err
		}
		hash, err := findSessionTx(ctx, tx, in.UserID, in.ID)
		if err != nil || hash == "" {
			return &outcome{Value: map[string]any{"revoked": false}}, err
		}
		if _, err := tx.Exec(ctx, meSessionsQ("session_delete"), in.UserID, hash); err != nil {
			return nil, fmt.Errorf("删除登录会话: %w", err)
		}
		if err := notifySessionsRevoked(ctx, tx, in.UserID); err != nil {
			return nil, err
		}
		return &outcome{Value: map[string]any{"revoked": true}}, nil
	})
}
