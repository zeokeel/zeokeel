// ZeoKeel brand overlay: the page half of native file drops.
//
// DSH's renderer receives real `File` objects from Chromium's DOM drop event and
// asks the Electron main process for the Host-local path of the dropped
// resource (apps/desktop/src/file-drag.ts). Wails' WebView reports a native drop
// to the Go side instead, so the shell validates the paths and emits the
// `zeokeel:file-drop` application event. Nothing in the DSH frontend package
// can listen for a Wails event, and the DSH package must stay byte-identical
// (PLAN.md §0, HANDOFF D15), so the brand overlay injects this bridge into the
// head of the index document the shell serves.
//
// The bridge is an external classic script served from the shell's own origin:
// no inline code, and nothing beyond 'self' to authorize in a
// Content-Security-Policy — the same shape DSH uses for its own index
// injections (`script-src` rows render as `<script src="...">`, not inline
// text).
//
// Contract with the shell (apps/desktop/filedrop.go):
//
//	window event  zeokeel:file-drop
//	detail        { files: [{ path: '/abs/path', name: 'path' }, ...] }
//
// The shell has already rejected non-absolute paths, URLs, and duplicates, so
// the bridge only drops entries that cannot be files and fills a missing name
// from the path.
(function () {
  'use strict';
  var NAME = 'zeokeel:file-drop';

  function baseName(path) {
    var parts = String(path).split('/');
    var tail = parts[parts.length - 1];
    parts = tail.split('\\');
    return parts[parts.length - 1] || String(path);
  }

  // normalize keeps the shape the shell validated: an absolute path plus the
  // base name the page shows.
  function normalize(data) {
    if (!Array.isArray(data)) return [];
    var files = [];
    for (var i = 0; i < data.length; i++) {
      var entry = data[i];
      if (!entry || typeof entry.path !== 'string' || entry.path === '') continue;
      var name = (typeof entry.name === 'string' && entry.name !== '') ? entry.name : baseName(entry.path);
      files.push({ path: entry.path, name: name });
    }
    return files;
  }

  function dispatch(files) {
    var detail = { files: files };
    var event;
    try {
      event = new CustomEvent(NAME, { detail: detail, bubbles: true, cancelable: false });
    } catch (_missingConstructor) {
      // Some WebView engines (older WebKitGTK) only offer the legacy
      // initializer; it produces the same event.
      event = document.createEvent('CustomEvent');
      event.initCustomEvent(NAME, true, false, detail);
    }
    window.dispatchEvent(event);
  }

  var wails = window._wails = window._wails || {};
  var previous = wails.dispatchWailsEvent;
  wails.dispatchWailsEvent = function (event) {
    if (typeof previous === 'function') {
      try { previous(event); } catch (_runtimeFailure) { /* a runtime failure must not swallow the drop */ }
    }
    if (!event || event.name !== NAME) return;
    var files = normalize(event.data);
    // The shell never emits an empty drop; a page listener should not have to
    // filter one out either.
    if (files.length === 0) return;
    dispatch(files);
  };
})();