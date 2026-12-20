package platform

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 对外发送闸门的纯函数（第 23.5.4 节，ADR-405～408）：从 argv 取目标与内容、确认卡标题与身份、会话内免确认的键与子集判定。

func sendRule(t *testing.T, yaml string) *ConnectorCommandRule {
	t.Helper()
	rules, err := ParseConnectorCommands([]byte(yaml))
	require.NoError(t, err)
	require.Len(t, rules, 1)
	return &rules[0]
}

func TestConnectorSendSpecAndFlags(t *testing.T) {
	r := sendRule(t, `
- match: [im, +messages-send]
  kind: outbound
  title: 发消息
  target: {flags: [--chat-id, --user-id], resolve: lark_id}
  content: {flags: [--text, --markdown]}
  identity_flag: --as
  confirm_flag: null
`)
	sp := connectorSendSpecOf(r)
	assert.Equal(t, []string{"--chat-id", "--user-id"}, sp.TargetFlags)
	assert.Equal(t, []string{"--text", "--markdown"}, sp.ContentFlags)
	assert.Equal(t, "lark_id", sp.Resolve)
	assert.Equal(t, "--as", sp.IdentityFlag)
	assert.Equal(t, "", sp.ConfirmFlag, "null 视为没有")

	argv := []string{"im", "+messages-send", "--user-id", "ou_1", "--text=各位好", "--as", "user"}
	assert.Equal(t, []string{"ou_1"}, connectorFlagValues(argv, sp.TargetFlags))
	assert.Equal(t, []string{"各位好"}, connectorFlagValues(argv, sp.ContentFlags))
	assert.Equal(t, []string{"user"}, connectorFlagValues(argv, []string{sp.IdentityFlag}))
	// 可重复、逗号不拆（由厂商解析）；值缺失的参数忽略
	assert.Equal(t, []string{"a@x.com", "b@x.com"}, connectorFlagValues([]string{"mail", "+send", "--to", "a@x.com", "--to", "b@x.com", "--cc"}, []string{"--to", "--cc"}))
	// 不剥离 --dry-run 以外的参数；去掉 --dry-run
	assert.Equal(t, []string{"im", "+messages-send", "--text", "x"}, connectorStripFlag([]string{"im", "+messages-send", "--dry-run", "--text", "x"}, "--dry-run"))
}

// 企业微信把目标与内容写在 --json 里（也可以用命名参数），两种写法都要读出来。
func TestConnectorSendJSONFields(t *testing.T) {
	sp := connectorSendSpec{TargetFlags: []string{"--chat_id", "--json"}, ContentFlags: []string{"--json", "--content"}}
	argv := []string{"message", "aibot", "send", "--json", `{"chat_id":"wc_1","msg_type":"markdown","markdown":{"content":"周五评审改期"}}`}
	assert.Equal(t, []string{"wc_1"}, connectorSendTargets(sp, argv))
	c, err := connectorSendContent(sp, argv, nil)
	require.NoError(t, err)
	assert.Equal(t, "周五评审改期", c.Text)

	mail := connectorSendSpec{TargetFlags: []string{"--json", "--to"}, ContentFlags: []string{"--json", "--subject", "--content"}}
	argv = []string{"mail", "send", "--json", `{"to":{"emails":["a@x.com","b@x.com"]},"subject":"周报","content":"本周进展"}`}
	assert.Equal(t, []string{"a@x.com", "b@x.com"}, connectorSendTargets(mail, argv))
	c, err = connectorSendContent(mail, argv, nil)
	require.NoError(t, err)
	assert.Equal(t, "主题：周报\n本周进展", c.Text)
}

// 内容：主题、正文、附件分行；正文文件读出来展示并记下指纹（执行前复核）；没有内容参数时展示命令本身。
func TestConnectorSendContent(t *testing.T) {
	sp := connectorSendSpec{ContentFlags: []string{"--subject", "--body", "--body-file", "--attach"}}
	files := map[string]string{"/mnt/workspace/草稿/正文.txt": "各位好：\n周五评审改期。"}
	read := func(p string) (string, error) {
		if s, ok := files[p]; ok {
			return s, nil
		}
		return "", errors.New("找不到文件 " + p)
	}
	argv := []string{"mail", "+send", "--to", "a@x.com", "--subject", "改期通知", "--body-file", "/mnt/workspace/草稿/正文.txt", "--attach", "/mnt/workspace/议程.pdf", "--confirm-send"}
	files["/mnt/workspace/议程.pdf"] = "%PDF"
	c, err := connectorSendContent(sp, argv, read)
	require.NoError(t, err)
	assert.Equal(t, "主题：改期通知\n各位好：\n周五评审改期。\n附件：议程.pdf", c.Text)
	require.Len(t, c.Files, 2)
	assert.NotEmpty(t, c.Files["/mnt/workspace/议程.pdf"])

	// 文件变了 → 指纹不同
	files["/mnt/workspace/议程.pdf"] = "%PDF-changed"
	c2, err := connectorSendContent(sp, argv, read)
	require.NoError(t, err)
	assert.NotEqual(t, c.Files["/mnt/workspace/议程.pdf"], c2.Files["/mnt/workspace/议程.pdf"])

	// 文件不存在 → 预演失败
	_, err = connectorSendContent(sp, []string{"mail", "+send", "--attach", "/mnt/workspace/没有.pdf"}, read)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "没有.pdf")

	// 没有内容参数：展示命令本身（含参数），员工看得到要执行什么
	c, err = connectorSendContent(connectorSendSpec{}, []string{"api", "POST", "/open-apis/x", "--data", `{"a":1}`}, read)
	require.NoError(t, err)
	assert.Equal(t, `将执行：api POST /open-apis/x --data {"a":1}`, c.Text)
}

func TestConnectorSendTitle(t *testing.T) {
	cases := []struct {
		titles        []string
		title, action string
	}{
		{[]string{"发消息", "发消息", "回复消息"}, "通过飞书发送 3 条消息", "发送"},
		{[]string{"发消息"}, "通过飞书发送 1 条消息", "发送"},
		{[]string{"发邮件", "回复邮件"}, "通过飞书发送 2 封邮件", "发送"},
		{[]string{"创建日程并邀请参会人"}, "通过飞书创建日程并邀请参会人", "执行"},
		{[]string{"邀请参会人", "邀请参会人"}, "通过飞书邀请参会人（2 项）", "执行"},
		{[]string{"发消息", "发邮件"}, "通过飞书执行 2 项对外操作", "执行"},
		{[]string{""}, "通过飞书执行 1 项对外操作", "执行"},
	}
	for _, c := range cases {
		title, action := connectorSendTitle("飞书", c.titles)
		assert.Equal(t, c.title, title, c.titles)
		assert.Equal(t, c.action, action, c.titles)
	}
}

func TestConnectorSendIdentity(t *testing.T) {
	id, note := connectorSendIdentity("lark", "飞书", "发送", []string{"bot", "bot"})
	assert.Equal(t, "以你关联的飞书应用的名义发送", id)
	assert.Empty(t, note)
	id, _ = connectorSendIdentity("lark", "飞书", "发送", []string{"user"})
	assert.Equal(t, "以你本人的名义发送", id)
	id, _ = connectorSendIdentity("lark", "飞书", "执行", []string{"user", "bot"})
	assert.Equal(t, "部分以你本人、部分以你关联的飞书应用的名义执行", id)
	// 钉钉本人身份发出的消息不能撤回：固定一行提示
	id, note = connectorSendIdentity("dingtalk", "钉钉", "发送", []string{"user"})
	assert.Equal(t, "以你本人的名义发送", id)
	assert.Equal(t, "钉钉以你本人身份发出的消息不能撤回，请确认无误再发送", note)
	_, note = connectorSendIdentity("dingtalk", "钉钉", "发送", []string{"bot"})
	assert.Empty(t, note)
	id, _ = connectorSendIdentity("wecom", "企业微信", "发送", []string{"bot"})
	assert.Equal(t, "以你授权的企业微信机器人的名义发送", id)
}

// 会话内免确认：键 = 连接器 + 排序去重后的目标集合；之后发给已允许目标的子集直接执行，有新目标仍要确认。
func TestConnectorSendRuleKey(t *testing.T) {
	k := connectorSendRuleKey("lark", []string{"ou_2", "ou_1", "ou_2"})
	assert.Equal(t, connectorSendRuleKey("lark", []string{"ou_1", "ou_2"}), k, "与顺序、重复无关")
	assert.NotEqual(t, connectorSendRuleKey("dingtalk", []string{"ou_1", "ou_2"}), k, "按连接器区分")
	assert.True(t, connectorSendRuleCovers(k, "lark", []string{"ou_1"}), "子集")
	assert.True(t, connectorSendRuleCovers(k, "lark", []string{"ou_2", "ou_1"}), "同集")
	assert.False(t, connectorSendRuleCovers(k, "lark", []string{"ou_1", "ou_3"}), "超集要确认")
	assert.False(t, connectorSendRuleCovers(k, "dingtalk", []string{"ou_1"}), "别的连接器")
	assert.False(t, connectorSendRuleCovers("lark|abc", "lark", []string{"ou_1"}), "别的执行器的键")
	assert.False(t, connectorSendRuleCovers(k, "lark", nil), "没有目标不套用规则")

	rules := []byte(`[{"key":"other","at":"2026-12-16T00:00:00Z"},{"key":` + jsonQuote(k) + `,"label":"飞书 · 张三、李四","at":"2026-12-16T00:00:00Z"}]`)
	key, label := connectorSendMatchRule(rules, "lark", []string{"ou_2"})
	assert.Equal(t, k, key)
	assert.Equal(t, "飞书 · 张三、李四", label)
	key, _ = connectorSendMatchRule(rules, "lark", []string{"ou_9"})
	assert.Empty(t, key)
}

// 名称反查：飞书查人 / 查群的结果、钉钉预演输出、企业微信会话列表。
func TestConnectorSendNameParsing(t *testing.T) {
	assert.Equal(t, "张三", firstJSONName(`{"ok":true,"data":{"user":{"name":"张三","open_id":"ou_1"}}}`))
	assert.Equal(t, "产品评审群", firstJSONName(`{"ok":true,"data":{"name":"产品评审群","chat_id":"oc_1"}}`))
	assert.Equal(t, "", firstJSONName(`not json`))
	assert.Equal(t, []string{"张三", "李四"}, jsonNamesAll(`{"dryRun":true,"invocation":{"params":{"receivers":[{"name":"张三","userId":"u1"},{"name":"李四"}]}}}`))
	m := wecomSessionNames(`{"errcode":0,"sessions":[{"chat_id":"wc_1","chat_name":"张三","chat_type":"single"},{"chatid":"wc_g","name":"项目群"}]}`)
	assert.Equal(t, map[string]string{"wc_1": "张三", "wc_g": "项目群"}, m)
}

func jsonQuote(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}
