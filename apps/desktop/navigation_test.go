// Port of the navigation policy in DSH apps/desktop/src/main.ts
// (`setWindowOpenHandler`, `will-navigate`, `forwardWebRequest` origin check).

package main

import "testing"

func TestDecideNavigationKeepsTheApplicationOrigin(t *testing.T) {
	origin := "http://127.0.0.1:49152"
	cases := []struct {
		url  string
		want Navigation
	}{
		{"http://127.0.0.1:49152/", AllowInternal},
		{"http://127.0.0.1:49152/session/abc?tab=1", AllowInternal},
		{"zeokeel://open", AllowInternal},
		{"https://example.com/docs", OpenExternal},
		{"http://127.0.0.1:3080/", OpenExternal},
		{"https://deepseek.example/", OpenExternal},
		{"file:///etc/passwd", DenyNavigation},
		{"javascript:alert(1)", DenyNavigation},
		{"data:text/html,hi", DenyNavigation},
	}
	for _, testCase := range cases {
		got, err := DecideNavigation(testCase.url, origin)
		if err != nil {
			t.Fatalf("DecideNavigation(%q): %v", testCase.url, err)
		}
		if got != testCase.want {
			t.Fatalf("DecideNavigation(%q) = %s; want %s", testCase.url, got, testCase.want)
		}
	}
}

func TestDecideNavigationRejectsUnparseableInput(t *testing.T) {
	if _, err := DecideNavigation("://", "http://127.0.0.1:1"); err == nil {
		t.Fatal("an unparseable URL must be reported")
	}
}

func TestShouldOpenWindowTargetAllowsOnlyWebSchemes(t *testing.T) {
	for _, url := range []string{"https://example.com", "http://example.com/a"} {
		if !ShouldOpenWindowTarget(url) {
			t.Fatalf("ShouldOpenWindowTarget(%q) = false; want true", url)
		}
	}
	for _, url := range []string{"file:///etc/passwd", "javascript:alert(1)", "zeokeel://open", "mailto:a@b"} {
		if ShouldOpenWindowTarget(url) {
			t.Fatalf("ShouldOpenWindowTarget(%q) = true; want false", url)
		}
	}
}
