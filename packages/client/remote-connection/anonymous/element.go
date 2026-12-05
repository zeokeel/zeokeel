// Port of DSH packages/client/remote-connection/src/anonymous/element.ts.
//
// Native element whose request state belongs to its connected document
// lifetime. DSH serializes the function with `Function.prototype.toString()`;
// the source text below is that serialized body (see PARITY.md, deviation 5).

package anonymous

// DefinePairingElementScript is the serialized `definePairingElement`: it
// defines the anonymous element from explicitly supplied browser code and
// public data, so no runtime dependency escapes its parameters.
const DefinePairingElementScript = `function definePairingElement(mount, locales, labels, css, recovery) {
  const styles = Object.fromEntries(['pairing', 'panel', 'title', 'hint', 'message', 'countdown', 'code', 'feedback', 'button', 'primary']
    .map(name => [name, 'dsh-device-pairing-' + name]))

  return ((Element) => {
    customElements.define('dsh-device-pairing', Element)
    return Element
  })(class extends HTMLElement {
    dispose

    // Mount once per connection; reconnection starts without a retained credential.
    connectedCallback() {
      if (this.dispose !== undefined) return
      const view = this.ownerDocument.defaultView
      if (view === null) return
      const language = view.navigator.language.toLowerCase()
      const t = language.startsWith('zh') ? locales.zh : locales.en
      const label = labels[language.replace(/-.*/, '')] ?? labels.en
      this.dispose = mount(this, styles, t, label, {
        request: view.fetch.bind(view), navigate(url) { view.location.href = url },
      }, recovery)
      const style = this.ownerDocument.createElement('style')
      style.textContent = css
      this.prepend(style)
    }

    // Release listeners, timers and requests when the method leaves the document.
    disconnectedCallback() {
      this.dispose?.()
      this.dispose = undefined
      this.replaceChildren()
    }
  })
}`
