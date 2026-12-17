package platform

import (
	"context"
	"slices"
	"testing"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 附件 MIME 白名单（第 13.1.3 节、第 15.1.2 节）：配置文件给默认值，platform.setting 的 files.mime_allowlist 覆盖。
func TestFileMIMEAllowlist(t *testing.T) {
	e := newTestEnv(t)
	e.isolateSettings(t, SettingFileMIMEAllowlist)
	ctx := context.Background()
	// 未设置时返回 nil（调用方用配置文件的默认值）
	if l, err := e.svc.FileMIMEAllowlist(ctx); err != nil || l != nil {
		t.Fatalf("未设置: %v %v", l, err)
	}
	for _, v := range []any{
		"image/png",
		[]any{1},
		[]any{"png"},
		[]any{"image/png", ""},
		[]any{"*/*"},
		[]any{"image/png; charset=x"},
	} {
		_, err := e.invoke(t, e.admin, "platform.settings.update", map[string]any{"key": SettingFileMIMEAllowlist, "value": v})
		wantCode(t, err, contract.CodeValidationFailed)
	}
	e.mustInvoke(t, e.admin, "platform.settings.update", map[string]any{"key": SettingFileMIMEAllowlist,
		"value": []string{"image/*", "application/pdf", "application/vnd.ms-excel"}})
	l, err := e.svc.FileMIMEAllowlist(ctx)
	if err != nil || !slices.Equal(l, []string{"image/*", "application/pdf", "application/vnd.ms-excel"}) {
		t.Fatalf("FileMIMEAllowlist = %v %v", l, err)
	}
	// 空数组表示不允许任何未声明 accept 的上传（与未设置不同）
	e.mustInvoke(t, e.admin, "platform.settings.update", map[string]any{"key": SettingFileMIMEAllowlist, "value": []string{}})
	if l, err := e.svc.FileMIMEAllowlist(ctx); err != nil || l == nil || len(l) != 0 {
		t.Fatalf("空数组: %#v %v", l, err)
	}
}
