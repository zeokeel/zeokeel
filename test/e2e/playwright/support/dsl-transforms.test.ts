// node --test support/*.test.ts：real 用例的 DSL 文本变换（用例在同一部署上重复运行时须每次都产生变化）。
import assert from 'node:assert/strict'
import { test } from 'node:test'
import { addIntField, fieldNameByTitle, renameField, setAliasDays } from './dsl-transforms.ts'

const OBJECT = `apiVersion: paas.example.com/v1
kind: Object
metadata:
  name: opportunity
spec:
  schema:
    type: object
    properties:
      name:
        type: string
        title: 商机名称
      competitors:
        type: string
        title: 竞争对手
        maxLength: 500
    required: [name]
`

const FORM = `apiVersion: paas.example.com/v1
kind: Form
metadata:
  name: opportunity_default
spec:
  object: opportunity
  layout:
    elements:
              - {type: Control, scope: "#/properties/name"}
              - {type: Control, scope: "#/properties/competitors"}
`

const APP = `kind: Application
spec:
  retention:
    trashDays: 30
    aliasDays: 0
`

test('addIntField 在商机对象 properties 末尾与表单中加入指定名称的字段；同名已存在时原样返回', () => {
  const add = addIntField('priority_ab12', '优先级-ab12', 'self >= 1 && self <= 5', '优先级-ab12 必须在 1 到 5 之间')
  const obj = add(OBJECT)
  assert.match(obj, /^ {6}priority_ab12:\n {8}type: integer\n {8}title: 优先级-ab12\n/m)
  // 加在末尾：对象默认列表取前几个字段为列，字段累积在开头会把商机名称等列挤出列表
  assert.match(obj, /maxLength: 500\n {6}priority_ab12:\n/)
  assert.match(obj, /必须在 1 到 5 之间\n {4}required: \[name\]\n$/)
  assert.match(obj, /message: 优先级-ab12 必须在 1 到 5 之间/)
  assert.equal(add(obj), obj)
  const form = add(FORM)
  assert.match(
    form,
    /- \{type: Control, scope: "#\/properties\/name"\}\n {14}- \{type: Control, scope: "#\/properties\/priority_ab12"\}\n/,
  )
  assert.equal(add(form), form)
  // 另一次运行的字段名不同：再次加入
  const again = addIntField('priority_cd34', '优先级-cd34', 'self >= 1', 'x')(obj)
  assert.notEqual(again, obj)
  assert.match(again, /priority_cd34:/)
  assert.equal(add(APP), APP)
})

test('fieldNameByTitle 按标题找商机字段的当前名称', () => {
  assert.equal(fieldNameByTitle([APP, FORM, OBJECT].join('---\n'), '竞争对手'), 'competitors')
  assert.equal(fieldNameByTitle(OBJECT.replace('competitors:', 'rivals_x1:'), '竞争对手'), 'rivals_x1')
  assert.equal(fieldNameByTitle(OBJECT, '不存在'), undefined)
})

test('renameField 改名商机字段并同步表单控件，不动其他资源', () => {
  const rename = renameField('competitors', 'rivals_k9')
  const obj = rename(OBJECT)
  assert.match(obj, /^ {6}rivals_k9:\n {8}type: string\n {8}title: 竞争对手/m)
  assert.doesNotMatch(obj, /competitors/)
  const form = rename(FORM)
  assert.match(form, /"#\/properties\/rivals_k9"/)
  assert.doesNotMatch(form, /competitors/)
  assert.equal(rename(APP), APP)
})

test('setAliasDays 只改 Application 的 retention.aliasDays', () => {
  assert.match(setAliasDays(30)(APP), /aliasDays: 30\n/)
  assert.equal(setAliasDays(0)(APP), APP)
  assert.equal(setAliasDays(30)(OBJECT), OBJECT)
})
