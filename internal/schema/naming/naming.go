// Package naming 提供稳定 ID、api_name、保留名与物理名（表名、列名、派生对象名）的纯函数
// （规格第 00 章 "全局命名约定" 与 "保留名"、第 6.3–6.5 节）。迁移引擎与 DSL 校验共用。
package naming

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/oklog/ulid/v2"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/store"
)

// 稳定 ID 前缀（第 00 章 "稳定 ID 前缀"）。
const (
	PrefixApp        = "app_"
	PrefixObject     = "obj_"
	PrefixField      = "fld_"
	PrefixTransition = "trn_"
	PrefixIndex      = "idx_"
	PrefixRole       = "rol_"
	PrefixWorkflow   = "flw_"
	PrefixApproval   = "apv_"
	PrefixAction     = "act_"
	PrefixScript     = "scr_"
	PrefixForm       = "frm_"
	PrefixView       = "viw_"
	PrefixNavigation = "nav_"
	PrefixPrompt     = "prm_"
	PrefixConnector  = "con_"
	PrefixMigration  = "mig_"
	PrefixPosting    = "pst_"
	PrefixConversion = "cnv_"
	// 集成与输出（ADR-081、086、087）。
	PrefixInbound       = "inb_"
	PrefixPublicForm    = "pbf_"
	PrefixPrintTemplate = "prt_"
)

// AllPrefixes 是全部稳定 ID 前缀。
var AllPrefixes = []string{
	PrefixApp, PrefixObject, PrefixField, PrefixTransition, PrefixIndex, PrefixRole,
	PrefixWorkflow, PrefixApproval, PrefixAction, PrefixScript, PrefixForm, PrefixView,
	PrefixNavigation, PrefixPrompt, PrefixConnector, PrefixMigration, PrefixPosting, PrefixConversion,
	PrefixInbound, PrefixPublicForm, PrefixPrintTemplate,
}

// AdminRoleID 是每个应用内置管理员角色的保留常量 ID，不得被 DSL 使用或生成。
const AdminRoleID = "rol_admin"

// MaxIdentifierBytes 是 PostgreSQL 标识符的最大字节数。
const MaxIdentifierBytes = 63

// NewID 生成 "前缀 + 26 位 ULID" 形式的稳定 ID。
func NewID(prefix string) string {
	return prefix + ulid.Make().String()
}

var ulidRe = regexp.MustCompile(`^[0-7][0-9A-HJKMNP-TV-Z]{25}$`)

// CheckID 检查 id 是否为合法稳定 ID；prefix 非空时还要求前缀一致，为空时接受任一已知前缀。
// 保留常量 rol_admin、rol_developer、rol_biz_admin 不是合法的 DSL 稳定 ID。
func CheckID(id, prefix string) error {
	if id == AdminRoleID || id == DeveloperRoleID || id == BizAdminRoleID {
		return fmt.Errorf("%s 是保留常量 ID，不得在 DSL 中使用", id)
	}
	p, u, ok := splitID(id)
	if !ok {
		return fmt.Errorf("稳定 ID %q 格式非法：应为类型前缀 + 26 位 ULID（大写 Crockford Base32）", id)
	}
	if prefix != "" && p != prefix {
		return fmt.Errorf("稳定 ID %q 的前缀应为 %q", id, prefix)
	}
	if !ulidRe.MatchString(u) {
		return fmt.Errorf("稳定 ID %q 的 ULID 部分非法（应为 26 位大写 Crockford Base32）", id)
	}
	return nil
}

func splitID(id string) (prefix, rest string, ok bool) {
	for _, p := range AllPrefixes {
		if strings.HasPrefix(id, p) {
			return p, id[len(p):], true
		}
	}
	return "", "", false
}

// ShortCode 返回稳定 ID 或迁移 ID 的短码：ULID 部分后 10 位，小写。
func ShortCode(id string) (string, error) {
	if err := CheckID(id, ""); err != nil {
		return "", fmt.Errorf("计算短码: %w", err)
	}
	return strings.ToLower(id[len(id)-10:]), nil
}

var apiNameRe = regexp.MustCompile(`^[a-z][a-z0-9]*(_[a-z0-9]+)*$`)

// CheckAPIName 检查 api_name 规则：^[a-z][a-z0-9]*(_[a-z0-9]+)*$，长度 1–48，不含 "__"。
func CheckAPIName(name string) error {
	if len(name) < 1 || len(name) > 48 {
		return fmt.Errorf("名称 %q 长度应为 1–48", name)
	}
	if !apiNameRe.MatchString(name) {
		return fmt.Errorf("名称 %q 不合法：只能使用小写字母、数字和单个下划线，以字母开头，不能以下划线结尾", name)
	}
	return nil
}

// CheckAppKey 检查应用 key：规则唯一实现在 internal/store（^[a-z][a-z0-9]{1,23}$ 且不是保留名）。
func CheckAppKey(key string) error { return store.ValidateAppKey(key) }

// CheckAPIGroup 检查 API 组名（第 5.2.4 节）：合法 DNS 名，规则唯一实现在 internal/store。
func CheckAPIGroup(g string) error { return store.ValidateAPIGroup(g) }

// ReverseGroup 把组名按 "." 分段后逆序拼接（paas.example.com → com.example.paas）。
func ReverseGroup(g string) string { return contract.ReverseAPIGroup(g) }
