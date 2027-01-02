// 随连接器提供的技能（ADR-419）的一句话说明：技能说明沿用厂商官方原文，是写给模型看的路由提示（中英混杂、带命令与字段名）。
// 列表里只显示第一句业务说明；整句带技术词时不显示（只留标题），全文在技能详情里看。

const CUT = /。|；|;|\.\s|\bUse when\b|\buse when\b|\bUse for\b|当用户/
const TECH =
  /token|open_?id|user_?id|\bCLI\b|open ?api|\bAPI\b|webfetch|\bdws\b|lark-|dingtalk-|wecom-|\s\+[a-z]|https?:|`/i
const MAX = 60

export function connectorSkillSummary(description: string | undefined, title: string): string {
  const text = (description ?? '').trim()
  if (!text) return ''
  const m = CUT.exec(text)
  let first = (m ? text.slice(0, m.index) : text).trim()
  first = trimTrailing(first)
  if (!first || TECH.test(first)) return ''
  const plain = (s: string) => s.replace(/[\s：:]/gu, '')
  if (plain(first) === plain(title) || plain(title).includes(plain(first)) || first.length <= 4) return ''
  // 只剩"××："这样的前缀（后面整段被切掉）时也不显示
  if (/^[^：:]{1,12}[：:]$/u.test(first)) return ''
  return first.length > MAX ? `${first.slice(0, MAX)}…` : first
}

// trimTrailing 去掉末尾的冒号 / 逗号 / 顿号与空白（线性扫描，避免尾随字符类正则在长串上回溯）。
function trimTrailing(s: string): string {
  let end = s.length
  while (end > 0) {
    const ch = s.charAt(end - 1)
    if (ch === '：' || ch === ':' || ch === '，' || ch === ',' || ch === '、' || /\s/.test(ch)) {
      end--
    } else {
      break
    }
  }
  return s.slice(0, end)
}
