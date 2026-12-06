// Product identity of the Wails desktop shell (DSH apps/desktop/src/main.ts
// uses Electron's `app.name`, `app.getVersion()`, and the `dsh` URL scheme).
//
// HANDOFF D15: the shell's own strings, scheme, and identifiers are ZeoKeel
// branded; strings that are part of the wire protocol (the
// `dsh-desktop-session` cookie, `dsh-auth-*` cookies, `dsh-resource://`
// addresses, the frontend's DSH globals) keep their DSH spelling.

package main

// ProductName is the user-facing product name.
const ProductName = "ZeoKeel"

// ProductVersion is the shell version reported by the About box and used by
// the update check. It is independent of the bundled DSH frontend version
// (`frontend/package.json`).
const ProductVersion = "0.7.2"

// ApplicationID is the single-instance identity and the desktop file / app id
// (DSH scopes its lock to Electron's userData directory).
const ApplicationID = "com.zeokeel.ZeoKeel"

// Scheme is the deep-link URL scheme (DSH: `dsh`).
const Scheme = "zeokeel"

// DeepLinkOpen is the one deep link the shell acts on (DSH `dsh://open`).
const DeepLinkOpen = Scheme + "://open"

// UpdateOwner and UpdateRepo are the GitHub Releases source (HANDOFF D16:
// updates come from GitHub Releases, never from a DeepSeek update service).
const (
	UpdateOwner = "zeokeel"
	UpdateRepo  = "zeokeel"
)

// DefaultUpdateAPI is the GitHub Releases API root. The check is HTTPS-only and
// injectable so tests never reach the network.
const DefaultUpdateAPI = "https://api.github.com"
