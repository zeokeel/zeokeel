package contract

import "testing"

func TestEnvZeroValueIsProd(t *testing.T) {
	var p Principal
	if p.Env != EnvProd || p.Env.IsTest() {
		t.Fatalf("零值应为正式版，得到 %q", p.Env)
	}
	if EnvProd != "" || EnvTest != "test" {
		t.Fatalf("Env 常量不符合第 3.9 节：%q %q", EnvProd, EnvTest)
	}
	p.Env, p.ActAs = EnvTest, "rol_sales"
	if !p.Env.IsTest() {
		t.Fatal("EnvTest.IsTest 应为 true")
	}
}

func TestParseEnv(t *testing.T) {
	cases := map[string]struct {
		want Env
		ok   bool
	}{"": {EnvProd, true}, "prod": {EnvProd, true}, "test": {EnvTest, true}, "TEST": {"", false}, "dev": {"", false}}
	for in, c := range cases {
		got, ok := ParseEnv(in)
		if got != c.want || ok != c.ok {
			t.Errorf("ParseEnv(%q) = %q,%v，期望 %q,%v", in, got, ok, c.want, c.ok)
		}
	}
	if EnvProd.String() != "prod" || EnvTest.String() != "test" {
		t.Fatal("String 应返回数据库列取值 prod / test")
	}
}
