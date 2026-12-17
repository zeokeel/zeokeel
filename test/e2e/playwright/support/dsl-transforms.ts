// real 用例的 DSL 文本变换（纯函数，单元测试见 dsl-transforms.test.ts）。
// 真实后端在 --repeat-each 的各次重复间共用同一部署：变换以参数给出字段名，每次运行用新名字，保证每次都改变 DSL。
// 变换作用于单个资源文档（多文档 YAML 由 support/real.ts 的 perDoc 拆分）。

/** 资源文档是商机对象的表单（Form，spec.object = opportunity）。 */
function isOpportunityForm(doc: string): boolean {
  return /^kind: Form$/m.test(doc) && /^ {2}object: opportunity$/m.test(doc)
}

function isOpportunityObject(doc: string): boolean {
  return /^kind: Object$/m.test(doc) && /^\s+name: opportunity$/m.test(doc)
}

/** 商机对象 schema.properties 的各字段：名称与字段块文本（缩进 6 格的键，块为其后缩进 ≥ 8 格的行）。 */
function properties(doc: string): Array<{ name: string; block: string }> {
  const text = doc.endsWith('\n') ? doc : `${doc}\n`
  return [...text.matchAll(/^ {6}([A-Za-z_][A-Za-z0-9_]*):\n((?: {8,}.*\n)*)/gm)].map((m) => ({
    name: m[1] ?? '',
    block: m[2] ?? '',
  }))
}

/**
 * 在商机对象 schema.properties 的末尾加入整数字段 name（带一条校验规则）；模板中商机有自定义表单（Form），
 * 表单只渲染其中列出的控件，因此同时在表单的商机名称之后加入该控件（第 5.11 节）。已存在时原样返回。
 */
export function addIntField(name: string, title: string, rule: string, message: string): (doc: string) => string {
  return (doc) => {
    if (isOpportunityForm(doc)) {
      if (doc.includes(`"#/properties/${name}"`)) return doc
      return doc.replace(/^( +)- \{type: Control, scope: "#\/properties\/name"\}\n/m, (m, indent: string) => {
        return `${m}${indent}- {type: Control, scope: "#/properties/${name}"}\n`
      })
    }
    if (!isOpportunityObject(doc) || properties(doc).some((p) => p.name === name)) return doc
    const field = [
      `      ${name}:`,
      '        type: integer',
      `        title: ${title}`,
      '        x-zeokeel-validations:',
      `          - rule: ${JSON.stringify(rule)}`,
      `            message: ${message}`,
      '',
    ].join('\n')
    // 加在 properties 末尾（其后第一行缩进不足 6 格处）：对象默认列表取前几个字段为列，加在开头会把原有列挤出列表
    const text = doc.endsWith('\n') ? doc : `${doc}\n`
    return text.replace(/^( {4}properties:\n(?:(?: {6,}.*)?\n)*)/m, (m) => m + field)
  }
}

/** 多文档源文本中，商机对象标题为 title 的字段的当前名称（改名后 x-zeokeel-id 与标题不变）。 */
export function fieldNameByTitle(source: string, title: string): string | undefined {
  for (const doc of source.split(/^---[ \t]*$/m)) {
    if (!isOpportunityObject(doc)) continue
    const hit = properties(doc).find((p) => p.block.split('\n').some((l) => l === `        title: ${title}`))
    if (hit) return hit.name
  }
  return undefined
}

/** 商机字段 from 改名为 to（保持 x-zeokeel-id 不变，第 5.3 节）；引用该字段的表单控件同步改名。 */
export function renameField(from: string, to: string): (doc: string) => string {
  return (doc) => {
    if (isOpportunityForm(doc)) return doc.replaceAll(`"#/properties/${from}"`, `"#/properties/${to}"`)
    if (!isOpportunityObject(doc)) return doc
    return doc.replace(new RegExp(`^ {6}${from}:\\n`, 'm'), `      ${to}:\n`)
  }
}

/** Application 的 retention.aliasDays 设为 days。 */
export function setAliasDays(days: number): (doc: string) => string {
  return (doc) => (/^kind: Application$/m.test(doc) ? doc.replace(/aliasDays: \d+/, `aliasDays: ${days}`) : doc)
}
