package dsl

import (
	"regexp"
	"slices"
	"strconv"
)

// 移动端设备控件（第 5.5.3 节 x-zeokeel-ui，ADR-098）：scan（扫码）、location（定位）、camera（拍照）。

// UILocation 是 x-zeokeel-ui.location：定位控件的参数。
type UILocation struct {
	MaxAccuracy *float64 `json:"maxAccuracy,omitempty" jsonschema_description:"可接受的最大定位误差（米），超出时提示重新定位"`
}

// 设备控件适用的逻辑类型。
// bounded: 只读常量表，初始化后不再写入。
var deviceWidgetTypes = map[string][]LogicalType{
	"scan":     {TypeText, TypeRef},
	"location": {TypeJSON},
	"camera":   {TypeFile, TypeMultifile},
}

// WatermarkItems 是 x-zeokeel-ui.watermark 的可选项。
var WatermarkItems = []string{"time", "user", "location"}

// currencyCode 是 ISO 4217 字母代码的形状。
var currencyCode = regexp.MustCompile(`^[A-Z]{3}$`)

// checkDeviceWidget 检查设备控件与逻辑类型的组合及其参数，以及金额字段的币种 currency（ADR-128）。
func (v *validator) checkDeviceWidget(d *Document, fp string, s *Schema, lt LogicalType) {
	ui := s.XUI
	if ui == nil {
		return
	}
	up := fp + "/x-zeokeel-ui"
	if ui.Currency != "" {
		if lt != TypeMoney {
			v.errorf(CodeFieldType, d, up+"/currency", "x-zeokeel-ui.currency 只适用于 money 字段")
		} else if !currencyCode.MatchString(ui.Currency) {
			v.errorf(CodeFieldType, d, up+"/currency", "币种 %q 不是 ISO 4217 三位大写代码（如 CNY、USD）", ui.Currency)
		}
	}
	if types, ok := deviceWidgetTypes[ui.Widget]; ok && !slices.Contains(types, lt) {
		v.errorf(CodeFieldType, d, up+"/widget", "控件 %s 不适用于逻辑类型 %s", ui.Widget, lt)
	}
	if ui.Location != nil {
		if ui.Widget != "location" {
			v.errorf(CodeFieldType, d, up+"/location", "x-zeokeel-ui.location 只适用于 widget: location")
		} else if m := ui.Location.MaxAccuracy; m != nil && *m <= 0 {
			v.errorf(CodeFieldType, d, up+"/location/maxAccuracy", "maxAccuracy 必须大于 0（米）")
		}
	}
	if len(ui.Watermark) > 0 {
		if ui.Widget != "camera" {
			v.errorf(CodeFieldType, d, up+"/watermark", "x-zeokeel-ui.watermark 只适用于 widget: camera")
		}
		for i, w := range ui.Watermark {
			if !slices.Contains(WatermarkItems, w) {
				v.errorf(CodeFieldType, d, up+"/watermark/"+strconv.Itoa(i), "未知的水印项 %q（可选 time、user、location）", w)
			}
		}
	}
}
