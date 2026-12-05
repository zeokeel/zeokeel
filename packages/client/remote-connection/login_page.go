// Port of DSH packages/client/remote-connection/src/login-page.ts.
//
// Remote-owned anonymous login document, without Client boot data.
//
// DSH builds the document's script by serializing two browser functions with
// `Function.prototype.toString()`; Go has no equivalent, so the same source
// text is embedded verbatim below (see PARITY.md, deviation 5).

package remoteconnection

import (
	"bytes"
	"encoding/json"
	"strings"
)

// AuthenticationPageOptions are the public capabilities shown by the
// anonymous login page.
type AuthenticationPageOptions struct {
	// TokenLoginEnabled reports whether the default Token provider has
	// published its login entry.
	TokenLoginEnabled bool
	// PairingEnabled reports whether the Remote provider accepts
	// device-pairing requests.
	PairingEnabled bool
}

const pageStyle = `
:root{color-scheme:light dark;font-family:var(--dsw-font-family,-apple-system,BlinkMacSystemFont,'Segoe UI','PingFang SC','Hiragino Sans GB','Microsoft YaHei','Helvetica Neue',Helvetica,Arial,sans-serif);-webkit-font-smoothing:antialiased;-moz-osx-font-smoothing:grayscale;background:light-dark(#fafafa,#171717);color:light-dark(#222,#eee)}
body{margin:0;min-height:100dvh}
.page{display:flex;align-items:center;justify-content:center;box-sizing:border-box;min-height:100dvh;padding:max(24px,env(safe-area-inset-top)) max(16px,env(safe-area-inset-right)) max(24px,env(safe-area-inset-bottom)) max(16px,env(safe-area-inset-left))}
.card{display:flex;flex-direction:column;gap:12px;box-sizing:border-box;min-width:0;width:100%;max-width:360px}
.methods{display:grid;gap:24px}
.card:not(:has(.methods)),.methods>*{box-sizing:border-box;min-width:0;padding:24px;border:.5px solid color-mix(in srgb,currentColor 16%,transparent);border-radius:var(--dsw-radius-lg,12px);background:light-dark(#fff,#232324)}
h1{margin:0;font-size:20px;line-height:1.3;font-weight:500}
p{margin:0;font-size:14px;line-height:1.5;overflow-wrap:anywhere}
.description,.hint{color:color-mix(in srgb,currentColor 72%,transparent)}
form{display:flex;flex-direction:column;gap:12px;min-width:0}
form h2{margin:0;font-size:14px;line-height:1.5;font-weight:500}
form label{font:inherit;color:inherit}
input,button{box-sizing:border-box;min-width:0;min-height:44px;padding:8px 12px;font:inherit;font-size:14px;line-height:1.5;border-radius:8px}
input{width:100%;line-height:22px;color:inherit;background:light-dark(#fafafa,#1b1b1c);border:.5px solid color-mix(in srgb,currentColor 16%,transparent);outline:none}
input::placeholder{color:var(--dsw-alias-label-caption,light-dark(#adb2b8,#81858c));opacity:1}
input:focus{border-color:var(--dsw-alias-state-business-primary,light-dark(#4176e6,#7aaaff))}
input[aria-invalid='true']{border:1px solid light-dark(#ec1313,#f25a5a)}
.error{font-size:13px;line-height:1.5;color:light-dark(#ec1313,#f25a5a)}
.error:empty{display:none}
.notice{display:flex;flex-direction:column;gap:8px;padding:12px;border:.5px solid color-mix(in srgb,currentColor 16%,transparent);border-radius:8px;background:light-dark(#f5f5f5,#2a2a2b)}
.notice[hidden]{display:none}
.notice[data-state="error"]{color:light-dark(#a10c0c,#ffb3b3);border-color:light-dark(#f5b5b5,#8c3030);background:light-dark(#fff3f3,#381e1e)}
.notice a{padding:0;font-size:13px}
button{cursor:pointer;font-weight:500;color:light-dark(#fff,#222);background:light-dark(#222,#eee);border:0}
button:disabled{cursor:wait;opacity:.6}
a{color:inherit;text-underline-offset:3px;padding:8px 0;font-size:14px;line-height:1.5}
button:focus-visible,a:focus-visible{outline:2px solid currentColor;outline-offset:2px}
@media(hover:hover){button:not(:disabled):hover{background:light-dark(#3c3c3d,#d4d4d4)}}
@media(pointer:coarse){input{font-size:16px;line-height:24px}}
`

// enterAuthenticationPageScript is the serialized `enterAuthenticationPage`
// body: it submits a Token through its own HTTP exchange without starting
// Client plugins.
const enterAuthenticationPageScript = `function enterAuthenticationPage(locales, exchangeQr = enterBrowser) {
  const language = navigator.language.toLowerCase().startsWith('zh') ? 'zh' : 'en'
  const t = locales[language]
  document.documentElement.lang = language
  document.title = t.authenticationTitle
  const title = document.getElementById('title')
  title.textContent = t.authenticationTitle
  const form = document.getElementById('token-form')
  const description = document.getElementById('description')
  description.textContent = form === null && document.querySelector('dsh-device-pairing') === null
    ? t.authenticationUnavailable : t.authenticationDescription
  const clean = new URL(location.href)
  clean.searchParams.delete('token')
  history.replaceState(null, '', clean)
  if (form !== null) {
    const input = document.getElementById('token')
    const error = document.getElementById('token-error')
    const submit = document.getElementById('token-submit')
    const label = document.getElementById('token-label')
    const hint = document.getElementById('token-hint')
    label.textContent = t.tokenLabel
    input.placeholder = t.tokenPlaceholder.replace('{url}', () => clean.origin + clean.pathname)
    hint.textContent = t.tokenHint
    submit.textContent = t.tokenSubmit
    input.addEventListener('input', () => {
      input.removeAttribute('aria-invalid')
      error.textContent = ''
    })
    let pending
    form.addEventListener('submit', (event) => {
      event.preventDefault()
      if (pending !== undefined) return
      let token = input.value.trim()
      if (!/^[A-Za-z0-9_-]{43}$/.test(token)) {
        try {
          const values = new URL(token).searchParams.getAll('token')
          token = values.length === 1 ? values.join('') : ''
        } catch (_invalidUrl) {
          // A pasted value that is neither a Token nor a URL cannot start an exchange.
          token = ''
        }
      }
      if (!/^[A-Za-z0-9_-]{43}$/.test(token)) {
        error.textContent = t.tokenInvalid
        input.setAttribute('aria-invalid', 'true')
        return
      }
      const target = new URL(form.action)
      target.searchParams.set('token', token)
      const lifetime = new AbortController()
      const abort = lifetime.abort.bind(lifetime, undefined)
      window.addEventListener('pagehide', abort, { once: true })
      pending = lifetime
      submit.disabled = true
      submit.textContent = t.tokenPending
      form.setAttribute('aria-busy', 'true')
      error.textContent = ''
      input.removeAttribute('aria-invalid')
      void fetch(target.href, {
        method: 'GET', credentials: 'same-origin', cache: 'no-store', redirect: 'follow', signal: lifetime.signal,
      }).then((response) => {
        if (lifetime.signal.aborted) return
        if (response.status === 200) location.replace('./')
        else {
          error.textContent = response.status === 401 ? t.tokenInvalid : t.tokenFailed
          if (response.status === 401) input.setAttribute('aria-invalid', 'true')
        }
      }).catch(() => {
        if (!lifetime.signal.aborted) error.textContent = t.tokenFailed
      }).finally(() => {
        window.removeEventListener('pagehide', abort)
        pending = undefined
        submit.disabled = false
        submit.textContent = t.tokenSubmit
        form.removeAttribute('aria-busy')
      })
    })
  }
  exchangeQr(locales)
}`

// enterBrowserScript is the serialized `enterBrowser`: it exchanges an
// invitation fragment while retaining the ordinary sign-in choices.
const enterBrowserScript = `function enterBrowser(locales) {
  const current = new URL(location.href)
  const token = current.hash.slice(1)
  if (current.searchParams.get('login') !== 'qr' && token.length === 0) return
  const clean = new URL(current.pathname, current)
  history.replaceState(null, '', clean)
  const target = new URL(clean)
  target.searchParams.set('login', 'qr')
  const t = locales[document.documentElement.lang === 'zh' ? 'zh' : 'en']
  const notice = document.getElementById('qr-notice')
  const status = document.getElementById('status')
  const open = document.getElementById('open')
  notice.hidden = false
  open.textContent = t.open
  // Object methods keep Host-side name helpers out of the serialized browser script.
  const { showError } = {
    showError(message, checkApp = false) {
      status.textContent = message
      status.setAttribute('role', 'alert')
      notice.dataset.state = 'error'
      open.hidden = !checkApp
    },
  }
  if (!/^[A-Za-z0-9_-]{43}$/.test(token)) {
    showError(t.invalid)
    return
  }
  status.textContent = t.pending
  const lifetime = new AbortController()
  const abort = lifetime.abort.bind(lifetime, undefined)
  window.addEventListener('pagehide', abort, { once: true })
  void fetch(target.pathname + target.search, {
    method: 'POST',
    credentials: 'same-origin',
    cache: 'no-store',
    redirect: 'error',
    headers: { 'content-type': 'text/plain' },
    body: token,
    signal: lifetime.signal,
  }).then((response) => {
    if (lifetime.signal.aborted) return
    switch (response.status) {
      case 204: location.replace('./'); break
      case 410: showError(t.invalid); break
      case 403: showError(t.forbidden); break
      case 503: showError(t.unavailable); break
      default: showError(t.failed)
    }
  }).catch(() => {
    // A lost response may follow a successful single-use exchange; the app link checks that outcome.
    if (!lifetime.signal.aborted) showError(t.networkFailed, true)
  }).finally(() => { window.removeEventListener('pagehide', abort) })
}`

// ScriptJSON is DSH's `scriptJson`: JSON.stringify with every `<` escaped so
// the dictionary cannot close its script element. JSON.stringify escapes no
// other character, so the encoder must not HTML-escape `>` or `&` either.
func ScriptJSON(value any) (string, error) {
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		return "", err
	}
	return strings.ReplaceAll(strings.TrimSuffix(buffer.String(), "\n"), "<", `\u003c`), nil
}

// documentHTML assembles the anonymous document.
func documentHTML(title, content, script string, pairingEnabled bool) string {
	pairing := ""
	if pairingEnabled {
		pairing = `<script defer src="./pairing/client.js"></script>`
	}
	return `<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1"><meta name="referrer" content="no-referrer"><meta name="robots" content="noindex"><title>` +
		title + `</title><style>` + pageStyle + `</style></head><body><main class="page"><section class="card" aria-labelledby="title">` +
		content + `</section></main><script>` + script + `</script>` + pairing + `</body></html>`
}

// RenderAuthenticationPage renders Remote's root login page, without a Token
// value or private boot data.
func RenderAuthenticationPage(options AuthenticationPageOptions) string {
	t := LoginLocalesValue.En
	placeholder := strings.Replace(t.TokenPlaceholder, "{url}", t.TokenPlaceholderFallbackURL, 1)
	tokenForm := ""
	if options.TokenLoginEnabled {
		tokenForm = `<form id="token-form" action="./" method="get" aria-labelledby="token-title"><h2 id="token-title"><label id="token-label" for="token">` +
			t.TokenLabel + `</label></h2><p id="token-hint" class="hint">` + t.TokenHint +
			`</p><input id="token" type="password" name="token" placeholder="` + placeholder +
			`" required autocomplete="off" autocapitalize="off" autocorrect="off" spellcheck="false" aria-describedby="token-hint token-error"><p id="token-error" class="error" role="alert"></p><button id="token-submit" type="submit">` +
			t.TokenSubmit + `</button></form>`
	}
	pairing := ""
	if options.PairingEnabled {
		pairing = `<dsh-device-pairing><noscript><p>` + t.PairingScriptRequired + `</p></noscript></dsh-device-pairing>`
	}
	methods := ""
	if tokenForm != "" || pairing != "" {
		methods = `<div class="methods">` + tokenForm + pairing + `</div>`
	}
	description := t.AuthenticationDescription
	if !options.TokenLoginEnabled && !options.PairingEnabled {
		description = t.AuthenticationUnavailable
	}
	content := `<h1 id="title">` + t.AuthenticationTitle + `</h1><p id="description" class="description">` + description +
		`</p><div id="qr-notice" class="notice" hidden><p id="status" role="status"></p><a id="open" href="./" hidden>` + t.Open +
		`</a></div>` + methods
	locales, err := ScriptJSON(LoginLocalesValue)
	if err != nil {
		locales = "{}"
	}
	script := "(" + enterAuthenticationPageScript + ")(" + locales + ",(" + enterBrowserScript + "))"
	return documentHTML(t.AuthenticationTitle, content, script, options.PairingEnabled)
}
