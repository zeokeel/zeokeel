// End-to-end across both halves of the Desktop login: the shell's document
// origin (shell.go) fetches the real Host's index with the credential the Host
// accepted, so the window loads an authenticated document without any launcher
// token and without the credential reaching the page.

package main

import (
	"net/url"
	"regexp"
	"strings"
	"testing"

	desktophost "github.com/zeokeel/zeokeel/apps/desktop-host"
)

// assetSrc finds the application's module entry in the served document.
var assetSrc = regexp.MustCompile(`src="(\./assets/[^"]+\.js)"`)

func TestShellServesTheHostThroughTheDesktopCredential(t *testing.T) {
	home := t.TempDir()
	credential, err := desktophost.NewDesktopCredential()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(credential.Clear)
	if err := credential.Deliver(); err != nil {
		t.Fatal(err)
	}
	host, err := desktophost.Start(desktophost.Options{
		Home:       home,
		Credential: credential,
		LookupEnv:  func(string) (string, bool) { return "", false },
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = host.Stop() })

	cookie := host.DesktopCookie()
	if cookie == "" {
		t.Fatal("the Host accepted no Desktop credential")
	}
	upstream, err := url.Parse(host.Origin())
	if err != nil {
		t.Fatal(err)
	}
	shell, err := NewShell(ShellOptions{Upstream: upstream, Cookie: cookie})
	if err != nil {
		t.Fatal(err)
	}
	if err := shell.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = shell.Close(t.Context()) })

	// The window's own origin serves the authenticated application document.
	response, document := fetch(t, shell.URL(), nil)
	if response.StatusCode != 200 {
		t.Fatalf("document status = %d; want 200 through the Desktop credential", response.StatusCode)
	}
	for _, want := range []string{"<title>ZeoKeel</title>", "__DSH_BOOT__", bridgeTag} {
		if !strings.Contains(document, want) {
			t.Fatalf("served document is missing %q", want)
		}
	}
	// The credential stays in the shell: it is in no header the page can read
	// and in no byte of the document.
	if strings.Contains(document, credential.Secret()) {
		t.Fatal("the page received the Desktop credential")
	}
	for _, header := range []string{"Set-Cookie", "Cookie"} {
		if values := response.Header.Values(header); len(values) != 0 {
			t.Fatalf("%s reached the page: %v", header, values)
		}
	}
	// A real host asset is forwarded: the document's module entry loads.
	match := assetSrc.FindStringSubmatch(document)
	if match == nil {
		t.Fatalf("the document has no module entry:\n%s", document)
	}
	assetResponse, body := fetch(t, strings.TrimSuffix(shell.URL(), "/")+strings.TrimPrefix(match[1], "."), nil)
	if assetResponse.StatusCode != 200 || len(body) == 0 {
		t.Fatalf("asset %s = %d (%d bytes)", match[1], assetResponse.StatusCode, len(body))
	}
}

func TestShellWithoutTheCredentialGetsNoDocument(t *testing.T) {
	home := t.TempDir()
	credential, err := desktophost.NewDesktopCredential()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(credential.Clear)
	if err := credential.Deliver(); err != nil {
		t.Fatal(err)
	}
	host, err := desktophost.Start(desktophost.Options{
		Home:       home,
		Credential: credential,
		LookupEnv:  func(string) (string, bool) { return "", false },
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = host.Stop() })
	upstream, err := url.Parse(host.Origin())
	if err != nil {
		t.Fatal(err)
	}
	// A shell that presents nothing (the launcher-token path) cannot render the
	// application: the Host answers its anonymous document instead.
	shell, err := NewShell(ShellOptions{Upstream: upstream})
	if err != nil {
		t.Fatal(err)
	}
	if err := shell.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = shell.Close(t.Context()) })
	response, document := fetch(t, shell.URL(), nil)
	if response.StatusCode == 200 && strings.Contains(document, "__DSH_BOOT__") {
		t.Fatal("a shell without the Desktop credential loaded the application")
	}
	if strings.Contains(document, credential.Secret()) {
		t.Fatal("the refusal echoed the credential")
	}
}
