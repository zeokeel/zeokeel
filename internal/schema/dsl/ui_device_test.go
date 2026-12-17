package dsl

import (
	"strings"
	"testing"
)

// 设备控件 scan / location / camera 与逻辑类型的组合、location.maxAccuracy、watermark（第 5.5.3 节，ADR-098）。
func TestUIDeviceWidgets(t *testing.T) {
	ok := []string{
		`{type: string, title: x, x-zeokeel-ui: {widget: scan}}`,
		`{type: object, title: x, x-zeokeel-type: json, x-zeokeel-ui: {widget: location, location: {maxAccuracy: 100}}}`,
		`{type: string, format: uuid, title: x, x-zeokeel-type: file, x-zeokeel-ui: {widget: camera, watermark: [time, user, location]}}`,
		`{type: string, title: x, x-zeokeel-ui: {widget: input}}`,
	}
	for _, def := range ok {
		r := validate(t, withField(def), Options{})
		for _, dg := range r.Diagnostics {
			if dg.Severity == SeverityError && len(dg.Path) >= len(wonPath) && dg.Path[:len(wonPath)] == wonPath && !strings.Contains(dg.Message, "尚未支持") {
				t.Errorf("%s: 意外错误 %+v", def, dg)
			}
		}
	}
	bad := []struct{ def, path, msg string }{
		{`{type: integer, title: x, x-zeokeel-ui: {widget: scan}}`, wonPath + "/x-zeokeel-ui/widget", "scan"},
		{`{type: string, title: x, x-zeokeel-ui: {widget: location}}`, wonPath + "/x-zeokeel-ui/widget", "location"},
		{`{type: string, title: x, x-zeokeel-ui: {widget: camera}}`, wonPath + "/x-zeokeel-ui/widget", "camera"},
		{`{type: object, title: x, x-zeokeel-type: json, x-zeokeel-ui: {widget: location, location: {maxAccuracy: 0}}}`, wonPath + "/x-zeokeel-ui/location/maxAccuracy", "大于 0"},
		{`{type: string, title: x, x-zeokeel-ui: {location: {maxAccuracy: 10}}}`, wonPath + "/x-zeokeel-ui/location", "location"},
		{`{type: string, format: uuid, title: x, x-zeokeel-type: file, x-zeokeel-ui: {widget: camera, watermark: [weather]}}`, wonPath + "/x-zeokeel-ui/watermark/0", "weather"},
		{`{type: string, title: x, x-zeokeel-ui: {watermark: [time]}}`, wonPath + "/x-zeokeel-ui/watermark", "camera"},
	}
	for _, c := range bad {
		r := validate(t, withField(c.def), Options{})
		expectDiag(t, r, 3, CodeFieldType, c.path, c.msg)
	}
}
