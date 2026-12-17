package dsl

import (
	"reflect"
	"testing"
)

const refsSrc = `apiVersion: paas.example.com/v1
kind: Application
metadata: {name: crm, title: CRM}
spec: {timezone: Asia/Shanghai}
---
apiVersion: paas.example.com/v1
kind: Object
metadata: {name: customer, title: 客户}
spec:
  titleField: name
  schema:
    type: object
    properties:
      name: {type: string, title: 名称}
  relations:
    orders: {object: order, field: customer}
---
apiVersion: paas.example.com/v1
kind: Object
metadata: {name: order, title: 订单}
spec:
  titleField: no
  schema:
    type: object
    properties:
      no: {type: string, title: 编号}
      customer: {type: string, format: uuid, title: 客户, x-zeokeel-ref: {object: customer}}
      other: {type: string, format: uuid, title: 外部, x-zeokeel-ref: {app: hr, object: employee}}
      status: {type: string, title: 状态, enum: [draft, done]}
  stateMachine:
    field: status
    initial: draft
    transitions:
      - {name: finish, title: 完成, from: [draft], to: done, approval: {name: big_order}, roles: [sales]}
---
apiVersion: paas.example.com/v1
kind: Approval
metadata: {name: big_order, title: 大额订单}
spec:
  object: order
  steps:
    - {name: s1, title: 经理, assignees: [{role: manager}]}
---
apiVersion: paas.example.com/v1
kind: Role
metadata: {name: sales, title: 销售}
spec:
  permissions:
    - {objects: [customer, order], actions: [read]}
    - {objects: ["*"], actions: [read]}
  appActions: [sync]
---
apiVersion: paas.example.com/v1
kind: Role
metadata: {name: manager, title: 经理}
spec:
  permissions: [{objects: [order], actions: [read]}]
---
apiVersion: paas.example.com/v1
kind: View
metadata: {name: order_list, title: 订单}
spec: {object: order, type: table}
---
apiVersion: paas.example.com/v1
kind: Form
metadata: {name: order_form, title: 订单}
spec: {object: order, uischema: {type: VerticalLayout}}
---
apiVersion: paas.example.com/v1
kind: Action
metadata: {name: sync, title: 同步}
spec: {kind: mutation, run: {workflow: do_sync}}
---
apiVersion: paas.example.com/v1
kind: Navigation
metadata: {name: main, title: 菜单}
spec:
  items:
    - {title: 订单, view: order_list}
    - title: 组
      children: [{object: customer}, {view: missing_view}]
`

// References 给出资源级引用（第 14.3.3 节 requires 的依据）：只含候选中存在的资源。
func TestReferences(t *testing.T) {
	docs, ds := Parse([]byte(refsSrc))
	if ds.HasErrors() {
		t.Fatal(ds)
	}
	got := References(docs)
	want := map[string][]string{
		"Object/customer":    {"Object/order"},
		"Object/order":       {"Approval/big_order", "Object/customer", "Role/sales"},
		"Approval/big_order": {"Object/order", "Role/manager"},
		"Role/sales":         {"Action/sync", "Object/customer", "Object/order"},
		"Role/manager":       {"Object/order"},
		"View/order_list":    {"Object/order"},
		"Form/order_form":    {"Object/order"},
		"Navigation/main":    {"Object/customer", "View/order_list"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("References =\n%v\nwant\n%v", got, want)
	}
}
