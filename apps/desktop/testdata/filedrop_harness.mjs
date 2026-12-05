// Executes the shell's injected file-drop bridge against a minimal DOM and
// reports what a page listener observed.
//
// The bridge is the shipped asset (apps/desktop/assets/zeokeel-file-drop.js);
// this harness only supplies the DOM surface it touches — window event
// dispatch, addEventListener, CustomEvent (and the legacy initializer), plus the
// `window._wails` object the Wails framework calls — so the assertion is about
// the real script, not a copy. Usage: node filedrop_harness.mjs <bridge> [legacy]

import { readFile } from 'node:fs/promises'

const [, , bridgePath, mode] = process.argv
const legacy = mode === 'legacy'
const source = await readFile(bridgePath, 'utf8')

const listeners = new Map()
function listen(name, listener) {
  const list = listeners.get(name) ?? []
  list.push(listener)
  listeners.set(name, list)
}

if (legacy) {
  // Older WebKitGTK: no CustomEvent constructor, only the initializer form.
  globalThis.CustomEvent = class LegacyCustomEvent {
    constructor() { throw new TypeError('CustomEvent is not a constructor') }
  }
  globalThis.document = {
    createEvent() {
      return {
        initCustomEvent(type, bubbles, cancelable, detail) {
          this.type = type
          this.detail = detail
          this.bubbles = bubbles
          this.usedLegacyInitializer = true
        },
      }
    },
  }
} else {
  globalThis.CustomEvent = class CustomEvent {
    constructor(type, init = {}) {
      this.type = type
      this.detail = init.detail
      this.bubbles = init.bubbles === true
    }
  }
  globalThis.document = { createEvent() { throw new Error('the constructor path must be used') } }
}

globalThis.window = {
  addEventListener(name, listener) { listen(name, listener) },
  dispatchEvent(event) {
    for (const listener of listeners.get(event.type) ?? []) listener(event)
    return true
  },
}

// A previous application dispatcher, as a full Wails runtime installs; the
// bridge must forward to it instead of replacing it.
let previousCalls = 0
window._wails = { dispatchWailsEvent() { previousCalls += 1 }, invoke() {} }
const invoke = window._wails.invoke

new Function(source)()

// The consumer the assertion is about: a page listener for the DOM event.
const received = []
window.addEventListener('zeokeel:file-drop', (event) => { received.push(event.detail) })

const dispatch = window._wails.dispatchWailsEvent
dispatch({
  name: 'zeokeel:file-drop',
  data: [
    { path: '/data/zeokeel/a.txt', name: 'a.txt' },
    { path: '/data/zeokeel/sub/b.txt' },
    { path: '' },
    null,
    'nonsense',
    { name: 'no-path.txt' },
  ],
})
dispatch({ name: 'unrelated', data: [{ path: '/tmp/ignored.txt' }] })
dispatch({ name: 'zeokeel:file-drop' })
dispatch({ name: 'zeokeel:file-drop', data: [{ path: '/tmp/c.txt', name: 'c.txt' }] })

process.stdout.write(JSON.stringify({
  received,
  previousCalls,
  invokePreserved: window._wails.invoke === invoke,
  bridgeInstalled: typeof window._wails.dispatchWailsEvent === 'function',
}))