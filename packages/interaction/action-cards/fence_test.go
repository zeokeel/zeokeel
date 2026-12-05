// Port of DSH packages/interaction/action-cards/tests/fence.spec.ts.

package actioncards

import (
	"reflect"
	"testing"
)

func TestActionCardFences(t *testing.T) {
	cases := []struct {
		text string
		want []string
	}{
		{"Answer.\n\n```action-card\n{\"a\":1}\n```\n", []string{`{"a":1}`}},
		{"x\n~~~~ Action-Card extra words\n{\"b\":2}\n~~~~\nafter", []string{`{"b":2}`}},
		{"```action-card{\"c\":3}\n{\"c\":3}\n```", []string{`{"c":3}`}},
		{"```action-card\r\n{\"d\":4}\r\n```", []string{`{"d":4}`}},
		{"```action-card\n1\n```\ntext\n```action-card\n2\n```", []string{"1", "2"}},
		{"  ```action-card\n  {\"a\":1}\n    {\"b\":2}\n   ```", []string{"{\"a\":1}\n  {\"b\":2}"}},
		{"text\n```action-card\n{\"open\":true}", []string{`{"open":true}`}},
		{"````action-card\n{\"a\":1}\n```\n````", []string{"{\"a\":1}\n```"}},
		{"- ```json\n  {\"a\":1}\n  ```\n\nText.\n\n```action-card\n{\"b\":2}\n```", []string{`{"b":2}`}},
		{"10. ```action-card\n    {\"c\":3}\n       ```\nafter", []string{`{"c":3}`}},
		{"- ```action-card\n  {\"d\":4}\n      ```\n  ```", []string{"{\"d\":4}\n    ```"}},
		{"1. Step\n   ```action-card\n   {\"e\":5}\n   ```", []string{`{"e":5}`}},
		{"No card here.", []string{}},
		{"action-card mentioned in prose only", []string{}},
		{"```json\n{\"action-card\":true}\n```", []string{}},
		{"```action-cards\n{}\n```", []string{}},
		{"````md\n```action-card\n{\"e\":5}\n```\n````", []string{}},
		{"    ```action-card\n    {\"f\":6}\n    ```", []string{}},
		{"- Item\n  - Nested\n    ```action-card\n    {\"f\":6}\n    ```", []string{}},
		{"> ```action-card\n> {\"h\":8}\n> ```", []string{}},
		{"```action-card `x`\n{\"g\":7}\n```", []string{}},
	}
	for _, c := range cases {
		if got := ActionCardFences(c.text); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%q\n got %q\nwant %q", c.text, got, c.want)
		}
	}
}
