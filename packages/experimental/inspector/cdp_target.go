// Port of DSH packages/experimental/inspector/src/worker/cdp/target.ts.
//
// Minimal page-target CDP methods required to expose the synthetic Host frame
// to the DevTools frontend.

package inspector

import (
	sessionformat "github.com/zeokeel/zeokeel/packages/session/session-format"
)

// CdpMethodNotHandled is the sentinel distinguishing an unowned method from an
// owned method that answers.
const CdpMethodNotHandled = "\x00not-handled"

// CdpTargetDescriptor is the synthetic page-target identity used by discovery
// and scaffold responses.
type CdpTargetDescriptor struct {
	// TargetID is the synthetic target identity.
	TargetID string
	// Title is the target title shown by DevTools.
	Title string
}

// HandleScaffold handles one Worker-local identity or page scaffold method.
func HandleScaffold(request CdpRequest, target CdpTargetDescriptor) (result *sessionformat.Object, handled bool) {
	frame := func() *sessionformat.Object {
		return sessionformat.NewObject(
			"id", "dsh-inspector-host-frame",
			"loaderId", "dsh-inspector-loader",
			"url", "dsh://host",
			"domainAndRegistry", "",
			"securityOrigin", "dsh://host",
			"mimeType", "text/html",
			"secureContextType", "Secure",
			"crossOriginIsolatedContextType", "NotIsolated",
			"gatedAPIFeatures", []sessionformat.Value{},
		)
	}
	switch request.Method {
	case "Page.enable", "Page.disable", "Page.setLifecycleEventsEnabled",
		"Target.setDiscoverTargets", "Target.setAutoAttach", "Log.enable", "Log.disable",
		"Console.enable", "Console.disable":
		return sessionformat.NewObject(), true
	case "Page.getFrameTree":
		return sessionformat.NewObject("frameTree",
			sessionformat.NewObject("frame", frame(), "childFrames", []sessionformat.Value{})), true
	case "Page.getResourceTree":
		return sessionformat.NewObject("frameTree",
			sessionformat.NewObject("frame", frame(), "resources", []sessionformat.Value{})), true
	case "Page.getNavigationHistory":
		url := "dsh://host"
		return sessionformat.NewObject(
			"currentIndex", float64(0),
			"entries", []sessionformat.Value{sessionformat.NewObject(
				"id", float64(1), "url", url, "userTypedURL", url, "title", target.Title, "transitionType", "typed",
			)},
		), true
	case "Target.getTargetInfo":
		return sessionformat.NewObject("targetInfo", sessionformat.NewObject(
			"targetId", target.TargetID,
			"type", "page",
			"title", target.Title,
			"url", "dsh://host",
			"attached", true,
			"canAccessOpener", false,
		)), true
	case "Browser.getVersion":
		return sessionformat.NewObject(
			"protocolVersion", "1.3",
			"product", "dsh-experimental-inspector/0",
			"revision", "@experimental",
			"userAgent", "dsh-experimental-inspector",
			// DSH reports `process.versions.v8`. The Go host has no V8, so the
			// field is empty (PARITY 偏差: no JS engine in the Host realm).
			"jsVersion", "",
		), true
	default:
		return nil, false
	}
}
