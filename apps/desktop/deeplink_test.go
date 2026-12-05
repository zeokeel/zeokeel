// Port of DSH apps/desktop/tests/main-startup.spec.ts (single instance and
// deep-link routing) and the `open-url` handler in src/main.ts.

package main

import (
	"errors"
	"testing"
)

func TestParseDeepLinkAcceptsTheOpenFormOnly(t *testing.T) {
	for _, raw := range []string{"zeokeel://open", "zeokeel://open/", "ZEOKEEL://OPEN", "zeokeel://open?theme=dark"} {
		action, err := ParseDeepLink(raw)
		if err != nil || action != ActionFocus {
			t.Fatalf("ParseDeepLink(%q) = %v, %v; want focus", raw, action, err)
		}
	}
	for _, raw := range []string{
		"zeokeel://", "zeokeel://settings", "zeokeel://open/session/1",
		"https://zeokeel.example/open", "dsh://open", "", "not a url",
	} {
		action, err := ParseDeepLink(raw)
		if !errors.Is(err, ErrUnsupportedDeepLink) || action != ActionIgnore {
			t.Fatalf("ParseDeepLink(%q) = %v, %v; want the unsupported failure", raw, action, err)
		}
	}
}

func TestClassifyLaunchFocusesAndReportsUnsupportedLinks(t *testing.T) {
	actions, warnings := ClassifyLaunch([]string{"/usr/bin/zeokeel-desktop"})
	if len(actions) != 1 || actions[0] != ActionFocus || len(warnings) != 0 {
		t.Fatalf("plain launch = %v, %v; want one focus action", actions, warnings)
	}

	actions, warnings = ClassifyLaunch([]string{"zeokeel://open", "zeokeel://open", "zeokeel://elsewhere"})
	if len(actions) != 1 || actions[0] != ActionFocus {
		t.Fatalf("deep-link launch = %v; want one deduplicated focus action", actions)
	}
	if len(warnings) != 1 || !errors.Is(warnings[0], ErrUnsupportedDeepLink) {
		t.Fatalf("warnings = %v; want the unsupported link", warnings)
	}
}
