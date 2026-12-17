package platform

import (
	"encoding/json"
	"testing"
)

// 企业应用卡片上的用途开关（ADR-422）：登录 / 通讯录 / 通知三项独立开关，身份源 enabled = 任一项开启。
func TestApplyIMUse(t *testing.T) {
	yes, no := true, false
	type st struct {
		enabled          bool
		qr, inApp        *bool
		messaging        bool
		syncOn, syncKept bool
	}
	run := func(in st, use string, on bool) (st, error) {
		cfg := IMConfig{ClientID: "c", QRLogin: in.qr, InAppLogin: in.inApp, Messaging: in.messaging}
		var sync *OrgSyncConfig
		if in.syncKept {
			sync = &OrgSyncConfig{Provider: SyncProviderFeishu, Enabled: in.syncOn, RootDepartment: "r1"}
		}
		enabled, sync, err := applyIMUse(IdPKindFeishu, in.enabled, &cfg, sync, use, on)
		out := st{enabled: enabled, qr: cfg.QRLogin, inApp: cfg.InAppLogin, messaging: cfg.Messaging}
		if sync != nil {
			out.syncKept, out.syncOn = true, sync.Enabled
			if sync.RootDepartment != "" && sync.RootDepartment != "r1" {
				t.Fatalf("同步其他设置应保留: %+v", sync)
			}
		}
		return out, err
	}

	// 未启用的身份源：已有的扫码、同步、通知设置都视为关闭；只开通讯录时不顺带开启登录与通知
	got, err := run(st{enabled: false, qr: &yes, inApp: &yes, messaging: true, syncKept: true, syncOn: true}, "directory", true)
	if err != nil || !got.enabled || *got.qr || *got.inApp || got.messaging || !got.syncOn {
		t.Fatalf("只开通讯录: %+v %v", got, err)
	}
	// 从未启用到开启登录：扫码与客户端内免登都打开
	got, err = run(st{enabled: false, qr: &no, inApp: &no}, "login", true)
	if err != nil || !got.enabled || !*got.qr || !*got.inApp || got.syncKept {
		t.Fatalf("开启登录: %+v %v", got, err)
	}
	// 已启用、只开了客户端内免登：开启登录 = 打开扫码，免登保持
	got, _ = run(st{enabled: true, qr: &no, inApp: &yes}, "login", true)
	if !*got.qr || !*got.inApp {
		t.Fatalf("开启扫码: %+v", got)
	}
	// 关闭登录但通讯录仍开：身份源保持启用，扫码与免登都关闭
	got, _ = run(st{enabled: true, qr: &yes, inApp: &yes, syncKept: true, syncOn: true}, "login", false)
	if !got.enabled || *got.qr || *got.inApp || !got.syncOn {
		t.Fatalf("关闭登录、保留通讯录: %+v", got)
	}
	// 三项都关：身份源停用
	got, _ = run(st{enabled: true, qr: &no, inApp: &no, syncKept: true, syncOn: true}, "directory", false)
	if got.enabled || got.syncOn || !got.syncKept {
		t.Fatalf("全部关闭应停用（同步设置保留但关闭）: %+v", got)
	}
	// 开启通知
	got, _ = run(st{enabled: true, qr: &yes, inApp: &yes}, "notify", true)
	if !got.enabled || !got.messaging || !*got.qr {
		t.Fatalf("开启通知: %+v", got)
	}
	// 开启通讯录：没有同步设置时按类型新建（提供方同名、默认时间）
	got, _ = run(st{enabled: true, qr: &yes, inApp: &yes}, "directory", true)
	if !got.syncOn {
		t.Fatalf("新建同步设置: %+v", got)
	}
	if _, err := run(st{enabled: true}, "connector", true); err == nil {
		t.Fatal("连接器、机器人不是身份源上的开关，应报错")
	}
}

func TestIMUsesOf(t *testing.T) {
	no := false
	cfg := IMConfig{ClientID: "c", Messaging: true}
	sync := json.RawMessage(`{"provider":"feishu","enabled":true}`)
	if u := imUsesOf(false, cfg, sync); u.Login || u.Directory || u.Notify {
		t.Fatalf("未启用时三项都为关: %+v", u)
	}
	if u := imUsesOf(true, cfg, sync); !u.Login || !u.Directory || !u.Notify {
		t.Fatalf("启用时按设置: %+v", u)
	}
	cfg.QRLogin, cfg.InAppLogin = &no, &no
	if u := imUsesOf(true, cfg, nil); u.Login || u.Directory {
		t.Fatalf("扫码与免登都关 = 不用于登录: %+v", u)
	}
}

// 登录方式兜底（ADR-423）：关闭后至少还要剩一种可用的登录方式。
func TestLoginRemains(t *testing.T) {
	no := false
	imOff, _ := json.Marshal(IMConfig{ClientID: "c", QRLogin: &no, InAppLogin: &no})
	imOn, _ := json.Marshal(IMConfig{ClientID: "c"})
	cases := []struct {
		name   string
		others []loginIdP
		local  bool
		want   bool
	}{
		{"有本地密码账号", nil, true, true},
		{"什么都没有", nil, false, false},
		{"还有 OIDC", []loginIdP{{Kind: IdPKindOIDC}}, false, true},
		{"还有 LDAP", []loginIdP{{Kind: IdPKindLDAP}}, false, true},
		{"还有开了扫码的飞书", []loginIdP{{Kind: IdPKindFeishu, Config: imOn}}, false, true},
		{"只剩不用于登录的钉钉", []loginIdP{{Kind: IdPKindDingTalk, Config: imOff}}, false, false},
	}
	for _, c := range cases {
		if got := loginRemains(c.others, c.local); got != c.want {
			t.Errorf("%s: got %v want %v", c.name, got, c.want)
		}
	}
}
