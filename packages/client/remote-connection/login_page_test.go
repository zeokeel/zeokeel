// Port of DSH packages/client/remote-connection/tests/login-page.host.spec.ts
// (the document half): Remote's anonymous authentication document.

package remoteconnection

import (
	"strings"
	"testing"
)

func TestRenderAuthenticationPageOffersEveryMethod(t *testing.T) {
	page := RenderAuthenticationPage(AuthenticationPageOptions{TokenLoginEnabled: true, PairingEnabled: true})
	for _, want := range []string{
		"<!doctype html>\n<html lang=\"en\">",
		`<meta charset="utf-8">`,
		`<meta name="viewport" content="width=device-width, initial-scale=1">`,
		`<meta name="referrer" content="no-referrer">`,
		`<meta name="robots" content="noindex">`,
		`<title>Connect to this Host</title>`,
		`<main class="page"><section class="card" aria-labelledby="title">`,
		`<h1 id="title">Connect to this Host</h1>`,
		`<p id="description" class="description">Use one of the methods below to sign in.</p>`,
		`<div id="qr-notice" class="notice" hidden><p id="status" role="status"></p><a id="open" href="./" hidden>Open the app</a></div>`,
		`<div class="methods">`,
		`<form id="token-form" action="./" method="get" aria-labelledby="token-title">`,
		`<label id="token-label" for="token">Enter a login token or link</label>`,
		`<input id="token" type="password" name="token" placeholder="http://<ip>:<port>/?token=xxx" required`,
		`<button id="token-submit" type="submit">Continue</button>`,
		`<dsh-device-pairing><noscript><p>JavaScript is required to request device pairing.</p></noscript></dsh-device-pairing>`,
		`<script defer src="./pairing/client.js"></script>`,
		":root{color-scheme:light dark;",
	} {
		if !strings.Contains(page, want) {
			t.Fatalf("page missing %q", want)
		}
	}
	// The document embeds both browser functions and every locale dictionary.
	for _, want := range []string{"function enterAuthenticationPage(", "function enterBrowser(", `"en":{`, `"zh":{`} {
		if !strings.Contains(page, want) {
			t.Fatalf("script missing %q", want)
		}
	}
	// `<` inside the embedded dictionary is escaped so the script element
	// cannot be closed early.
	script := page[strings.Index(page, "<script>")+len("<script>"):]
	script = script[:strings.Index(script, "</script>")]
	if strings.Contains(script, "<ip>") || !strings.Contains(script, "http://"+`\u003c`+"ip>:"+`\u003c`+"port>/") {
		t.Fatalf("dictionary not escaped: %s", script)
	}
	if !strings.Contains(script, `"tokenPlaceholder":"{url}?token=xxx"`) {
		t.Fatalf("dictionary order or content changed")
	}
}

func TestRenderAuthenticationPageOmitsUnavailableMethods(t *testing.T) {
	page := RenderAuthenticationPage(AuthenticationPageOptions{})
	if strings.Contains(page, `id="token-form"`) || strings.Contains(page, "<dsh-device-pairing>") ||
		strings.Contains(page, "./pairing/client.js") || strings.Contains(page, `<div class="methods">`) {
		t.Fatalf("page offered a method: %s", page)
	}
	if !strings.Contains(page, `<p id="description" class="description">No sign-in method is available. Contact the Host operator.</p>`) {
		t.Fatalf("description: %s", page)
	}
	// The serialized page still carries the QR exchange entry.
	if !strings.Contains(page, "function enterBrowser(") {
		t.Fatal("page lost the QR entry")
	}
}

func TestRenderAuthenticationPageWithoutPairing(t *testing.T) {
	page := RenderAuthenticationPage(AuthenticationPageOptions{TokenLoginEnabled: true})
	if strings.Contains(page, "<dsh-device-pairing>") || strings.Contains(page, "./pairing/client.js") {
		t.Fatal("page offered device pairing")
	}
	if !strings.Contains(page, `id="token-form"`) {
		t.Fatal("page lost the token form")
	}
}

func TestLoginLocalesCarryEveryKey(t *testing.T) {
	for _, locale := range []LoginLocaleStrings{LoginLocalesValue.En, LoginLocalesValue.Zh} {
		fields := []string{
			locale.Pending, locale.Invalid, locale.Forbidden, locale.Unavailable, locale.Failed,
			locale.NetworkFailed, locale.Open, locale.AuthenticationTitle, locale.AuthenticationDescription,
			locale.AuthenticationUnavailable, locale.PairingScriptRequired, locale.TokenLabel,
			locale.TokenPlaceholder, locale.TokenPlaceholderFallbackURL, locale.TokenHint, locale.TokenInvalid,
			locale.TokenFailed, locale.TokenSubmit, locale.TokenPending,
		}
		for _, value := range fields {
			if value == "" {
				t.Fatalf("empty locale value in %+v", locale)
			}
		}
	}
	if LoginLocalesValue.En.AuthenticationTitle == LoginLocalesValue.Zh.AuthenticationTitle {
		t.Fatal("locales are not distinct")
	}
}
