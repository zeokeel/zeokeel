package dsl

import "testing"

// 第 6.3 节：$me、$today 等运行时默认值不生成 DB DEFAULT，由写入管道第 7 步填充；校验时不按字段 Schema 校验其格式。
func TestRuntimeDefaults(t *testing.T) {
	ok := []string{
		`{type: string, format: uuid, title: x, x-zeokeel-type: user, default: $me}`,
		`{type: string, format: uuid, title: x, x-zeokeel-type: department, default: $my_department}`,
		`{type: string, format: date, title: x, default: $today}`,
		`{type: string, format: date-time, title: x, default: $now}`,
	}
	for _, def := range ok {
		r := validate(t, withField(def), Options{})
		for _, d := range r.Diagnostics {
			if d.Path == wonPath+"/default" {
				t.Errorf("%s 不应报错：%s", def, d.Message)
			}
		}
	}
	bad := []struct{ def, msg string }{
		{`{type: string, format: date, title: x, default: $me}`, "$me"},
		{`{type: string, format: uuid, title: x, x-zeokeel-type: user, default: $today}`, "$today"},
		{`{type: string, format: uuid, title: x, x-zeokeel-type: user, default: $nobody}`, "$nobody"},
	}
	for _, c := range bad {
		r := validate(t, withField(c.def), Options{})
		expectDiag(t, r, 3, CodeEmbedded, wonPath+"/default", c.msg)
	}
	if !IsRuntimeDefault("$me") || IsRuntimeDefault("me") || IsRuntimeDefault(3) {
		t.Fatal("IsRuntimeDefault")
	}
}
