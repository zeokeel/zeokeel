import { describe, expect, it } from 'vitest'
import { connectorSkillSummary } from './connectorSkillSummary.ts'

// 随连接器提供的技能沿用厂商官方说明（写给模型看的路由提示，中英混杂、带命令和字段名）。
// 员工 / 管理员的技能列表只显示第一句业务说明；带技术词的整句不显示（只留标题），全文在详情里看（r7 走查）。
describe('connectorSkillSummary', () => {
  it('取第一句，去掉英文路由提示', () => {
    expect(connectorSkillSummary('钉钉群聊与消息。Use when 收发/搜索消息、建群', '钉钉消息')).toBe('钉钉群聊与消息')
    expect(connectorSkillSummary('飞书日历：管理日历日程和会议室。查看/搜索日程', '飞书日历')).toBe(
      '飞书日历：管理日历日程和会议室',
    )
    expect(connectorSkillSummary('钉钉文件管理（存储层）。Use when 用户说 钉盘', '钉盘')).toBe('钉钉文件管理（存储层）')
  })

  it('句子里出现命令、字段名、接口等技术词时不显示', () => {
    expect(connectorSkillSummary('飞书 / Lark 通讯录:按姓名 / 邮箱解析成 open_id,或反查。', '飞书通讯录')).toBe('')
    expect(
      connectorSkillSummary('日程待办摘要：编排 calendar +agenda 和 task +get-my-tasks，生成摘要', '今日摘要'),
    ).toBe('')
    expect(connectorSkillSummary('独立脑图带内容创建与主题读写走 dws mind，空白脑图走 wiki', '钉钉其他')).toBe('')
    expect(connectorSkillSummary('处理 URL/token 时使用', 'x')).toBe('')
  })

  it('只剩和标题一样的话时不显示', () => {
    expect(connectorSkillSummary('飞书邮箱：Use when user mentions 起草邮件', '飞书邮件')).toBe('')
    expect(connectorSkillSummary('钉钉邮箱读写、搜索、回复与转发。Use when', '钉钉邮箱')).toBe(
      '钉钉邮箱读写、搜索、回复与转发',
    )
  })

  it('过长截断；我们自己写的总览说明原样保留', () => {
    const own = '第一次用飞书先读：命令写法、哪些要整批确认后发送、出错怎么办，以及飞书各项技能的目录'
    expect(connectorSkillSummary(own, '飞书使用总览')).toBe(own)
    const long = `${'很长的说明'.repeat(20)}。后面`
    const got = connectorSkillSummary(long, 't')
    expect(got.length).toBeLessThanOrEqual(61)
    expect(got.endsWith('…')).toBe(true)
  })

  it('空说明', () => {
    expect(connectorSkillSummary('', 't')).toBe('')
    expect(connectorSkillSummary(undefined, 't')).toBe('')
  })
})
