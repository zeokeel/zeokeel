package dsl

import (
	"fmt"
	"net/netip"
	"regexp"
	"slices"
	"strings"

	"github.com/zeokeel/zeokeel/internal/schema/naming"
)

// 入站接口与公开表单的校验（第 5.16 节第 5、6 步；第 5.20、5.21 节，ADR-081、086）。

// runAsRe 是服务账号用户名（与登录名规则相同，第 9.2 节）。
var runAsRe = regexp.MustCompile(`^[a-z0-9][a-z0-9._@-]{0,63}$`)

// successRefRe 匹配成功提示中的 {字段名}。
var successRefRe = regexp.MustCompile(`\{([a-z][a-z0-9_]*)\}`)

// InboundVars / InboundResponseVars 是入站表达式的变量；PublicFormVars 是公开表单 defaults 的变量。
var (
	InboundVars         = []string{"request", "user", "now"}
	InboundResponseVars = []string{"request", "result", "user", "now"}
)

func (v *validator) checkRunAs(d *Document, s string) {
	if s != "" && s != "system" && !runAsRe.MatchString(s) {
		v.errorf(CodeSemantic, d, "/spec/runAs", "runAs 应为 system 或服务账号的用户名，%q 不合法", s)
	}
}

// checkIntegration 是第 5 步中 Inbound 与 PublicForm 的引用与语义检查。
func (v *validator) checkIntegration() {
	for _, in := range v.app.Inbounds {
		v.checkInbound(in)
	}
	for _, pf := range v.app.PublicForms {
		v.checkPublicForm(pf)
	}
}

func (v *validator) checkInbound(in *Inbound) {
	d := v.doc(in)
	s := in.Spec
	a := s.Auth
	if err := naming.CheckAPIName(a.SecretRef); err != nil {
		v.errorf(CodeSemantic, d, "/spec/auth/secretRef", "密钥名：%v", err)
	}
	switch a.Type {
	case "hmac":
		if a.Header == "" {
			v.errorf(CodeSemantic, d, "/spec/auth/header", "hmac 鉴权必须给出签名头 header")
		}
		if a.Query != "" {
			v.errorf(CodeSemantic, d, "/spec/auth/query", "query 只用于 token 鉴权")
		}
		if a.Payload == "timestamp_body" && a.TimestampHeader == "" {
			v.errorf(CodeSemantic, d, "/spec/auth/timestampHeader", "payload 为 timestamp_body 时必须给出 timestampHeader")
		}
	case "token":
		if a.Header != "" && a.Query != "" {
			v.errorf(CodeSemantic, d, "/spec/auth", "令牌位置 header 与 query 二选一")
		}
		for _, k := range []struct{ ptr, val string }{{"algorithm", a.Algorithm}, {"encoding", a.Encoding}, {"payload", a.Payload}, {"timestampHeader", a.TimestampHeader}} {
			if k.val != "" {
				v.errorf(CodeSemantic, d, "/spec/auth/"+k.ptr, "%s 只用于 hmac 鉴权", k.ptr)
			}
		}
	}
	for i, ip := range s.IPAllowlist {
		if _, err := netip.ParsePrefix(ip); err != nil {
			if _, err := netip.ParseAddr(ip); err != nil {
				v.errorf(CodeSemantic, d, fmt.Sprintf("/spec/ipAllowlist/%d", i), "来源地址 %q 应为 CIDR 或 IP 地址", ip)
			}
		}
	}
	v.checkRunAs(d, s.RunAs)
	if (s.Call == nil) == (s.Emit == nil) {
		v.errorf(CodeSemantic, d, "/spec", "call 与 emit 必须恰好给出一个")
	}
	if s.Emit != nil && s.Response != nil {
		v.errorf(CodeSemantic, d, "/spec/response", "emit 模式没有能力结果，不能设置 response（固定返回 202 与事件 ID）")
	}
	if c := s.Call; c != nil {
		v.checkOwnCapability(d, "/spec/call/capability", c.Capability)
	}
}

// checkOwnCapability：入站接口只能调用本应用、通过 MCP 暴露的能力（与流程的 call: zeokeel 规则相同，第 11.4.2 节）。
func (v *validator) checkOwnCapability(d *Document, ptr, id string) {
	if v.app.Key == "" {
		return
	}
	if !strings.HasPrefix(id, v.app.Key+".") {
		v.refErr(d, ptr, "入站接口只能调用本应用（%s.*）的能力，不能调用 %s", v.app.Key, id)
		return
	}
	for _, t := range v.app.Tools() {
		if t.Capability == id {
			if t.Tier == TierHidden {
				v.refErr(d, ptr, "入站接口只能调用通过 MCP 暴露的能力，%s 的层级为 hidden", id)
			}
			return
		}
	}
	v.refErr(d, ptr, "入站接口调用的能力 %s 不存在", id)
}

// publicFieldAllowed 报告字段能否出现在公开表单的 fields 中：类型在白名单内，且不是只读、公式、汇总、带值或系统列。
func publicFieldAllowed(f *Schema) (bool, string) {
	lt := logicalOf(f)
	if !slices.Contains(PublicFormFieldTypes, lt) {
		return false, fmt.Sprintf("类型 %s 不能由外部人员填写", lt)
	}
	if f.ReadOnly != nil && *f.ReadOnly || f.XFormula != "" || f.XRollup != nil || f.XLookup != nil {
		return false, "只读、公式、汇总或带值字段不能由外部人员填写"
	}
	return true, ""
}

func (v *validator) checkPublicForm(pf *PublicForm) {
	d := v.doc(pf)
	s := pf.Spec
	o := v.app.Object(s.Object)
	if o == nil {
		v.refErr(d, "/spec/object", "对象 %q 不存在", s.Object)
		return
	}
	if v.app.IsExternal(o) {
		v.errorf(CodeSemantic, d, "/spec/object", "外部对象 %s 是只读的，不能用于公开表单", s.Object)
	}
	seen := map[string]bool{}
	for i, name := range s.Fields {
		ptr := fmt.Sprintf("/spec/fields/%d", i)
		if seen[name] {
			v.errorf(CodeSemantic, d, ptr, "字段 %s 重复", name)
			continue
		}
		seen[name] = true
		if slices.Contains(naming.SystemColumns, name) {
			v.errorf(CodeSemantic, d, ptr, "系统字段 %s 不能由外部人员填写", name)
			continue
		}
		f := o.Field(name)
		if f == nil {
			v.refErr(d, ptr, "对象 %s 没有字段 %s", s.Object, name)
			continue
		}
		if ok, why := publicFieldAllowed(f); !ok {
			v.errorf(CodeSemantic, d, ptr, "字段 %s 不能出现在公开表单中：%s", name, why)
		}
	}
	for _, name := range sortedKeys(anyMap(s.Defaults)) {
		ptr := "/spec/defaults/" + escapePtr(name)
		if o.Field(name) == nil {
			v.refErr(d, ptr, "对象 %s 没有字段 %s", s.Object, name)
		}
	}
	if id := s.Identity; id != nil && id.Mode == "email" {
		f := o.Field(id.EmailField)
		if id.EmailField == "" || f == nil || logicalOf(f) != TypeEmail || !seen[id.EmailField] {
			v.errorf(CodeSemantic, d, "/spec/identity/emailField", "邮箱验证需要 emailField：fields 中一个 email 类型的字段")
		}
	}
	if s.Form != "" {
		var form *Form
		for _, f := range v.app.Forms {
			if f.Metadata.Name == s.Form {
				form = f
			}
		}
		switch {
		case form == nil:
			v.refErr(d, "/spec/form", "表单 %q 不存在", s.Form)
		case form.Spec.Object != s.Object || (len(form.Spec.Purpose) > 0 && !slices.Contains(form.Spec.Purpose, "create")):
			v.errorf(CodeSemantic, d, "/spec/form", "表单 %s 必须属于对象 %s 且用于新建（purpose 含 create）", s.Form, s.Object)
		}
	}
	v.checkRunAs(d, s.RunAs)
	if st := s.Status; st != nil {
		for i, name := range st.Fields {
			if o.Field(name) == nil && !slices.Contains(naming.SystemColumns, name) {
				v.refErr(d, fmt.Sprintf("/spec/status/fields/%d", i), "对象 %s 没有字段 %s", s.Object, name)
			}
		}
	}
	for _, m := range successRefRe.FindAllStringSubmatch(s.Success, -1) {
		if o.Field(m[1]) == nil && !slices.Contains(naming.SystemColumns, m[1]) {
			v.refErr(d, "/spec/success", "成功提示引用的字段 %s 不存在", m[1])
		}
	}
	// 必填字段没有填写来源时，提交一定失败：给出警告（字段的 default 或自动编号可以补齐）。
	for _, name := range o.Spec.Schema.Required {
		f := o.Field(name)
		if seen[name] || s.Defaults[name] != "" || f == nil || f.Default != nil || logicalOf(f) == TypeAutonumber || f.XFormula != "" {
			continue
		}
		v.warnf(CodeSemantic, d, "/spec/fields", "必填字段 %s 既不在 fields 中也没有 defaults，提交会失败", name)
	}
}

// checkIntegrationExprs 是第 6 步：入站与公开表单中的 CEL。
func (v *validator) checkIntegrationExprs(check func(*Document, string, ExprRequest) (ExprInfo, bool)) {
	for _, in := range v.app.Inbounds {
		d := v.doc(in)
		s := in.Spec
		if s.When != "" {
			check(d, "/spec/when", ExprRequest{Expr: s.When, Kind: ExprInbound, Result: "bool", Vars: InboundVars})
		}
		if s.Dedupe != "" {
			check(d, "/spec/dedupe", ExprRequest{Expr: s.Dedupe, Kind: ExprInbound, Result: "string", Vars: InboundVars})
		}
		if s.Call != nil && s.Call.Args != "" {
			check(d, "/spec/call/args", ExprRequest{Expr: s.Call.Args, Kind: ExprInbound, Result: "map", Vars: InboundVars})
		}
		if s.Response != nil && s.Response.Body != "" {
			check(d, "/spec/response/body", ExprRequest{Expr: s.Response.Body, Kind: ExprInbound, Result: "dyn", Vars: InboundResponseVars})
		}
	}
	for _, pf := range v.app.PublicForms {
		d := v.doc(pf)
		for _, name := range sortedKeys(anyMap(pf.Spec.Defaults)) {
			check(d, "/spec/defaults/"+escapePtr(name), ExprRequest{Expr: pf.Spec.Defaults[name], Kind: ExprPublicForm, Result: "dyn", Vars: InboundVars})
		}
	}
}
