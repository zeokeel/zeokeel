// Port of DSH packages/experimental/liveshare-protocol/tests/entrypoints.spec.ts
// and the served-script half of tests/viewer-carrier.client.spec.ts.
//
// The carrier's browser behavior (fetch interception, streams, refusal marking)
// is client code and stays in the shipped frontend; what the Host owns is the
// exact script text the Relay places first in the served page.

package liveshareprotocol

import (
	"strings"
	"testing"
)

func TestPackagePublishesTheSharedContracts(t *testing.T) {
	if ProtocolVersion != 1 {
		t.Fatalf("ProtocolVersion = %d", ProtocolVersion)
	}
	if IdentityKeyOf(IdentityTriple{ProviderID: "p", TenantID: "t", SubjectID: "s"}) != "p:t:s" {
		t.Fatal("identityKeyOf")
	}
	if triple, ok := IdentityFromKey("p:t:s"); !ok || triple != (IdentityTriple{ProviderID: "p", TenantID: "t", SubjectID: "s"}) {
		t.Fatalf("identityFromKey = %+v %v", triple, ok)
	}
	if _, ok := IdentityFromKey("p:t"); ok {
		t.Fatal("two-segment key accepted")
	}
	if _, ok := IdentityFromKey("p::s"); ok {
		t.Fatal("empty tenant key accepted")
	}
	if ViewerStateReachOf[ViewerStateOwnerOffline] != ReachRetryable || ViewerStateReachOf[ViewerStateShareStopped] != ReachTerminal {
		t.Fatal("viewer state reach")
	}
	if len(ViewerStateReachOf) != 7 {
		t.Fatalf("reach table = %v", ViewerStateReachOf)
	}
	for _, capability := range []string{"session-mode", "share-access-state", "unsupported-frame-refusal"} {
		found := false
		for _, offered := range Capabilities {
			if offered == capability {
				found = true
			}
		}
		if !found {
			t.Fatalf("capability %q missing", capability)
		}
	}
}

func TestViewerCarrierScriptAppliesTheCarrierToItsOptions(t *testing.T) {
	script := ViewerCarrierScript(ViewerCarrierOptions{
		ViewerPageTarget: ViewerPageTarget{BasePath: "/relay/base", ShareID: "share-1", SessionID: "session-1"},
		ReadTimeoutMS:    30_000,
	})
	if !strings.HasPrefix(script, "(function installViewerCarrier(options) {") {
		t.Fatalf("script head = %q", script[:60])
	}
	if !strings.HasSuffix(script, `)({"basePath":"/relay/base","shareId":"share-1","sessionId":"session-1","readTimeoutMs":30000});`) {
		t.Fatalf("script tail = %q", script[len(script)-130:])
	}
	// The embedded function text is the published build's own source, which
	// names every global the page installs.
	for _, marker := range []string{"__DSH_LIVESHARE_VIEWER__", "__DSH_TRANSPORT__", "stream-open", "stream-cancel"} {
		if !strings.Contains(script, marker) {
			t.Fatalf("script lacks %q", marker)
		}
	}
	if InstallViewerCarrierSource() != installViewerCarrierSource {
		t.Fatal("source accessor")
	}
}

func TestViewerCarrierScriptEscapesHTMLOpeners(t *testing.T) {
	// A share id or base path carrying `<` must not close the surrounding
	// script element; DSH escapes exactly that character.
	script := ViewerCarrierScript(ViewerCarrierOptions{
		ViewerPageTarget: ViewerPageTarget{BasePath: "/base", ShareID: "<share>", SessionID: "</script>"},
		ReadTimeoutMS:    1,
	})
	if strings.HasSuffix(script, "</script>") || strings.Contains(script, "<share>") {
		t.Fatalf("script = %q", script)
	}
	if !strings.Contains(script, `"shareId":"\u003cshare>"`) {
		t.Fatalf("script = %q", script)
	}
}
