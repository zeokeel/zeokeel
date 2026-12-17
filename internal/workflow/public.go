package workflow

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"math/bits"
	"net/http"
	"net/mail"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/crypto"
	"github.com/zeokeel/zeokeel/internal/store"
)

// 公开表单（ADR-086，第 11.11 节）：外部人员无需账号填写，服务端以 runAs 身份调用 <app>.<obj>.create。
// 令牌都是无状态的签名令牌（平台签名密钥，用途区分），不存库：
//   - formToken：{app, form, 发放时间, 工作量证明挑战, 难度}，2 小时有效；
//   - codeToken：邮箱验证码（以 HMAC 绑定 app、form、邮箱与验证码），10 分钟有效；
//   - fileRef：上传的文件（绑定 formToken 与字段），提交时换回文件 ID；
//   - statusToken：进度链接 {app, form, 记录 ID, 到期}，默认 180 天。
// 公开表单只服务正式版（测试版没有匿名入口）。

// 令牌用途（crypto.Signer 的用途标签，一种用途的签名不能用于另一种）。
const (
	purposePublicForm   crypto.Purpose = "public_form"
	purposePublicCode   crypto.Purpose = "public_code"
	purposePublicFile   crypto.Purpose = "public_file"
	purposePublicStatus crypto.Purpose = "public_status"
)

// 公开表单的限制（ADR-086 第 2、4 条）。
const (
	formTokenTTL      = 2 * time.Hour
	codeTTL           = 10 * time.Minute
	codePerEmailHour  = 5
	codeMaxFailures   = 5
	uploadsPerIPHour  = 30
	maxNonceLength    = 64
	publicStatusTitle = "进度查询"
)

// formClaims 是 formToken 的内容。
type formClaims struct {
	App       string `json:"a"`
	Form      string `json:"f"`
	Issued    int64  `json:"t"`
	Challenge string `json:"c"`
	Bits      int    `json:"b"`
}

type codeClaims struct {
	App     string `json:"a"`
	Form    string `json:"f"`
	Email   string `json:"e"`
	Expires int64  `json:"x"`
	MAC     string `json:"m"`
}

type fileClaims struct {
	App   string `json:"a"`
	Form  string `json:"f"`
	Field string `json:"d"`
	File  string `json:"i"`
	Key   string `json:"k"` // formToken 的摘要
}

type statusClaims struct {
	App     string `json:"a"`
	Form    string `json:"f"`
	Record  string `json:"r"`
	Expires int64  `json:"x"`
}

var b64 = base64.RawURLEncoding

// signToken 返回 Base64URL(JSON) "." Base64URL(HMAC)。
func signToken(s CursorSigner, p crypto.Purpose, claims any) string {
	b, _ := json.Marshal(claims)
	return b64.EncodeToString(b) + "." + b64.EncodeToString(s.Sign(p, b))
}

// verifyToken 校验签名并解码内容。
func verifyToken(s CursorSigner, p crypto.Purpose, tok string, out any) bool {
	body, sig, ok := strings.Cut(tok, ".")
	if !ok || s == nil {
		return false
	}
	b, err := b64.DecodeString(body)
	if err != nil {
		return false
	}
	mac, err := b64.DecodeString(sig)
	if err != nil || !s.Verify(p, b, mac) {
		return false
	}
	return json.Unmarshal(b, out) == nil
}

func digest(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// leadingZeroBits 返回摘要的前导零位数。
func leadingZeroBits(sum [32]byte) int {
	n := 0
	for _, c := range sum {
		if c == 0 {
			n += 8
			continue
		}
		return n + bits.LeadingZeros8(c)
	}
	return n
}

// checkPoW 校验工作量证明：sha256(challenge ‖ nonce) 的前 bits 位为 0（ADR-086 第 4 条）。
func checkPoW(challenge, nonce string, need int) bool {
	if need <= 0 {
		return true
	}
	if nonce == "" || len(nonce) > maxNonceLength {
		return false
	}
	return leadingZeroBits(sha256.Sum256([]byte(challenge+nonce))) >= need
}

func validEmail(s string) bool {
	a, err := mail.ParseAddress(s)
	return err == nil && a.Address == s && a.Name == "" && strings.Contains(s[strings.LastIndexByte(s, '@')+1:], ".")
}

var templateRef = regexp.MustCompile(`\{([a-z][a-z0-9_]*)\}`)

// displayValue 返回字段值的显示文本（枚举显示为标题）。
func displayValue(v any, info publicFieldInfo) string {
	switch x := v.(type) {
	case nil:
		return ""
	case []any:
		parts := make([]string, 0, len(x))
		for _, it := range x {
			parts = append(parts, displayValue(it, info))
		}
		return strings.Join(parts, "、")
	case float64:
		if x == float64(int64(x)) {
			return fmt.Sprint(int64(x))
		}
	}
	s := fmt.Sprint(v)
	if t, ok := info.Enum[s]; ok {
		return t
	}
	return s
}

// fillTemplate 把成功提示中的 {字段名} 替换为新记录的显示值；不存在的字段替换为空。
func fillTemplate(tpl string, rec map[string]any, info map[string]publicFieldInfo) string {
	return templateRef.ReplaceAllStringFunc(tpl, func(m string) string {
		name := m[1 : len(m)-1]
		return displayValue(rec[name], info[name])
	})
}

// dayStart 返回 t 在 loc 中当天的零点。
func dayStart(t time.Time, loc *time.Location) time.Time {
	y, m, d := t.In(loc).Date()
	return time.Date(y, m, d, 0, 0, 0, 0, loc)
}

func publicErr(code contract.Code, msg string) *contract.Error {
	return contract.Errorf(code, "%s", msg)
}

var (
	errFormNotFound = func() *contract.Error { return publicErr(contract.CodeNotFound, "表单不存在或已下线") }
	errFormExpired  = func() *contract.Error {
		return publicErr(contract.CodeInvalidInput, "页面已过期，请刷新后重新填写")
	}
)

// publicForm 返回正式版中的公开表单定义。
func (e *Engine) publicForm(ctx context.Context, app, form string) (*AppDefs, *PublicFormDef, error) {
	if _, err := store.AppNamesFor(app); err != nil {
		return nil, nil, errFormNotFound()
	}
	defs, err := e.d.Defs.Current(ctx, app)
	if err != nil {
		if errors.Is(err, ErrNotPublished) || isMissingApp(err) {
			return nil, nil, errFormNotFound()
		}
		return nil, nil, err
	}
	pf := defs.PublicForms[form]
	if pf == nil {
		return nil, nil, errFormNotFound()
	}
	return defs, pf, nil
}

// formToken 校验 formToken 属于该表单且未过期。
func (e *Engine) formToken(app, form, tok string) (*formClaims, error) {
	var c formClaims
	if e.d.Signer == nil || !verifyToken(e.d.Signer, purposePublicForm, tok, &c) || c.App != app || c.Form != form {
		return nil, errFormExpired()
	}
	if e.d.Now().Sub(time.Unix(c.Issued, 0)) > formTokenTTL {
		return nil, errFormExpired()
	}
	return &c, nil
}

// PublicFormInfo 返回公开表单页面所需的信息与新的 formToken（GET /api/public/forms/{app}/{form}）。
func (e *Engine) PublicFormInfo(ctx context.Context, app, form, _ string) (map[string]any, error) {
	defs, pf, err := e.publicForm(ctx, app, form)
	if err != nil {
		return nil, err
	}
	if e.d.Signer == nil {
		return nil, publicErr(contract.CodeUnavailable, "表单暂时无法使用")
	}
	now := e.d.Now()
	out := map[string]any{"app": app, "form": pf.Name, "title": pf.Title, "intro": pf.Intro, "brand": pf.brand,
		"submitLabel": pf.SubmitLabel, "schema": pf.schema, "identity": map[string]any{"mode": pf.IdentityMode, "emailField": pf.EmailField},
		"antiSpam": map[string]any{"honeypot": pf.Honeypot, "minSeconds": pf.MinSeconds, "proofOfWork": pf.PoWBits},
		"status":   len(pf.StatusFields) > 0, "open": pf.open(now, defs.Loc)}
	if len(pf.uischema) > 0 {
		out["uischema"] = json.RawMessage(pf.uischema)
	}
	if !pf.open(now, defs.Loc) {
		return out, nil
	}
	ch := make([]byte, 16)
	_, _ = rand.Read(ch)
	c := formClaims{App: app, Form: pf.Name, Issued: now.Unix(), Challenge: b64.EncodeToString(ch), Bits: pf.PoWBits}
	out["formToken"] = signToken(e.d.Signer, purposePublicForm, c)
	out["challenge"] = c.Challenge
	out["expiresAt"] = now.Add(formTokenTTL).UTC().Format(time.RFC3339)
	return out, nil
}

// PublicCodeInput 是 POST …/code 的输入。
type PublicCodeInput struct {
	FormToken string `json:"formToken"`
	Email     string `json:"email"`
}

// PublicCode 向邮箱发送 6 位验证码（identity.mode = email），返回 codeToken。
func (e *Engine) PublicCode(ctx context.Context, app, form string, raw json.RawMessage, ip string) (map[string]any, error) {
	var in PublicCodeInput
	if err := json.Unmarshal(raw, &in); err != nil {
		return nil, publicErr(contract.CodeInvalidInput, "请求内容格式不正确")
	}
	_, pf, err := e.publicForm(ctx, app, form)
	if err != nil {
		return nil, err
	}
	if pf.IdentityMode != "email" {
		return nil, publicErr(contract.CodeInvalidInput, "该表单不需要邮箱验证")
	}
	if _, err := e.formToken(app, form, in.FormToken); err != nil {
		return nil, err
	}
	email := strings.ToLower(strings.TrimSpace(in.Email))
	if !validEmail(email) {
		return nil, &contract.Error{Code: contract.CodeValidationFailed, Message: "请填写正确的邮箱地址",
			FieldErrors: []contract.FieldError{{Field: pf.EmailField, Reason: "format", Message: "请填写正确的邮箱地址"}}}
	}
	if e.d.Mailer == nil {
		return nil, publicErr(contract.CodeUnavailable, "暂时无法发送验证码，请稍后再试")
	}
	now := e.d.Now()
	if !e.ext.hit("code:"+email, codePerEmailHour, now) || !e.ext.hit("code-ip:"+ip, codePerEmailHour*4, now) {
		ce := publicErr(contract.CodeRateLimited, "验证码发送太频繁了，请稍后再试")
		ce.Retryable = true
		return nil, ce
	}
	n, err := rand.Int(rand.Reader, big.NewInt(1_000_000))
	if err != nil {
		return nil, err
	}
	code := fmt.Sprintf("%06d", n.Int64())
	exp := now.Add(codeTTL)
	tok := signToken(e.d.Signer, purposePublicCode, codeClaims{App: app, Form: pf.Name, Email: email, Expires: exp.Unix(),
		MAC: b64.EncodeToString(e.d.Signer.Sign(purposePublicCode, []byte(app+"\n"+pf.Name+"\n"+email+"\n"+code)))})
	body := fmt.Sprintf("你好：\n\n你正在填写「%s」，验证码是 %s，10 分钟内有效。\n\n如果不是你本人操作，请忽略这封邮件。\n", pf.Title, code)
	if err := e.d.Mailer.Send(ctx, []string{email}, pf.brand.Title+"：邮箱验证码 "+code, body); err != nil {
		e.d.Logger.Error("发送公开表单验证码失败", "app", app, "form", form, "err", err)
		return nil, publicErr(contract.CodeUnavailable, "验证码发送失败，请稍后再试")
	}
	return map[string]any{"codeToken": tok, "expiresAt": exp.UTC().Format(time.RFC3339)}, nil
}

// checkCode 校验邮箱验证码；错误超过 5 次后该 codeToken 作废。
func (e *Engine) checkCode(app string, pf *PublicFormDef, tok, code, email string) error {
	var c codeClaims
	bad := &contract.Error{Code: contract.CodeValidationFailed, Message: "验证码不正确或已过期",
		FieldErrors: []contract.FieldError{{Field: "code", Reason: "invalid", Message: "验证码不正确或已过期"}}}
	if tok == "" {
		bad.Message, bad.FieldErrors[0].Message = "请先获取并填写邮箱验证码", "请先获取并填写邮箱验证码"
		return bad
	}
	if !verifyToken(e.d.Signer, purposePublicCode, tok, &c) || c.App != app || c.Form != pf.Name || e.d.Now().Unix() > c.Expires {
		return bad
	}
	if c.Email != strings.ToLower(strings.TrimSpace(email)) {
		bad.Message = "邮箱与获取验证码时填写的不一致"
		bad.FieldErrors[0] = contract.FieldError{Field: pf.EmailField, Reason: "mismatch", Message: bad.Message}
		return bad
	}
	key := "codefail:" + digest(tok)
	mac, _ := b64.DecodeString(c.MAC)
	want := e.d.Signer.Sign(purposePublicCode, []byte(app+"\n"+pf.Name+"\n"+c.Email+"\n"+strings.TrimSpace(code)))
	if !hmac.Equal(mac, want) {
		if e.ext.fail(key) >= codeMaxFailures {
			bad.Message, bad.FieldErrors[0].Message = "验证码错误次数过多，请重新获取", "验证码错误次数过多，请重新获取"
		}
		return bad
	}
	e.ext.mu.Lock()
	n := e.ext.codeFail[key]
	e.ext.mu.Unlock()
	if n >= codeMaxFailures {
		bad.Message, bad.FieldErrors[0].Message = "验证码错误次数过多，请重新获取", "验证码错误次数过多，请重新获取"
		return bad
	}
	return nil
}

// PublicUploadInput 是 POST …/upload 的输入。
type PublicUploadInput struct {
	FormToken string `json:"formToken"`
	Field     string `json:"field"`
	Name      string `json:"name"`
	Size      int64  `json:"size"`
	MIME      string `json:"mime"`
}

// PublicUpload 以 runAs 身份调用 <app>.file.upload，返回上传地址、令牌与提交时使用的文件引用 ref。
func (e *Engine) PublicUpload(ctx context.Context, app, form string, raw json.RawMessage, ip string) (map[string]any, error) {
	var in PublicUploadInput
	if err := json.Unmarshal(raw, &in); err != nil {
		return nil, publicErr(contract.CodeInvalidInput, "请求内容格式不正确")
	}
	defs, pf, err := e.publicForm(ctx, app, form)
	if err != nil {
		return nil, err
	}
	if !pf.open(e.d.Now(), defs.Loc) {
		return nil, publicErr(contract.CodeForbidden, "该表单已停止收集")
	}
	if _, err := e.formToken(app, form, in.FormToken); err != nil {
		return nil, err
	}
	lt := pf.fieldInfo[in.Field].Logical
	if !slices.Contains(pf.Fields, in.Field) || (lt != "file" && lt != "multifile") {
		return nil, publicErr(contract.CodeInvalidInput, "该字段不能上传文件")
	}
	if !e.ext.hit("upload:"+app+"/"+form+":"+ip, uploadsPerIPHour, e.d.Now()) {
		ce := publicErr(contract.CodeRateLimited, "上传太频繁了，请稍后再试")
		ce.Retryable = true
		return nil, ce
	}
	p, err := e.runAsPrincipal(ctx, app, pf.RunAs, "publicform:"+pf.ID)
	if err != nil {
		return nil, err
	}
	args, _ := json.Marshal(map[string]any{"object": pf.Object, "field": in.Field, "name": in.Name, "size": in.Size, "mime": in.MIME})
	res, err := e.d.Invoker.Invoke(ctx, p, app+".file.upload", args)
	if err != nil {
		return nil, err
	}
	m, _ := normalizeJSON(res.Value).(map[string]any)
	id, _ := m["fileId"].(string)
	if id == "" {
		return nil, errors.New("file.upload 未返回 fileId")
	}
	m["ref"] = signToken(e.d.Signer, purposePublicFile, fileClaims{App: app, Form: pf.Name, Field: in.Field, File: id, Key: digest(in.FormToken)})
	return m, nil
}

// PublicSubmitInput 是 POST /api/public/forms/{app}/{form} 的输入。
type PublicSubmitInput struct {
	FormToken string         `json:"formToken"`
	Nonce     string         `json:"nonce"`
	Values    map[string]any `json:"values"`
	Honeypot  string         `json:"website"`
	Code      string         `json:"code"`
	CodeToken string         `json:"codeToken"`
}

// PublicSubmit 提交公开表单（ADR-086 第 3、4 条）：依次检查表单开放、formToken、蜜罐、最短填写时间、工作量证明、
// 每 IP 每小时次数、每天总数与邮箱验证码，再以 runAs 身份调用 <app>.<obj>.create（幂等键为 formToken 的摘要）。
func (e *Engine) PublicSubmit(ctx context.Context, app, form string, raw json.RawMessage, ip string) (map[string]any, error) {
	var in PublicSubmitInput
	if err := json.Unmarshal(raw, &in); err != nil {
		return nil, publicErr(contract.CodeInvalidInput, "请求内容格式不正确")
	}
	defs, pf, err := e.publicForm(ctx, app, form)
	if err != nil {
		return nil, err
	}
	now := e.d.Now()
	l := logEntry{kind: logKindPublicForm, id: pf.ID, name: pf.Name, ip: ip, started: now}
	reject := func(ce *contract.Error) (map[string]any, error) {
		if e.ext.gate("pf:"+app+"/"+pf.Name, now) {
			l.status, l.outcome, l.err = ce.Code.HTTPStatus(), outcomeRejected, errText(ce)
			e.writeLog(ctx, app, l)
		}
		return nil, ce
	}
	if !pf.open(now, defs.Loc) {
		return nil, publicErr(contract.CodeForbidden, "该表单已停止收集")
	}
	c, err := e.formToken(app, form, in.FormToken)
	if err != nil {
		return nil, err
	}
	spam := publicErr(contract.CodeValidationFailed, "提交未通过安全校验，请刷新页面后重试")
	if pf.Honeypot && in.Honeypot != "" {
		return reject(spam)
	}
	if now.Sub(time.Unix(c.Issued, 0)) < time.Duration(pf.MinSeconds)*time.Second {
		return reject(publicErr(contract.CodeValidationFailed, "填写得太快了，请检查后再提交"))
	}
	if !checkPoW(c.Challenge, in.Nonce, c.Bits) {
		return reject(spam)
	}
	limited := func(msg string) (map[string]any, error) {
		ce := publicErr(contract.CodeRateLimited, msg)
		ce.Retryable = true
		return reject(ce)
	}
	if !e.ext.hit("pf-ip:"+app+"/"+pf.Name+":"+ip, pf.PerIPPerHour, now) {
		return limited("提交太频繁了，请稍后再试")
	}
	var today int
	err = appTx(ctx, e.d.DB, app, true, func(ctx context.Context, tx pgx.Tx, n store.AppNames) error {
		return tx.QueryRow(ctx, isql("inbound_log_count_since", n), logKindPublicForm, pf.ID, dayStart(now, defs.Loc)).Scan(&today)
	})
	if err != nil {
		return nil, err
	}
	if today >= pf.PerDay {
		return limited("今天的提交数量已达上限，请明天再试")
	}
	values := map[string]any{}
	for _, f := range pf.Fields {
		if v, ok := in.Values[f]; ok && v != nil {
			values[f] = v
		}
	}
	email := ""
	if pf.IdentityMode == "email" {
		email, _ = values[pf.EmailField].(string)
		if err := e.checkCode(app, pf, in.CodeToken, in.Code, email); err != nil {
			return nil, err
		}
		email = strings.ToLower(strings.TrimSpace(email))
		values[pf.EmailField] = email
	}
	if err := e.resolveFileRefs(app, pf, in.FormToken, values); err != nil {
		return nil, err
	}
	fail := func(err error) (map[string]any, error) {
		l.status, l.outcome, l.err = statusOf(err), outcomeFailed, errText(err)
		e.writeLog(ctx, app, l)
		return nil, err
	}
	request := map[string]any{"remoteIp": ip, "values": values}
	if email != "" {
		request["email"] = email
	}
	for _, k := range sortedProgramKeys(pf.defaults) {
		v, err := e.evalCEL(ctx, pf.defaults[k], "defaults."+k, request, nil)
		if err != nil {
			return fail(err)
		}
		values[k] = v
	}
	p, err := e.runAsPrincipal(ctx, app, pf.RunAs, "publicform:"+pf.ID)
	if err != nil {
		return fail(err)
	}
	res, err := e.invokeForFlow(ctx, p, app+"."+pf.Object+".create", values, digest("publicform:"+in.FormToken))
	if err != nil {
		return fail(err)
	}
	rec, _ := res.(map[string]any)
	out := map[string]any{}
	if id, err := uuid.Parse(fmt.Sprint(rec["id"])); err == nil {
		l.recordID = &id
		out["recordId"] = id.String()
	}
	msg := pf.Success
	if msg == "" {
		msg = "提交成功，感谢你的填写。"
	}
	if templateRef.MatchString(msg) && l.recordID != nil {
		// 写入能力只返回 id 与 row_version：提示中引用的字段（编号、状态等）以 runAs 身份读回新记录后填入（ADR-089）
		args, _ := json.Marshal(map[string]any{"id": l.recordID.String()})
		if got, err := e.d.Invoker.Invoke(ctx, p, app+"."+pf.Object+".get", args); err == nil {
			if m, ok := normalizeJSON(got.Value).(map[string]any); ok {
				rec = m
			}
		} else {
			e.d.Logger.WarnContext(ctx, "公开表单读取新记录失败，成功提示中的字段留空", "app", app, "form", pf.Name, "err", err)
		}
	}
	out["message"] = fillTemplate(msg, rec, pf.fieldInfo)
	if len(pf.StatusFields) > 0 && l.recordID != nil {
		tok := signToken(e.d.Signer, purposePublicStatus, statusClaims{App: app, Form: pf.Name, Record: l.recordID.String(),
			Expires: now.Add(time.Duration(pf.StatusDays) * 24 * time.Hour).Unix()})
		out["statusToken"] = tok
		if e.d.PublicURL != "" {
			url := strings.TrimRight(e.d.PublicURL, "/") + "/p/s/" + tok
			out["statusUrl"] = url
			if email != "" && e.d.Mailer != nil {
				body := fmt.Sprintf("你好：\n\n你在「%s」提交的内容已收到。\n%s\n\n查看处理进度：%s\n", pf.Title, out["message"], url)
				if err := e.d.Mailer.Send(context.WithoutCancel(ctx), []string{email}, pf.brand.Title+"：已收到你的提交", body); err != nil {
					e.d.Logger.Warn("发送进度链接失败", "app", app, "form", form, "err", err)
				}
			}
		}
	}
	l.status, l.outcome = http.StatusOK, outcomeAccepted
	e.writeLog(ctx, app, l)
	return out, nil
}

// resolveFileRefs 把文件字段中的 ref 换回文件 ID：ref 必须由本表单、本 formToken、同一字段的上传签发。
func (e *Engine) resolveFileRefs(app string, pf *PublicFormDef, formToken string, values map[string]any) error {
	key := digest(formToken)
	resolve := func(field string, v any) (string, bool) {
		s, _ := v.(string)
		var c fileClaims
		if !verifyToken(e.d.Signer, purposePublicFile, s, &c) || c.App != app || c.Form != pf.Name || c.Field != field || c.Key != key {
			return "", false
		}
		return c.File, true
	}
	for _, f := range pf.Fields {
		v, ok := values[f]
		if !ok {
			continue
		}
		bad := &contract.Error{Code: contract.CodeValidationFailed, Message: "附件无效，请重新上传",
			FieldErrors: []contract.FieldError{{Field: f, Reason: "invalid_file", Message: "附件无效，请重新上传"}}}
		switch pf.fieldInfo[f].Logical {
		case "file":
			id, ok := resolve(f, v)
			if !ok {
				return bad
			}
			values[f] = id
		case "multifile":
			list, ok := v.([]any)
			if !ok {
				return bad
			}
			ids := make([]any, 0, len(list))
			for _, it := range list {
				id, ok := resolve(f, it)
				if !ok {
					return bad
				}
				ids = append(ids, id)
			}
			values[f] = ids
		}
	}
	return nil
}

func sortedProgramKeys[T any](m map[string]T) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// PublicStatus 凭进度链接返回记录的 status.fields（以 runAs 身份 get，枚举显示为标题）。
func (e *Engine) PublicStatus(ctx context.Context, tok, _ string) (map[string]any, error) {
	var c statusClaims
	notFound := publicErr(contract.CodeNotFound, "链接无效或已过期")
	if e.d.Signer == nil || !verifyToken(e.d.Signer, purposePublicStatus, tok, &c) || e.d.Now().Unix() > c.Expires {
		return nil, notFound
	}
	_, pf, err := e.publicForm(ctx, c.App, c.Form)
	if err != nil {
		return nil, notFound
	}
	if len(pf.StatusFields) == 0 {
		return nil, notFound
	}
	p, err := e.runAsPrincipal(ctx, c.App, pf.RunAs, "publicform:"+pf.ID)
	if err != nil {
		return nil, err
	}
	args, _ := json.Marshal(map[string]any{"id": c.Record})
	res, err := e.d.Invoker.Invoke(ctx, p, c.App+"."+pf.Object+".get", args)
	if err != nil {
		var ce *contract.Error
		if errors.As(err, &ce) && ce.Code == contract.CodeNotFound {
			return nil, publicErr(contract.CodeNotFound, "记录不存在或已被删除")
		}
		return nil, err
	}
	rec, _ := normalizeJSON(res.Value).(map[string]any)
	fields := []map[string]any{}
	for _, f := range pf.StatusFields {
		info := pf.fieldInfo[f]
		title := info.Title
		switch {
		case f == "created_at" && title == "":
			title = "提交时间"
		case f == "updated_at" && title == "":
			title = "更新时间"
		case title == "":
			title = f
		}
		fields = append(fields, map[string]any{"name": f, "title": title, "type": info.Logical, "value": rec[f], "display": displayValue(rec[f], info)})
	}
	return map[string]any{"title": pf.Title, "brand": pf.brand, "submittedAt": rec["created_at"], "updatedAt": rec["updated_at"], "fields": fields}, nil
}
