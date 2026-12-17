import { describe, expect, it } from 'vitest'
import { highlightCode } from './highlight.ts'

const kinds = (lang: string, code: string) =>
  highlightCode(lang, code)
    ?.filter((t) => t.k)
    .map((t) => `${t.k}:${t.v}`)

// 自研轻量高亮（ADR-334）
describe('highlightCode', () => {
  it('JavaScript：关键字、字符串、注释、数字', () => {
    expect(kinds('js', 'const a = "x" + 42 // 注释')).toEqual(['kw:const', 'str:"x"', 'num:42', 'com:// 注释'])
  })
  it('语言别名与大小写', () => {
    expect(kinds('TypeScript', 'let x: number = 1')).toEqual(['kw:let', 'kw:number', 'num:1'])
    expect(kinds('py', 'def f():\n    return None  # 空')).toEqual(['kw:def', 'kw:return', 'lit:None', 'com:# 空'])
  })
  it('SQL 关键字不区分大小写', () => {
    expect(kinds('sql', "select * FROM t WHERE a = 'x' -- c")).toEqual([
      'kw:select',
      'kw:FROM',
      'kw:WHERE',
      "str:'x'",
      'com:-- c',
    ])
  })
  it('块注释跨行、转义字符串', () => {
    expect(kinds('go', '/* a\nb */ s := "q\\"t"')).toEqual(['com:/* a\nb */', 'str:"q\\"t"'])
  })
  it('Shell 与 YAML', () => {
    expect(kinds('bash', 'if [ -f x ]; then echo "ok"; fi # c')).toEqual([
      'kw:if',
      'kw:then',
      'kw:echo',
      'str:"ok"',
      'kw:fi',
      'com:# c',
    ])
    expect(kinds('yaml', 'name: demo # c\nenabled: true')).toEqual(['attr:name', 'com:# c', 'attr:enabled', 'lit:true'])
  })
  it('JSON：键与字面量', () => {
    expect(kinds('json', '{"a": 1, "b": true}')).toEqual(['attr:"a"', 'num:1', 'attr:"b"', 'lit:true'])
  })
  it('拼回去与原文一致', () => {
    // biome-ignore lint/suspicious/noTemplateCurlyInString: 被测的是 JS 模板字符串源码
    const code = 'function f(a) {\n  return `t${a}` /* x */\n}\n'
    expect(
      highlightCode('javascript', code)
        ?.map((t) => t.v)
        .join(''),
    ).toBe(code)
  })
  it('未知语言、空语言、超长代码不着色', () => {
    expect(highlightCode('brainfuck', 'x')).toBeNull()
    expect(highlightCode('', 'x')).toBeNull()
    expect(highlightCode('js', 'a\n'.repeat(2100))).toBeNull()
  })
  it('标识符中的关键字不误判', () => {
    expect(kinds('js', 'constant iffy')).toEqual([])
  })
})
