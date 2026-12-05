// Port of the `shell.openExternal` checks in DSH
// apps/desktop/src/main.ts.

package main

import (
	"errors"
	"testing"
)

func TestExternalOpenerHandsOnlyWebURLsToTheSystem(t *testing.T) {
	var calls [][]string
	opener := ExternalOpener{
		GOOS: "linux",
		Run: func(name string, args ...string) error {
			calls = append(calls, append([]string{name}, args...))
			return nil
		},
	}
	if err := opener.Open("https://example.com/a?b=1"); err != nil {
		t.Fatal(err)
	}
	if len(calls) != 1 || calls[0][0] != "xdg-open" || calls[0][1] != "https://example.com/a?b=1" {
		t.Fatalf("calls = %v; want xdg-open with the URL", calls)
	}
	for _, refused := range []string{"file:///etc/passwd", "javascript:alert(1)", "data:text/html,x", "mailto:a@b", "https://"} {
		if err := opener.Open(refused); !errors.Is(err, ErrUnsupportedExternalScheme) {
			t.Fatalf("Open(%q) error = %v; want the unsupported-scheme failure", refused, err)
		}
	}
	if len(calls) != 1 {
		t.Fatalf("refused URLs reached the system: %v", calls)
	}
}

func TestExternalOpenerUsesThePlatformHandoff(t *testing.T) {
	cases := map[string][]string{
		"darwin":  {"open"},
		"windows": {"rundll32", "url.dll,FileProtocolHandler"},
		"linux":   {"xdg-open"},
	}
	for goos, want := range cases {
		var got []string
		opener := ExternalOpener{GOOS: goos, Run: func(name string, args ...string) error {
			got = append([]string{name}, args...)
			return nil
		}}
		if err := opener.Open("https://example.com"); err != nil {
			t.Fatal(err)
		}
		if len(got) != len(want)+1 {
			t.Fatalf("%s handoff = %v; want %v plus the URL", goos, got, want)
		}
		for index, value := range want {
			if got[index] != value {
				t.Fatalf("%s handoff = %v; want prefix %v", goos, got, want)
			}
		}
	}
}

func TestExternalOpenerOpensLocalPathsForManualInstalls(t *testing.T) {
	var calls [][]string
	opener := ExternalOpener{
		GOOS: "linux",
		Run: func(name string, args ...string) error {
			calls = append(calls, append([]string{name}, args...))
			return nil
		},
	}
	// The update flow hands a downloaded dmg or tarball directory to the
	// desktop after verification (electron-updater's shell.openPath seat).
	if err := opener.OpenPath("/cache/zeokeel/updates/0.2.0/Zeokeel.deb"); err != nil {
		t.Fatal(err)
	}
	if len(calls) != 1 || calls[0][0] != "xdg-open" || calls[0][1] != "/cache/zeokeel/updates/0.2.0/Zeokeel.deb" {
		t.Fatalf("calls = %v; want xdg-open with the absolute path", calls)
	}
	if err := opener.OpenPath("relative/file.deb"); !errors.Is(err, ErrUnsupportedExternalScheme) {
		t.Fatalf("relative path error = %v; want a refusal", err)
	}
	if len(calls) != 1 {
		t.Fatalf("a relative path reached the system: %v", calls)
	}
	for goos, want := range map[string][]string{
		"darwin":  {"open"},
		"windows": {"explorer"},
	} {
		calls = nil
		platform := ExternalOpener{
			GOOS: goos,
			Run: func(name string, args ...string) error {
				calls = append(calls, append([]string{name}, args...))
				return nil
			},
		}
		if err := platform.OpenPath("/cache/Zeokeel.dmg"); err != nil {
			t.Fatal(err)
		}
		if len(calls) != 1 || calls[0][0] != want[0] {
			t.Fatalf("%s calls = %v; want %v", goos, calls, want)
		}
	}
}
