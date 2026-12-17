package httpapi

import (
	"net/http"

	"github.com/zeokeel/zeokeel/internal/contract"

	"github.com/zeokeel/zeokeel/internal/brand"
)

// 测试环境请求头（v2，第 10.11 节、第 6.20.3 节）。
var (
	// HeaderEnv 选择应用能力的环境：只接受 "test"。
	HeaderEnv = brand.Header("Env")
	// HeaderActAs 是测试环境中应用管理员 "以角色视角试用" 的角色名。
	HeaderActAs = brand.Header("Act-As")
)

// applyEnvHeaders 按请求头设置 Principal.Env / ActAs。Act-As 的条件（测试环境、应用管理员）由 registry 第 ② 步检查。
func applyEnvHeaders(r *http.Request, p *contract.Principal) *contract.Error {
	// 用 Values 读取（HTTP 头名大小写不敏感；Go 会把 ZeoKeel-Env 规范化为 Zeokeel-Env）。
	if v := r.Header.Values(HeaderEnv); len(v) > 0 {
		if len(v) != 1 || v[0] != string(contract.EnvTest) {
			return contract.Errorf(contract.CodeInvalidInput, "请求头 %s 只接受 test", HeaderEnv)
		}
		p.Env = contract.EnvTest
	}
	p.ActAs = r.Header.Get(HeaderActAs)
	return nil
}

// envOfQuery 解析 /api/capabilities 的 env 参数（"" / prod / test）；请求头已选择测试环境时以测试环境为准。
func envOfQuery(r *http.Request, p *contract.Principal) (contract.Env, *contract.Error) {
	q := r.URL.Query().Get("env")
	e, ok := contract.ParseEnv(q)
	if !ok {
		return "", contract.Errorf(contract.CodeInvalidInput, "参数 env 只接受 prod 或 test")
	}
	if p.Env.IsTest() {
		return contract.EnvTest, nil
	}
	return e, nil
}
