package contract

// Env 是应用能力的目标环境（规格第 3.9 节、第 6.20 节）。零值为正式版，向后兼容。
type Env string

const (
	// EnvProd 是正式版（零值）。
	EnvProd Env = ""
	// EnvTest 是测试版（运行当前草稿的隔离副本）。
	EnvTest Env = "test"
)

// IsTest 报告是否为测试环境。
func (e Env) IsTest() bool { return e == EnvTest }

// String 返回数据库列（platform.job.env 等）中的取值：prod | test。
func (e Env) String() string {
	if e == EnvTest {
		return "test"
	}
	return "prod"
}

// ParseEnv 解析环境取值："" 与 "prod" 为正式版，"test" 为测试版；其他值 ok = false。
func ParseEnv(s string) (Env, bool) {
	switch s {
	case "", "prod":
		return EnvProd, true
	case "test":
		return EnvTest, true
	}
	return "", false
}
