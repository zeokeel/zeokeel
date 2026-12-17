package imapi

import (
	"context"
	"encoding/json"
	"net/url"
	"strconv"
	"strings"
)

// 飞书 / Lark 开放平台的默认地址（domain = feishu | lark）。
const (
	FeishuBaseURL = "https://open.feishu.cn"
	LarkBaseURL   = "https://open.larksuite.com"
)

// 飞书的错误码。
const (
	feishuInvalidToken  = 99991663 // tenant_access_token 无效
	feishuTokenExpired  = 99991668 // tenant_access_token 过期
	feishuNoAvailable   = 230013   // 机器人对该用户不可用（不在应用可用范围）
	feishuUserIDInvalid = 99992360 // 用户 ID 无效
	feishuUserNotFound  = 99992361 // 用户不存在
)

// feishuPageSize 是通讯录分页大小。
const feishuPageSize = "50"

// Feishu 是飞书 / Lark 客户端。
type Feishu struct {
	BaseURL string // 非空时覆盖按 domain 选择的地址（测试中指向协议 fake）
	h       *httpc
}

func (f *Feishu) base(domain string) string {
	if f.BaseURL != "" {
		return f.BaseURL
	}
	if domain == "lark" {
		return LarkBaseURL
	}
	return FeishuBaseURL
}

// FeishuStatus 是人员状态。
type FeishuStatus struct {
	IsFrozen    bool `json:"is_frozen"`
	IsResigned  bool `json:"is_resigned"`
	IsActivated bool `json:"is_activated"`
}

// FeishuUser 是飞书用户（登录的 user_info 与通讯录的人员共用；通讯录以 user_id 类型返回 ID）。
type FeishuUser struct {
	UserID          string       `json:"user_id"`
	UnionID         string       `json:"union_id"`
	OpenID          string       `json:"open_id"`
	Name            string       `json:"name"`
	Email           string       `json:"email"`
	EnterpriseEmail string       `json:"enterprise_email"`
	Mobile          string       `json:"mobile"`
	DepartmentIDs   []string     `json:"department_ids"`
	JobTitle        string       `json:"job_title"`
	LeaderUserID    string       `json:"leader_user_id"`
	Status          FeishuStatus `json:"status"`
}

// FeishuDept 是飞书部门（open_department_id）。
type FeishuDept struct {
	Name               string  `json:"name"`
	OpenDepartmentID   string  `json:"open_department_id"`
	ParentDepartmentID string  `json:"parent_department_id"`
	LeaderUserID       string  `json:"leader_user_id"`
	Order              flexInt `json:"order"`
}

// flexInt 接受数字或数字字符串（飞书的 order 为字符串）。
type flexInt int64

func (n *flexInt) UnmarshalJSON(b []byte) error {
	s := strings.Trim(string(b), `"`)
	if s == "" || s == "null" {
		*n = 0
		return nil
	}
	v, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return err
	}
	*n = flexInt(v)
	return nil
}

type feishuResp struct {
	Code int    `json:"code"`
	Msg  string `json:"msg"`
}

func (e feishuResp) err(api string) error {
	if e.Code == 0 {
		return nil
	}
	return &APIError{Vendor: VendorFeishu, API: api, Code: e.Code, Msg: e.Msg,
		permanent: e.Code == feishuNoAvailable || e.Code == feishuUserIDInvalid || e.Code == feishuUserNotFound}
}

func (f *Feishu) key(domain, appID, secret string) string {
	return tokenKey(VendorFeishu, f.base(domain), appID, secret)
}

// TenantToken 返回自建应用的 tenant_access_token（auth/v3/tenant_access_token/internal，缓存到 expire − 300 秒）。
func (f *Feishu) TenantToken(ctx context.Context, domain, appID, secret string) (string, error) {
	return f.h.token(ctx, f.key(domain, appID, secret), func(ctx context.Context) (string, int64, error) {
		var r struct {
			feishuResp
			Token  string `json:"tenant_access_token"`
			Expire int64  `json:"expire"`
		}
		st, b, err := f.h.call(ctx, VendorFeishu, "tenant_access_token", "POST", f.base(domain)+"/open-apis/auth/v3/tenant_access_token/internal", nil,
			map[string]string{"app_id": appID, "app_secret": secret})
		if err != nil {
			return "", 0, err
		}
		if err := decode(VendorFeishu, "tenant_access_token", st, b, &r); err != nil {
			return "", 0, err
		}
		if err := r.err("tenant_access_token"); err != nil {
			return "", 0, err
		}
		return r.Token, r.Expire, nil
	})
}

// withToken 以租户令牌调用 fn；令牌失效时刷新并重试一次。
func (f *Feishu) withToken(ctx context.Context, domain, appID, secret string, fn func(tok string) (feishuResp, error)) error {
	for attempt := 0; ; attempt++ {
		tok, err := f.TenantToken(ctx, domain, appID, secret)
		if err != nil {
			return err
		}
		r, err := fn(tok)
		if err != nil {
			return err
		}
		if (r.Code == feishuInvalidToken || r.Code == feishuTokenExpired) && attempt == 0 {
			f.h.dropToken(f.key(domain, appID, secret))
			continue
		}
		return nil
	}
}

// UserByCode 用授权回调的 code 换取 user_access_token（authen/v2/oauth/token），再读取 authen/v1/user_info。
func (f *Feishu) UserByCode(ctx context.Context, domain, appID, secret, code, redirectURI string) (FeishuUser, error) {
	var tok struct {
		Code        int    `json:"code"`
		AccessToken string `json:"access_token"`
		Error       string `json:"error"`
		Description string `json:"error_description"`
	}
	st, b, err := f.h.call(ctx, VendorFeishu, "oauth/token", "POST", f.base(domain)+"/open-apis/authen/v2/oauth/token", nil,
		map[string]string{"grant_type": "authorization_code", "client_id": appID, "client_secret": secret, "code": code, "redirect_uri": redirectURI})
	if err != nil {
		return FeishuUser{}, err
	}
	if err := decode(VendorFeishu, "oauth/token", st, b, &tok); err != nil {
		return FeishuUser{}, err
	}
	if tok.Code != 0 || tok.AccessToken == "" {
		return FeishuUser{}, &APIError{Vendor: VendorFeishu, API: "oauth/token", Code: tok.Code, Msg: strings.TrimSpace(tok.Error + " " + tok.Description)}
	}
	var r struct {
		feishuResp
		Data FeishuUser `json:"data"`
	}
	st, b, err = f.h.call(ctx, VendorFeishu, "user_info", "GET", f.base(domain)+"/open-apis/authen/v1/user_info",
		map[string]string{"Authorization": "Bearer " + tok.AccessToken}, nil)
	if err != nil {
		return FeishuUser{}, err
	}
	if err := decode(VendorFeishu, "user_info", st, b, &r); err != nil {
		return FeishuUser{}, err
	}
	if err := r.err("user_info"); err != nil {
		return FeishuUser{}, err
	}
	return r.Data, nil
}

// cardContent 构造交互式卡片（标题、正文、按钮）。
func cardContent(c Card) string {
	elems := []any{}
	if c.Body != "" {
		elems = append(elems, map[string]any{"tag": "div", "text": map[string]any{"tag": "lark_md", "content": truncRunes(c.Body, 2000)}})
	}
	if c.URL != "" {
		elems = append(elems, map[string]any{"tag": "action", "actions": []any{map[string]any{"tag": "button", "type": "primary",
			"text": map[string]any{"tag": "plain_text", "content": c.button()}, "url": c.URL}}})
	}
	b, _ := json.Marshal(map[string]any{"config": map[string]any{"wide_screen_mode": true},
		"header":   map[string]any{"title": map[string]any{"tag": "plain_text", "content": truncRunes(c.Title, 100)}},
		"elements": elems})
	return string(b)
}

// SendCard 给一个用户（user_id）发送交互式卡片（im/v1/messages）。对该用户不可见、用户不存在时返回 Permanent 错误。
func (f *Feishu) SendCard(ctx context.Context, domain, appID, secret, userID string, c Card) error {
	if err := c.Validate(); err != nil {
		return err
	}
	body := map[string]any{"receive_id": userID, "msg_type": "interactive", "content": cardContent(c)}
	var apiErr error
	err := f.withToken(ctx, domain, appID, secret, func(tok string) (feishuResp, error) {
		var r feishuResp
		st, b, err := f.h.call(ctx, VendorFeishu, "im/messages", "POST", f.base(domain)+"/open-apis/im/v1/messages?receive_id_type=user_id",
			map[string]string{"Authorization": "Bearer " + tok}, body)
		if err != nil {
			return feishuResp{}, err
		}
		if st >= 400 && st < 500 && len(b) > 0 && json.Unmarshal(b, &r) == nil && r.Code != 0 {
			// 飞书对业务错误也可能返回 HTTP 400，按错误码判断
			apiErr = r.err("im/messages")
			return r, nil
		}
		if err := decode(VendorFeishu, "im/messages", st, b, &r); err != nil {
			return feishuResp{}, err
		}
		apiErr = r.err("im/messages")
		return r, nil
	})
	if err != nil {
		return err
	}
	return apiErr
}

// page 以租户令牌分页读取（page_token），对每页调用 each。
func (f *Feishu) page(ctx context.Context, domain, appID, secret, api, path string, q url.Values, each func(raw json.RawMessage) error) error {
	token := ""
	for {
		qq := url.Values{}
		for k, v := range q {
			qq[k] = v
		}
		qq.Set("page_size", feishuPageSize)
		if token != "" {
			qq.Set("page_token", token)
		}
		var r struct {
			feishuResp
			Data struct {
				HasMore   bool            `json:"has_more"`
				PageToken string          `json:"page_token"`
				Items     json.RawMessage `json:"items"`
			} `json:"data"`
		}
		var apiErr error
		err := f.withToken(ctx, domain, appID, secret, func(tok string) (feishuResp, error) {
			st, b, err := f.h.call(ctx, VendorFeishu, api, "GET", f.base(domain)+path+"?"+qq.Encode(), map[string]string{"Authorization": "Bearer " + tok}, nil)
			if err != nil {
				return feishuResp{}, err
			}
			if err := decode(VendorFeishu, api, st, b, &r); err != nil {
				return feishuResp{}, err
			}
			apiErr = r.err(api)
			return r.feishuResp, nil
		})
		if err != nil {
			return err
		}
		if apiErr != nil {
			return apiErr
		}
		if len(r.Data.Items) > 0 && string(r.Data.Items) != "null" {
			if err := each(r.Data.Items); err != nil {
				return err
			}
		}
		if !r.Data.HasMore || r.Data.PageToken == "" {
			return nil
		}
		token = r.Data.PageToken
	}
}

// Departments 从 root（"0" 为根部门）开始逐层读取下级部门（contact/v3/departments/{id}/children，按层广度优先），
// 不含 root 本身。
func (f *Feishu) Departments(ctx context.Context, domain, appID, secret, root string) ([]FeishuDept, error) {
	if root == "" {
		root = "0"
	}
	var out []FeishuDept
	seen := map[string]bool{root: true}
	queue := []string{root}
	for len(queue) > 0 {
		id := queue[0]
		queue = queue[1:]
		q := url.Values{"department_id_type": {"open_department_id"}, "user_id_type": {"user_id"}}
		err := f.page(ctx, domain, appID, secret, "departments/children", "/open-apis/contact/v3/departments/"+url.PathEscape(id)+"/children", q,
			func(raw json.RawMessage) error {
				var items []FeishuDept
				if err := json.Unmarshal(raw, &items); err != nil {
					return err
				}
				for _, d := range items {
					if d.OpenDepartmentID == "" || seen[d.OpenDepartmentID] {
						continue
					}
					seen[d.OpenDepartmentID] = true
					out = append(out, d)
					queue = append(queue, d.OpenDepartmentID)
				}
				return nil
			})
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

// Department 读取单个部门（contact/v3/departments/{id}），用于同步范围的根部门。
func (f *Feishu) Department(ctx context.Context, domain, appID, secret, id string) (FeishuDept, error) {
	var r struct {
		feishuResp
		Data struct {
			Department FeishuDept `json:"department"`
		} `json:"data"`
	}
	var apiErr error
	q := url.Values{"department_id_type": {"open_department_id"}, "user_id_type": {"user_id"}}
	err := f.withToken(ctx, domain, appID, secret, func(tok string) (feishuResp, error) {
		st, b, err := f.h.call(ctx, VendorFeishu, "departments/get", "GET", f.base(domain)+"/open-apis/contact/v3/departments/"+url.PathEscape(id)+"?"+q.Encode(),
			map[string]string{"Authorization": "Bearer " + tok}, nil)
		if err != nil {
			return feishuResp{}, err
		}
		if err := decode(VendorFeishu, "departments/get", st, b, &r); err != nil {
			return feishuResp{}, err
		}
		apiErr = r.err("departments/get")
		return r.feishuResp, nil
	})
	if err != nil {
		return FeishuDept{}, err
	}
	return r.Data.Department, apiErr
}

// UsersByDepartment 读取直属于部门的人员（contact/v3/users/find_by_department，user_id_type = user_id）。
func (f *Feishu) UsersByDepartment(ctx context.Context, domain, appID, secret, dept string) ([]FeishuUser, error) {
	var out []FeishuUser
	q := url.Values{"department_id": {dept}, "department_id_type": {"open_department_id"}, "user_id_type": {"user_id"}}
	err := f.page(ctx, domain, appID, secret, "users/find_by_department", "/open-apis/contact/v3/users/find_by_department", q,
		func(raw json.RawMessage) error {
			var items []FeishuUser
			if err := json.Unmarshal(raw, &items); err != nil {
				return err
			}
			out = append(out, items...)
			return nil
		})
	return out, err
}
