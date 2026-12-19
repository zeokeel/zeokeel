package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
)

// fakeServer 是 zeokeel HTTP 接口的最小内存实现：登录、/api/call 能力（带确认闸门）、/oauth/token。
// 只实现数据生成器用到的能力与行为。
type fakeServer struct {
	t      *testing.T
	srv    *httptest.Server
	origin string

	mu       sync.Mutex
	users    map[string]string // username → id
	groups   map[string]string // name → id
	members  map[string]bool   // user id
	apps     map[string]*fakeApp
	pending  map[string]fakePending
	confirms int
	calls    map[string]int
	tokens   []string // 已签发令牌的 resource
	// itemsAtToken 是每次签发令牌时全部应用的记录总数（令牌有效期 10 分钟，应在造数全部完成后签发）
	itemsAtToken []int
	failOnce     map[string]bool
	notYet       map[string]int // 能力 → 前若干次返回 404 not_found（模拟发布后注册表尚未加载新快照）
	settings     map[string]any
	jwk          map[string]any
	jtis         map[string]bool
}

type fakeApp struct {
	status   string
	source   string
	draft    string
	items    []string
	bindings []string
}

type fakePending struct {
	capID string
	args  json.RawMessage
}

// 需要人工确认的能力（第 10.1.2 节：平台管理、DSL 发布、角色绑定）。
func needsConfirm(capID string) bool {
	switch {
	case strings.HasPrefix(capID, "platform.user.create"), capID == "platform.group.create", capID == "platform.group.add_member",
		capID == "platform.app.create", capID == "platform.oauth.client.create", capID == "platform.settings.update",
		strings.HasSuffix(capID, ".dsl.publish"), strings.HasSuffix(capID, ".role.bind"):
		return true
	}
	return false
}

func newFakeServer(t *testing.T) *fakeServer {
	f := &fakeServer{t: t, users: map[string]string{}, groups: map[string]string{}, members: map[string]bool{},
		apps: map[string]*fakeApp{}, pending: map[string]fakePending{}, calls: map[string]int{}, failOnce: map[string]bool{}, notYet: map[string]int{}, settings: map[string]any{}, jtis: map[string]bool{}}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /auth/login", f.login)
	mux.HandleFunc("POST /api/call/{cap}", f.call)
	mux.HandleFunc("POST /oauth/token", f.token)
	mux.HandleFunc("GET /.well-known/oauth-authorization-server", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, 200, map[string]any{"issuer": f.origin, "token_endpoint": f.origin + "/oauth/token"})
	})
	f.srv = httptest.NewServer(mux)
	f.origin = f.srv.URL
	t.Cleanup(f.srv.Close)
	return f
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func errBody(code, msg string) map[string]any { return map[string]any{"code": code, "message": msg} }

func (f *fakeServer) login(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Origin") != f.origin {
		writeJSON(w, 403, errBody("forbidden", "来源"))
		return
	}
	var in struct{ Username, Password string }
	_ = json.NewDecoder(r.Body).Decode(&in)
	if in.Username != "admin" || in.Password != "admin-pass" {
		writeJSON(w, 401, errBody("unauthenticated", "登录失败"))
		return
	}
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: "sid-1", Path: "/", Secure: true, HttpOnly: true})
	writeJSON(w, 200, map[string]any{"status": "ok"})
}

func (f *fakeServer) call(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Origin") != f.origin {
		writeJSON(w, 403, errBody("forbidden", "来源"))
		return
	}
	if c, err := r.Cookie(sessionCookie); err != nil || c.Value != "sid-1" {
		writeJSON(w, 401, errBody("unauthenticated", "未登录"))
		return
	}
	if !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		writeJSON(w, 400, errBody("invalid_input", "content-type"))
		return
	}
	capID := r.PathValue("cap")
	body, _ := io.ReadAll(r.Body)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls[capID]++
	if f.failOnce[capID] {
		delete(f.failOnce, capID)
		writeJSON(w, 503, errBody("unavailable", "暂时不可用"))
		return
	}
	if f.notYet[capID] > 0 {
		f.notYet[capID]--
		writeJSON(w, 404, errBody("not_found", "能力 "+capID+" 不存在"))
		return
	}
	if capID == "platform.confirmation.decide" {
		var in struct{ ID, Decision string }
		_ = json.Unmarshal(body, &in)
		p, ok := f.pending[in.ID]
		if !ok {
			writeJSON(w, 409, errBody("conflict", "确认已处理"))
			return
		}
		delete(f.pending, in.ID)
		f.confirms++
		status, v, e := f.exec(p.capID, p.args)
		if e != nil {
			writeJSON(w, 200, map[string]any{"id": in.ID, "status": "failed", "error": e})
			return
		}
		_ = status
		writeJSON(w, 200, map[string]any{"id": in.ID, "status": "executed", "result": v})
		return
	}
	if needsConfirm(capID) {
		id := uuid.NewString()
		f.pending[id] = fakePending{capID: capID, args: body}
		writeJSON(w, 428, map[string]any{"code": "confirmation_required", "message": "需要确认", "confirmUrl": f.origin + "/confirm/" + id,
			"confirmationId": id, "expiresAt": "2099-01-01T00:00:00Z"})
		return
	}
	status, v, e := f.exec(capID, body)
	if e != nil {
		writeJSON(w, status, e)
		return
	}
	writeJSON(w, 200, v)
}

// exec 执行能力，返回 (HTTP 状态, 结果值, 错误体)。调用方持有锁。
func (f *fakeServer) exec(capID string, body json.RawMessage) (int, any, map[string]any) {
	var in map[string]any
	_ = json.Unmarshal(body, &in)
	str := func(k string) string { s, _ := in[k].(string); return s }
	switch capID {
	case "platform.user.create":
		u := str("username")
		if _, ok := f.users[u]; ok {
			return 409, nil, errBody("conflict", "用户名已存在")
		}
		if str("password") == "" {
			return 400, nil, errBody("invalid_input", "缺少密码")
		}
		f.users[u] = uuid.NewString()
		return 200, map[string]any{"id": f.users[u], "username": u}, nil
	case "platform.user.list":
		var items []map[string]any
		for u, id := range f.users {
			if strings.Contains(u, str("query")) {
				items = append(items, map[string]any{"id": id, "username": u})
			}
		}
		return 200, map[string]any{"items": items}, nil
	case "platform.group.list":
		var items []map[string]any
		for n, id := range f.groups {
			if strings.Contains(n, str("query")) {
				items = append(items, map[string]any{"id": id, "name": n})
			}
		}
		return 200, map[string]any{"items": items}, nil
	case "platform.group.create":
		f.groups[str("name")] = uuid.NewString()
		return 200, map[string]any{"id": f.groups[str("name")], "name": str("name")}, nil
	case "platform.group.add_member":
		ids, _ := in["userIds"].([]any)
		if len(ids) > 100 {
			return 400, nil, errBody("invalid_input", "userIds 过多")
		}
		for _, id := range ids {
			f.members[id.(string)] = true
		}
		return 200, map[string]any{"id": str("id"), "added": len(ids)}, nil
	case "platform.app.create":
		k := str("key")
		if _, ok := f.apps[k]; ok {
			return 409, nil, errBody("conflict", "key 已存在")
		}
		f.apps[k] = &fakeApp{status: "provisioning", source: "apiVersion: zeokeel.com/v1\nkind: Application\nmetadata:\n  name: " + k +
			"\n  id: app_01JG2K8M4N6P8R0T2V4X6Z8B00\n  title: x\n"}
		return 200, map[string]any{"key": k, "status": "provisioning"}, nil
	case "platform.app.get":
		a, ok := f.apps[str("key")]
		if !ok {
			return 404, nil, errBody("not_found", "应用不存在")
		}
		st := a.status
		a.status = "active" // 第二次查询时已完成建库
		return 200, map[string]any{"key": str("key"), "status": st}, nil
	case "platform.settings.update":
		f.settings[str("key")] = in["value"]
		return 200, map[string]any{"key": str("key"), "value": in["value"]}, nil
	case "platform.oauth.client.create":
		svc := uuid.NewString()
		f.users["svc-perf"] = svc
		jwks, _ := in["jwks"].(map[string]any)
		keys, _ := jwks["keys"].([]any)
		if len(keys) != 1 {
			return 400, nil, errBody("invalid_input", "需要 jwks")
		}
		f.jwk = keys[0].(map[string]any)
		// 与当前实现一致：确认后执行的结果只保存标识性字段（第 10.7 节），serviceUserId 需用 client.get 读取，
		// clientSecret 也不会返回（因此使用 private_key_jwt）。
		return 200, map[string]any{"id": "svc-client", "kind": "service"}, nil
	case "platform.oauth.client.get":
		return 200, map[string]any{"id": str("id"), "kind": "service", "serviceUserId": f.users["svc-perf"]}, nil
	}
	key, rest, _ := strings.Cut(capID, ".")
	a, ok := f.apps[key]
	if !ok || a.status != "active" {
		return 404, nil, errBody("not_found", "能力不存在")
	}
	switch rest {
	case "dsl.get":
		return 200, map[string]any{"source": a.source}, nil
	case "dsl.draft.save":
		a.draft = str("source")
		if !strings.Contains(a.draft, "app_01JG2K8M4N6P8R0T2V4X6Z8B00") || !strings.Contains(a.draft, "name: "+key+"\n") {
			return 200, map[string]any{"id": "d", "contentHash": "h", "valid": false, "diagnostics": []any{map[string]any{"message": "应用 ID 不符"}}}, nil
		}
		return 200, map[string]any{"id": "d", "contentHash": "h1", "valid": true, "diagnostics": []any{}}, nil
	case "dsl.publish":
		if str("contentHash") != "h1" {
			return 409, nil, errBody("conflict", "草稿已变化")
		}
		a.source = a.draft
		// 与当前实现一致：确认后执行的结果只保存标识性字段，不含 migrationId（需用 migration.list 查找）。
		return 200, map[string]any{"status": "queued"}, nil
	case "migration.list":
		return 200, map[string]any{"items": []map[string]any{{"id": "mig_01JG2K8M4N6P8R0T2V4X6Z8B00", "kind": "publish", "status": "completed"}}}, nil
	case "migration.get":
		if str("id") != "mig_01JG2K8M4N6P8R0T2V4X6Z8B00" {
			return 400, nil, errBody("invalid_input", "id 格式不正确")
		}
		return 200, map[string]any{"id": str("id"), "status": "completed"}, nil
	case "role.bind":
		if f.notYet[key+".item.aggregate"] > 0 { // 新快照尚未加载：角色还不存在
			return 200, nil, errBody("validation_failed", "应用 "+key+" 没有角色 "+str("role"))
		}
		a.bindings = append(a.bindings, str("role")+"/"+str("subjectType")+"/"+str("subjectId"))
		return 200, map[string]any{"role": str("role"), "created": true}, nil
	case "item.create":
		if str("name") == "" {
			return 400, nil, errBody("validation_failed", "缺少 name")
		}
		id := uuid.NewString()
		a.items = append(a.items, id)
		return 200, map[string]any{"id": id, "row_version": 1}, nil
	case "item.aggregate":
		return 200, map[string]any{"items": []map[string]any{{"n": len(a.items)}}}, nil
	case "item.query":
		lim, _ := in["limit"].(float64)
		var items []map[string]any
		for i, id := range a.items {
			if i >= int(lim) {
				break
			}
			items = append(items, map[string]any{"id": id, "row_version": 1})
		}
		return 200, map[string]any{"items": items}, nil
	}
	return 404, nil, errBody("not_found", fmt.Sprintf("能力 %s 不存在", capID))
}

func (f *fakeServer) token(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	f.mu.Lock()
	defer f.mu.Unlock()
	if r.Form.Get("client_assertion_type") != "urn:ietf:params:oauth:client-assertion-type:jwt-bearer" || f.jwk == nil {
		writeJSON(w, 401, map[string]any{"error": "invalid_client"})
		return
	}
	claims, err := verifyES256(r.Form.Get("client_assertion"), f.jwk)
	if err != nil || claims["sub"] != "svc-client" || claims["iss"] != "svc-client" || claims["aud"] != f.origin || f.jtis[claims["jti"].(string)] ||
		r.Form.Get("grant_type") != "client_credentials" {
		writeJSON(w, 401, map[string]any{"error": "invalid_client", "error_description": fmt.Sprint(err)})
		return
	}
	f.jtis[claims["jti"].(string)] = true
	res := r.Form.Get("resource")
	f.tokens = append(f.tokens, res+" "+r.Form.Get("scope"))
	total := 0
	for _, a := range f.apps {
		total += len(a.items)
	}
	f.itemsAtToken = append(f.itemsAtToken, total)
	writeJSON(w, 200, map[string]any{"access_token": "tok:" + res, "token_type": "Bearer", "expires_in": 3600})
}

// verifyES256 验证 ES256 JWS 并返回声明。
func verifyES256(tok string, jwk map[string]any) (map[string]any, error) {
	parts := strings.Split(tok, ".")
	if len(parts) != 3 {
		return nil, fmt.Errorf("不是 JWS")
	}
	var hdr map[string]any
	hb, _ := base64.RawURLEncoding.DecodeString(parts[0])
	if json.Unmarshal(hb, &hdr) != nil || hdr["alg"] != "ES256" || hdr["kid"] != jwk["kid"] {
		return nil, fmt.Errorf("头部不符：%s", hb)
	}
	xb, _ := base64.RawURLEncoding.DecodeString(jwk["x"].(string))
	yb, _ := base64.RawURLEncoding.DecodeString(jwk["y"].(string))
	pub, err := ecdsa.ParseUncompressedPublicKey(elliptic.P256(), append(append([]byte{4}, xb...), yb...))
	if err != nil {
		return nil, err
	}
	sig, _ := base64.RawURLEncoding.DecodeString(parts[2])
	if len(sig) != 64 {
		return nil, fmt.Errorf("签名长度 %d", len(sig))
	}
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if !ecdsa.Verify(pub, digest[:], new(big.Int).SetBytes(sig[:32]), new(big.Int).SetBytes(sig[32:])) {
		return nil, fmt.Errorf("签名无效")
	}
	var claims map[string]any
	cb, _ := base64.RawURLEncoding.DecodeString(parts[1])
	return claims, json.Unmarshal(cb, &claims)
}
