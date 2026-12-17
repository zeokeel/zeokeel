package federation

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/store"
)

// 自定义连接（个人 MCP）的浏览器登录授权（第 23.5.6.1 节，ADR-377～380）：
// 探测 → 发现授权服务器 → 登记客户端 → 授权流程（授权成功才建连接）→ 回调换令牌 → 调用时自动刷新 → 过期标记与重新授权。
// 授权地址、换令牌与刷新复用管理员外部服务的 oauth.go。

const (
	authKindStatic = "static"
	authKindOAuth  = "oauth"

	// PersonalCallbackPath 是个人连接登录授权的回调前端路由（ADR-378）。
	PersonalCallbackPath = "/federation/mcp-callback"

	// flowKeep 是过期授权流程保留的时间（之后在创建新流程时清理）。
	flowKeep = 24 * time.Hour
)

//go:embed personal_oauth.sql
var personalOAuthSQLText string

var personalOAuthSQL = parseNamedSQL(personalOAuthSQLText)

func poq(name string) string {
	s, ok := personalOAuthSQL[name]
	if !ok {
		panic("personal_oauth.sql 缺少 " + name)
	}
	return s
}

// PersonalReauthURL 是员工重新授权某个自定义连接的站内地址（ADR-380；连接器页上线后由 r7connfw 改指向）。
func PersonalReauthURL(id uuid.UUID) string { return "/me/mcp-connections?reauthorize=" + id.String() }

// mcpRedirectURI 是个人连接登录授权的回调地址。
func (s *Service) mcpRedirectURI() string { return s.d.PublicURL + PersonalCallbackPath }

// errPersonalReauth 是 "需要重新授权" 的可识别错误：Details.reauthorize = true（ADR-380）。
func errPersonalReauth(r personalRow) *contract.Error {
	e := contract.Errorf(contract.CodeForbidden, "「%s」的授权已过期，需要你重新授权", r.Title)
	link := PersonalReauthURL(r.ID)
	e.Hint = "这是员工本人对该连接的登录授权过期，不是权限不足；请告诉员工到 " + link + " 点 \"重新授权\"，完成后再继续"
	e.Details = map[string]any{"reauthorize": true, "connectionId": r.ID.String(), "connection": r.Title, "connectUrl": link}
	return e
}

func isPersonalReauth(err error) bool {
	var ce *contract.Error
	return errors.As(err, &ce) && ce.Details != nil && ce.Details["reauthorize"] == true
}

// flowDraft 是授权流程中的连接草稿（明文部分，不含机密）。
type flowDraft struct {
	Title     string         `json:"title"`
	URL       string         `json:"url"`
	Transport string         `json:"transport"`
	OAuth     oauthDiscovery `json:"oauth"`
}

// flowSecret 是授权流程中的机密部分（加密保存）。
type flowSecret struct {
	Headers      map[string]string `json:"headers,omitempty"`
	ClientSecret string            `json:"clientSecret,omitempty"`
}

// ---- 能力 ----

func (s *Service) personalOAuthSpecs(conn, tool string) []contract.CapabilitySpec {
	idIn := prop("id", uuidType)
	flowIn := prop("flowId", uuidType)
	transport := prop("transport", `{"type":"string","enum":["streamable","sse"]}`)
	connectOut := outSchema(prop("result", `{"type":"string","enum":["ready","authorize","need_client_id","need_token","unreachable"]}`)+","+
		prop("tools", `{"type":"array","items":`+tool+`}`)+","+prop("toolCount", `{"type":"integer"}`)+","+
		prop("error", `{"type":"string"}`)+","+prop("flowId", uuidType)+","+prop("authorizeUrl", `{"type":"string"}`)+","+
		prop("expiresAt", dateTime)+","+prop("callbackUrl", `{"type":"string"}`), "result", "callbackUrl")
	flowOut := outSchema(prop("flowId", uuidType)+","+prop("authorizeUrl", `{"type":"string"}`)+","+prop("expiresAt", dateTime),
		"flowId", "authorizeUrl", "expiresAt")
	statusOut := outSchema(prop("status", `{"type":"string","enum":["waiting","done","failed","expired"]}`)+","+
		prop("connection", conn)+","+prop("error", `{"type":"string"}`), "status")
	connect := selfSpec("platform.federation.mine.connect", "连接自定义服务",
		"按名称与地址探测外部 MCP 服务：能直接连上返回工具（不保存，完成时再调用 mine.add）；需要登录授权时自动发现授权服务器、登记客户端并返回授权地址（授权成功后才创建连接）；不支持时提示填 Client ID 或访问令牌；连不上返回业务化原因。",
		prop("title", `{"type":"string","minLength":1,"maxLength":100}`)+","+prop("url", urlType)+","+transport+","+
			prop("token", `{"type":"string","maxLength":4096}`)+","+
			prop("headers", `{"type":"object","maxProperties":20,"additionalProperties":{"type":"string","maxLength":4096}}`)+","+
			prop("clientId", `{"type":"string","maxLength":500}`)+","+prop("clientSecret", `{"type":"string","maxLength":4096}`),
		connectOut, []string{"title", "url"}, s.mineConnect, ex("连接工单系统", `{"title":"工单系统","url":"https://mcp.example.com/mcp"}`))
	connect.SecretInput = []string{"token", "headers", "clientSecret"}
	finish := selfSpec("platform.federation.mine.auth.finish", "完成自定义连接的登录授权",
		"授权回调页调用：按 state 找到本人的授权流程，换取凭据、读取工具并创建（或更新）连接；对方返回错误时流程记为失败。state 无效、过期或已用过时返回校验错误。",
		prop("state", `{"type":"string","minLength":1,"maxLength":200}`)+","+prop("code", `{"type":"string","maxLength":4096}`)+","+
			prop("error", `{"type":"string","maxLength":200}`),
		outSchema(prop("status", `{"type":"string","enum":["done","failed"]}`)+","+prop("connection", conn)+","+prop("error", `{"type":"string"}`), "status"),
		[]string{"state"}, s.mineAuthFinish, ex("完成授权", `{"state":"xyz","code":"abc"}`))
	finish.SecretInput = []string{"code", "state"}
	return []contract.CapabilitySpec{
		connect,
		selfSpec("platform.federation.mine.reauthorize", "重新授权自定义连接",
			"为登录授权已过期的连接发起新的授权流程（沿用保存的授权服务器与 Client ID），返回授权地址。",
			idIn, flowOut, []string{"id"}, s.mineReauthorize, ex("重新授权", `{"id":"`+exID+`"}`)),
		finish,
		querySpec("platform.federation.mine.auth.status", "登录授权进度",
			"查询本人授权流程的状态：waiting（等待员工在对方页面同意）、done（已完成，带连接）、failed（带原因）、expired（已过期或已取消）。",
			flowIn, statusOut, s.mineAuthStatus, ex("查询进度", `{"flowId":"`+exID+`"}`)),
		selfSpec("platform.federation.mine.auth.cancel", "取消登录授权",
			"取消本人仍在等待的授权流程；不会创建任何连接。",
			flowIn, outSchema(prop("flowId", uuidType)+","+prop("cancelled", `{"type":"boolean"}`), "flowId", "cancelled"),
			[]string{"flowId"}, s.mineAuthCancel, ex("取消授权", `{"flowId":"`+exID+`"}`)),
	}
}

// ---- handler ----

type connectArgs struct {
	personalDraft
	ClientID     string `json:"clientId"`
	ClientSecret string `json:"clientSecret"`
}

// mineConnect 探测并分流（第 23.5.6.1 节 "探测结果"）。
func (s *Service) mineConnect(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in connectArgs
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	if in.Title == nil || strings.TrimSpace(*in.Title) == "" {
		return nil, validation("title", reasonRequired, "请填写连接名称")
	}
	if in.URL == nil {
		return nil, validation("url", reasonRequired, "请填写服务地址")
	}
	url, err := checkPersonalURL(*in.URL)
	if err != nil {
		return nil, err
	}
	transport, err := checkTransport(deref(in.Transport))
	if err != nil {
		return nil, err
	}
	sec := personalSecret{Token: strings.TrimSpace(deref(in.Token))}
	if in.Headers != nil {
		if err := checkHeaders(*in.Headers); err != nil {
			return nil, err
		}
		sec.Headers = *in.Headers
	}
	if err := s.requirePersonalAllowed(ctx, c); err != nil {
		return nil, err
	}
	out := map[string]any{"callbackUrl": s.mcpRedirectURI()}
	reply := func(result string) (*contract.Result, error) {
		out["result"] = result
		return &contract.Result{Value: out}, nil
	}
	p := probePersonal(ctx, s.d.HTTP, url, transport, personalCredential(sec))
	switch p.Kind {
	case probeReady:
		out["tools"], out["toolCount"] = toolViews(p.Tools), len(p.Tools)
		return reply("ready")
	case probeUnreachable:
		out["error"] = p.Err
		return reply("unreachable")
	}
	if sec.Token != "" {
		out["error"] = "访问令牌不对或已失效：请到对方系统重新获取后再试"
		return reply("need_token")
	}
	d, err := discoverAuth(ctx, s.d.HTTP, url, p.Challenge)
	if errors.Is(err, errNoPKCE) {
		out["error"] = "这个服务的登录方式平台暂不支持，请改用访问令牌"
		return reply("need_token")
	}
	if err != nil {
		return reply("need_token") // 没有授权元数据：只能用访问令牌（方式 E）
	}
	fs := flowSecret{Headers: sec.Headers}
	switch {
	case strings.TrimSpace(in.ClientID) != "":
		d.ClientID, d.ClientSource = strings.TrimSpace(in.ClientID), "manual"
		fs.ClientSecret = strings.TrimSpace(in.ClientSecret)
	case d.RegistrationEndpoint != "":
		id, secret, rerr := registerPersonalClient(ctx, s.d.HTTP, d.RegistrationEndpoint, s.mcpRedirectURI())
		if rerr != nil {
			s.d.Logger.WarnContext(ctx, "个人 MCP 动态注册失败", "url", url, "err", rerr)
			out["error"] = "对方服务没有接受自动登记，请在高级选项里填写 Client ID"
			return reply("need_client_id")
		}
		d.ClientID, d.ClientSource, fs.ClientSecret = id, "dynamic", secret
	default:
		return reply("need_client_id")
	}
	draft := flowDraft{Title: strings.TrimSpace(*in.Title), URL: url, Transport: transport, OAuth: d}
	return s.mutatePersonal(ctx, c, func(ctx context.Context, tx pgx.Tx) (any, error) {
		f, err := s.createFlow(ctx, tx, c.Principal.UserID, nil, draft, fs)
		if err != nil {
			return nil, err
		}
		for k, v := range f {
			out[k] = v
		}
		out["result"] = "authorize"
		return out, nil
	})
}

// createFlow 建立一次授权流程并返回 {flowId, authorizeUrl, expiresAt}。
func (s *Service) createFlow(ctx context.Context, tx pgx.Tx, owner uuid.UUID, serverID *uuid.UUID, draft flowDraft, fs flowSecret) (map[string]any, error) {
	state := randomToken(32)
	verifier, challenge := newPKCE()
	encVerifier, err := s.encrypt(verifier)
	if err != nil {
		return nil, err
	}
	encSecret := ""
	if len(fs.Headers) > 0 || fs.ClientSecret != "" {
		b, _ := json.Marshal(fs)
		if encSecret, err = s.encrypt(string(b)); err != nil {
			return nil, err
		}
	}
	u, err := authorizeURL(draft.OAuth.authConfig(), s.mcpRedirectURI(), state, challenge, draft.OAuth.Resource)
	if err != nil {
		return nil, contract.Errorf(contract.CodeUnavailable, "对方服务的登录地址无效，请改用访问令牌")
	}
	now := s.d.Now()
	exp := now.Add(stateTTL)
	if _, err := tx.Exec(ctx, poq("flow_cleanup"), now.Add(-flowKeep)); err != nil {
		return nil, fmt.Errorf("清理过期授权流程: %w", err)
	}
	id := s.d.NewID()
	dj, _ := json.Marshal(draft)
	if _, err := tx.Exec(ctx, poq("flow_insert"), id, owner, serverID, hashState(state), encVerifier, dj, encSecret, now, exp); err != nil {
		return nil, fmt.Errorf("保存授权流程: %w", err)
	}
	return map[string]any{"flowId": id, "authorizeUrl": u, "expiresAt": exp.UTC()}, nil
}

func (s *Service) mineReauthorize(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in idArgs
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	if err := s.requirePersonalAllowed(ctx, c); err != nil {
		return nil, err
	}
	owner := c.Principal.UserID
	return s.mutatePersonal(ctx, c, func(ctx context.Context, tx pgx.Tx) (any, error) {
		r, err := loadPersonal(ctx, tx, in.ID, owner, false)
		if err != nil {
			return nil, err
		}
		if r.AuthKind != authKindOAuth {
			return nil, validation("id", reasonInvalid, "这个连接不是登录授权的，不需要重新授权；如令牌失效请修改连接")
		}
		var cfgRaw []byte
		var encSecret string
		if err := tx.QueryRow(ctx, poq("oauth_get"), r.ID, owner).Scan(&cfgRaw, &encSecret); err != nil {
			return nil, fmt.Errorf("读取连接的授权设置: %w", err)
		}
		var d oauthDiscovery
		if err := json.Unmarshal(cfgRaw, &d); err != nil {
			return nil, fmt.Errorf("解析连接的授权设置: %w", err)
		}
		fs := flowSecret{}
		if encSecret != "" {
			if fs.ClientSecret, err = s.decrypt(encSecret); err != nil {
				return nil, err
			}
		}
		return s.createFlow(ctx, tx, owner, &r.ID, flowDraft{Title: r.Title, URL: r.URL, Transport: r.Transport, OAuth: d}, fs)
	})
}

type authFinishArgs struct {
	State string `json:"state"`
	Code  string `json:"code"`
	Error string `json:"error"`
}

// authFailText 把对方授权页返回的 error 转成员工能看懂的原因。
func authFailText(code string) string {
	if code == "access_denied" {
		return "你在对方页面没有同意授权，连接没有建立"
	}
	return "对方服务没有完成授权，请重试"
}

// mineAuthFinish 消费 state、换取凭据、读取工具并创建或更新连接（ADR-379）。
func (s *Service) mineAuthFinish(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in authFinishArgs
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	owner := c.Principal.UserID
	return s.mutatePersonal(ctx, c, func(ctx context.Context, tx pgx.Tx) (any, error) {
		var flowID uuid.UUID
		var serverID *uuid.UUID
		var encVerifier, encSecret string
		var draftRaw []byte
		err := tx.QueryRow(ctx, poq("flow_take"), hashState(in.State), owner, s.d.Now()).Scan(&flowID, &serverID, &encVerifier, &draftRaw, &encSecret)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, validation("state", reasonInvalid, "授权请求无效或已过期，请回到原页面重新授权")
		}
		if err != nil {
			return nil, fmt.Errorf("读取授权流程: %w", err)
		}
		fail := func(reason string) (any, error) {
			if _, err := tx.Exec(ctx, poq("flow_failed"), flowID, reason); err != nil {
				return nil, fmt.Errorf("记录授权失败: %w", err)
			}
			return map[string]any{"status": "failed", "error": reason}, nil
		}
		if in.Error != "" || in.Code == "" {
			return fail(authFailText(in.Error))
		}
		var draft flowDraft
		if err := json.Unmarshal(draftRaw, &draft); err != nil {
			return nil, fmt.Errorf("解析授权流程: %w", err)
		}
		var fs flowSecret
		if encSecret != "" {
			plain, err := s.decrypt(encSecret)
			if err != nil {
				return nil, err
			}
			if err := json.Unmarshal([]byte(plain), &fs); err != nil {
				return nil, fmt.Errorf("解析授权流程: %w", err)
			}
		}
		verifier, err := s.decrypt(encVerifier)
		if err != nil {
			return nil, err
		}
		tr, err := exchangeCode(ctx, s.d.HTTP, draft.OAuth.authConfig(), fs.ClientSecret, in.Code, verifier, s.mcpRedirectURI(), draft.OAuth.Resource)
		if err != nil {
			s.d.Logger.WarnContext(ctx, "个人 MCP 换取凭据失败", "url", draft.URL, "err", err)
			return fail("对方服务没有完成授权（没有换到登录凭据），请重试")
		}
		headers := fs.Headers
		if serverID != nil {
			// 重新授权：请求头沿用连接保存的
			r, err := loadPersonal(ctx, tx, *serverID, owner, true)
			if err != nil {
				return nil, err
			}
			sec, err := s.decryptPersonal(r.Cipher)
			if err != nil {
				return nil, err
			}
			headers = sec.Headers
		}
		cred := personalCredential(personalSecret{Headers: headers})
		cred.Bearer = tr.AccessToken
		lctx, cancel := context.WithTimeout(ctx, personalListTimeout)
		tools, lerr := listPersonalTools(lctx, s.d.HTTP, draft.URL, draft.Transport, cred)
		cancel()
		lastErr := ""
		if lerr != nil {
			lastErr = personalErrText(lerr, personalListTimeout)
		}
		at, rt, exp, err := s.encryptTokens(tr)
		if err != nil {
			return nil, err
		}
		now := s.d.Now()
		toolsAt, errp := toolsStamp(tools, lastErr, now)
		var id uuid.UUID
		if serverID != nil {
			id = *serverID
			var tj []byte
			if lastErr == "" {
				tj = mustJSON(nonNilTools(tools))
			}
			if _, err := tx.Exec(ctx, poq("oauth_reauthorized"), id, owner, at, rt, exp, tj, now, errp); err != nil {
				return nil, fmt.Errorf("保存重新授权: %w", err)
			}
		} else {
			var n int
			if err := tx.QueryRow(ctx, pq("personal_count"), owner).Scan(&n); err != nil {
				return nil, err
			}
			if n >= MaxPersonalServers {
				return fail(fmt.Sprintf("每人最多添加 %d 个连接，请先删除不用的连接", MaxPersonalServers))
			}
			id = s.d.NewID()
			slug, err := uniqueSlug(ctx, tx, owner, personalSlug(draft.Title, id))
			if err != nil {
				return nil, err
			}
			cipher, _, names, err := s.encryptPersonal(personalSecret{Headers: headers})
			if err != nil {
				return nil, err
			}
			encClient := ""
			if fs.ClientSecret != "" {
				if encClient, err = s.encrypt(fs.ClientSecret); err != nil {
					return nil, err
				}
			}
			cfg, _ := json.Marshal(draft.OAuth)
			if _, err := tx.Exec(ctx, poq("oauth_insert"), id, owner, slug, draft.Title, draft.URL, draft.Transport, cipher, names,
				mustJSON(nonNilTools(tools)), toolsAt, errp, now, cfg, encClient, at, rt, exp); err != nil {
				return nil, fmt.Errorf("保存自定义连接: %w", err)
			}
		}
		if _, err := tx.Exec(ctx, poq("flow_done"), flowID, id); err != nil {
			return nil, fmt.Errorf("记录授权完成: %w", err)
		}
		r, err := loadPersonal(ctx, tx, id, owner, false)
		if err != nil {
			return nil, err
		}
		return map[string]any{"status": "done", "connection": personalView(r)}, nil
	})
}

// encryptTokens 加密令牌响应：访问令牌、刷新令牌（可空）、到期时间（可空）。
func (s *Service) encryptTokens(tr *tokenResponse) (string, string, *time.Time, error) {
	at, err := s.encrypt(tr.AccessToken)
	if err != nil {
		return "", "", nil, err
	}
	rt := ""
	if tr.RefreshToken != "" {
		if rt, err = s.encrypt(tr.RefreshToken); err != nil {
			return "", "", nil, err
		}
	}
	var exp *time.Time
	if tr.ExpiresIn > 0 {
		e := s.d.Now().Add(time.Duration(tr.ExpiresIn) * time.Second)
		exp = &e
	}
	return at, rt, exp, nil
}

func (s *Service) mineAuthStatus(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		FlowID uuid.UUID `json:"flowId"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	owner := c.Principal.UserID
	out := map[string]any{}
	err := s.inTx(ctx, c, true, func(ctx context.Context, tx pgx.Tx) error {
		var status string
		var result *uuid.UUID
		var errText *string
		var exp time.Time
		err := tx.QueryRow(ctx, poq("flow_get"), in.FlowID, owner).Scan(&status, &result, &errText, &exp)
		if errors.Is(err, pgx.ErrNoRows) {
			return notFound("授权流程")
		}
		if err != nil {
			return fmt.Errorf("读取授权流程: %w", err)
		}
		switch {
		case status == "done":
			out["status"] = "done"
			if result != nil {
				r, err := loadPersonal(ctx, tx, *result, owner, false)
				if err == nil {
					out["connection"] = personalView(r)
				}
			}
		case status == "failed":
			out["status"] = "failed"
			if errText != nil {
				out["error"] = *errText
			}
		case !exp.After(s.d.Now()):
			out["status"] = "expired"
		default:
			out["status"] = "waiting"
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &contract.Result{Value: out}, nil
}

func (s *Service) mineAuthCancel(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		FlowID uuid.UUID `json:"flowId"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	return s.mutatePersonal(ctx, c, func(ctx context.Context, tx pgx.Tx) (any, error) {
		tag, err := tx.Exec(ctx, poq("flow_cancel"), in.FlowID, c.Principal.UserID, s.d.Now())
		if err != nil {
			return nil, fmt.Errorf("取消授权流程: %w", err)
		}
		return map[string]any{"flowId": in.FlowID, "cancelled": tag.RowsAffected() > 0}, nil
	})
}

// ---- 运行时：令牌与刷新（ADR-380）----

// personalAccessToken 返回 r 的访问令牌：到期前 60 秒内刷新；used 非空表示该令牌刚被对方拒绝（401），需要强制刷新。
// 刷新被拒、没有刷新令牌而已过期时标记 "需要重新授权" 并返回 errPersonalReauth。
func (s *Service) personalAccessToken(ctx context.Context, owner uuid.UUID, r personalRow, used string) (string, error) {
	var token string
	expired := false
	err := store.InTx(ctx, s.d.DB, store.TxOptions{Role: store.RolePlatformRW, Session: store.Session{UserID: owner.String()}},
		func(ctx context.Context, tx pgx.Tx) error {
			token, expired = "", false
			var cfgRaw []byte
			var encSecret, encAccess, encRefresh string
			var exp *time.Time
			var flagged bool
			err := tx.QueryRow(ctx, poq("oauth_get_for_update"), r.ID, owner).Scan(&cfgRaw, &encSecret, &encAccess, &encRefresh, &exp, &flagged)
			if errors.Is(err, pgx.ErrNoRows) {
				return notFound("MCP 连接")
			}
			if err != nil {
				return fmt.Errorf("读取连接的登录凭据: %w", err)
			}
			if flagged || encAccess == "" {
				expired = true
				return nil
			}
			access, err := s.decrypt(encAccess)
			if err != nil {
				return err
			}
			fresh := exp == nil || exp.After(s.d.Now().Add(refreshMargin))
			if used == "" && fresh {
				token = access
				return nil
			}
			if used != "" && access != used {
				token = access // 并发调用已经刷新过
				return nil
			}
			markExpired := func() error {
				expired = true
				_, err := tx.Exec(ctx, poq("oauth_mark_expired"), r.ID, owner, s.d.Now())
				return err
			}
			if encRefresh == "" {
				return markExpired()
			}
			refresh, err := s.decrypt(encRefresh)
			if err != nil {
				return err
			}
			var d oauthDiscovery
			if err := json.Unmarshal(cfgRaw, &d); err != nil {
				return fmt.Errorf("解析连接的授权设置: %w", err)
			}
			secret := ""
			if encSecret != "" {
				if secret, err = s.decrypt(encSecret); err != nil {
					return err
				}
			}
			tr, err := refreshToken(ctx, s.d.HTTP, d.authConfig(), secret, refresh, d.Resource)
			if errors.Is(err, errInvalidGrant) {
				return markExpired()
			}
			if err != nil {
				e := contract.Errorf(contract.CodeUnavailable, "「%s」对方服务连不上，暂时无法续期登录，请稍后重试", r.Title)
				e.Retryable = true
				s.d.Logger.WarnContext(ctx, "个人 MCP 刷新登录凭据失败", "connection", r.ID, "err", err)
				return e
			}
			if tr.RefreshToken == "" {
				tr.RefreshToken = refresh
			}
			at, rt, newExp, err := s.encryptTokens(tr)
			if err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, poq("oauth_save_tokens"), r.ID, owner, at, rt, newExp, s.d.Now()); err != nil {
				return fmt.Errorf("保存续期的登录凭据: %w", err)
			}
			token = tr.AccessToken
			return nil
		})
	if err != nil {
		return "", mapDBError(err)
	}
	if expired {
		return "", errPersonalReauth(r)
	}
	return token, nil
}

func (s *Service) markPersonalExpired(ctx context.Context, owner, id uuid.UUID) {
	err := store.InTx(ctx, s.d.DB, store.TxOptions{Role: store.RolePlatformRW, Session: store.Session{UserID: owner.String()}},
		func(ctx context.Context, tx pgx.Tx) error {
			_, err := tx.Exec(ctx, poq("oauth_mark_expired"), id, owner, s.d.Now())
			return err
		})
	if err != nil {
		s.d.Logger.WarnContext(ctx, "标记个人 MCP 需要重新授权失败", "connection", id, "err", err)
	}
}

// withPersonalCred 以 r 的凭据执行 fn：令牌连接直接执行；登录授权连接取（必要时刷新）访问令牌，
// 对方返回 401 时强制刷新后重试一次，仍 401 则标记需要重新授权（ADR-380）。
func (s *Service) withPersonalCred(ctx context.Context, owner uuid.UUID, r personalRow, sec personalSecret, fn func(doer HTTPDoer, cred credential) error) error {
	if r.AuthKind != authKindOAuth {
		return fn(s.d.HTTP, personalCredential(sec))
	}
	cred := personalCredential(personalSecret{Headers: sec.Headers})
	tok, err := s.personalAccessToken(ctx, owner, r, "")
	if err != nil {
		return err
	}
	cred.Bearer = tok
	cd := &captureDoer{inner: s.d.HTTP}
	if err = fn(cd, cred); err == nil {
		return nil
	}
	if st, _ := cd.denied(); st != 401 {
		return err
	}
	tok, err = s.personalAccessToken(ctx, owner, r, tok)
	if err != nil {
		return err
	}
	cred.Bearer = tok
	cd = &captureDoer{inner: s.d.HTTP}
	if err = fn(cd, cred); err == nil {
		return nil
	}
	if st, _ := cd.denied(); st == 401 {
		s.markPersonalExpired(context.WithoutCancel(ctx), owner, r.ID)
		return errPersonalReauth(r)
	}
	return err
}

// fetchPersonalToolsRow 以连接保存的凭据读取工具；失败时返回业务化原因。
func (s *Service) fetchPersonalToolsRow(ctx context.Context, owner uuid.UUID, r personalRow, sec personalSecret) ([]PersonalTool, string) {
	if r.Transport == TransportStdio {
		r.ownerID = owner
		return s.stdioListTools(ctx, r)
	}
	var tools []PersonalTool
	err := s.withPersonalCred(ctx, owner, r, sec, func(doer HTTPDoer, cred credential) error {
		lctx, cancel := context.WithTimeout(ctx, personalListTimeout)
		defer cancel()
		var err error
		tools, err = listPersonalTools(lctx, doer, r.URL, r.Transport, cred)
		return err
	})
	if err == nil {
		return tools, ""
	}
	if isPersonalReauth(err) {
		return nil, "授权已过期，需要重新授权"
	}
	var ce *contract.Error
	if errors.As(err, &ce) {
		return nil, ce.Message
	}
	return nil, personalErrText(err, personalListTimeout)
}
