package assistant

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const completeApp = `apiVersion: v1
kind: Object
metadata: {name: a}
---
apiVersion: v1
kind: Object
metadata: {name: b}
---
apiVersion: v1
kind: Form
metadata: {name: a_form}
spec: {object: a}
---
apiVersion: v1
kind: Form
metadata: {name: b_form}
spec: {object: b}
---
apiVersion: v1
kind: View
metadata: {name: a_list}
spec: {object: a, type: table}
---
apiVersion: v1
kind: View
metadata: {name: b_list}
spec: {object: b, type: table}
---
apiVersion: v1
kind: Role
metadata: {name: user}
spec: {permissions: [{objects: [a], actions: [read]}]}
---
apiVersion: v1
kind: Navigation
metadata: {name: main}
spec:
  items:
    - {view: a_list}
    - title: 组
      children: [{object: b}]
`

// complete_app（第 14.4 节新建应用评测）：每个对象有表单与列表视图、至少一个非 admin 角色、导航覆盖全部对象。
func TestCompleteAppAssertion(t *testing.T) {
	r, err := ParseDSL(completeApp)
	require.NoError(t, err)
	a := []Assertion{{Type: "complete_app"}}
	assert.Empty(t, CheckAssertions(r, a))
	for _, drop := range []string{"Form/b_form", "View/a_list", "Role/user", "Navigation/main"} {
		bad := Resources{}
		for k, v := range r {
			if k != drop {
				bad[k] = v
			}
		}
		assert.NotEmpty(t, CheckAssertions(bad, a), drop)
	}
	r2, _ := r.Apply("apiVersion: v1\nkind: Role\nmetadata: {name: admin}\n", []ResourceRef{{Kind: "Role", Name: "user"}})
	assert.NotEmpty(t, CheckAssertions(r2, a), "只有 admin 角色")
	empty, _ := ParseDSL("apiVersion: v1\nkind: Application\nmetadata: {name: x}\n")
	assert.NotEmpty(t, CheckAssertions(empty, a), "没有对象")
}

func TestLoadCreateCases(t *testing.T) {
	cs, err := LoadCreateCases("testdata/eval/create")
	require.NoError(t, err)
	require.Len(t, cs, 1)
	c := cs[0]
	assert.Equal(t, "leave", c.Name)
	assert.Equal(t, "oa", c.Template)
	assert.Equal(t, []Answer{{QuestionID: "q1", Choices: []string{"两级"}}}, c.Answers)
	assert.Contains(t, c.InitialSource, "kind: Application")
	assert.Len(t, c.Expect.Assertions, 2)
}

// approval：存在以对象 Object 为 spec.object 的 Approval（新建应用评测断言关键审批，审批名不固定）。
func TestApprovalAssertion(t *testing.T) {
	r, err := ParseDSL(completeApp + "---\napiVersion: v1\nkind: Approval\nmetadata: {name: x}\nspec: {object: a}\n")
	require.NoError(t, err)
	assert.Empty(t, CheckAssertions(r, []Assertion{{Type: "approval", Object: "a"}}))
	assert.NotEmpty(t, CheckAssertions(r, []Assertion{{Type: "approval", Object: "b"}}))
}
