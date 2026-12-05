// Port of DSH packages/connector/cli-account/tests/text.spec.ts.

package cliaccount

import (
	"reflect"
	"testing"
)

var fixtureText = AccountText(CliAccountDictionaries{
	"en": {"status": "Connected", "signedIn": "Signed in as {name} in {org}."},
	"zh": {"status": "已连接", "signedIn": "已登录为 {org} 的 {name}。"},
})

func TestRendersKeyInEveryLanguage(t *testing.T) {
	if got := fixtureText("status", nil); !reflect.DeepEqual(got, map[string]any{"en": "Connected", "zh": "已连接"}) {
		t.Fatal(got)
	}
}

func TestFillsPlaceholdersAndLeavesMissingAsWritten(t *testing.T) {
	if got := fixtureText("signedIn", map[string]string{"name": "Ada", "org": "Acme"}); !reflect.DeepEqual(got, map[string]any{"en": "Signed in as Ada in Acme.", "zh": "已登录为 Acme 的 Ada。"}) {
		t.Fatal(got)
	}
	if got := fixtureText("signedIn", map[string]string{"name": "Ada"}); !reflect.DeepEqual(got, map[string]any{"en": "Signed in as Ada in {org}.", "zh": "已登录为 {org} 的 Ada。"}) {
		t.Fatal(got)
	}
}
