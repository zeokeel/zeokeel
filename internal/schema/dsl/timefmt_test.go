package dsl

import "testing"

// 平台 time 格式为 HH:MM:SS（第 5.5.2 节），不带时区与小数秒。
func TestTimeFormatDefault(t *testing.T) {
	r := validate(t, withField(`{type: string, format: time, title: x, default: "09:30:00"}`), Options{Features: FeaturesAll})
	for _, d := range r.Diagnostics {
		if d.Path == wonPath+"/default" {
			t.Fatalf("09:30:00 应合法：%s", d.Message)
		}
	}
	r = validate(t, withField(`{type: string, format: time, title: x, default: "09:30:00Z"}`), Options{Features: FeaturesAll})
	expectDiag(t, r, 3, CodeEmbedded, wonPath+"/default", "默认值")
}
