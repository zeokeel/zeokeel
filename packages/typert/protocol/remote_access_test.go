// Port of the host-relevant cases of DSH
// packages/typert/protocol/tests/remote-access.spec.ts: the identity-less
// `global` resource and one identity per declared kind. The decorator cases
// (`@Remote resources`, `@RemoteScope resources`) exercise TypeScript
// decoration and have no Go counterpart; see PARITY.md.

package protocol

import (
	"encoding/json"
	"testing"
)

func TestPrincipalOfNonOwner(t *testing.T) {
	if PrincipalOf(invocation{peer{Principal{Kind: "guest"}}}) == nil {
		t.Fatal("non-owner caller")
	}
	if PrincipalOf(nil) != nil || PrincipalOf(invocation{peer{OwnerPrincipal()}}) != nil {
		t.Fatal("owner and in-process code record nothing")
	}
}

func TestRemoteAccessResources(t *testing.T) {
	if GlobalResourceKind != "global" {
		t.Fatalf("global kind %q", GlobalResourceKind)
	}
	global := RemoteAccessResource{Kind: GlobalResourceKind}
	encoded, err := json.Marshal(global)
	if err != nil || string(encoded) != `{"kind":"global"}` {
		t.Fatalf("%s %v", encoded, err)
	}
	scoped := RemoteAccessResource{Kind: "session", ID: "s1"}
	encoded, err = json.Marshal(scoped)
	if err != nil || string(encoded) != `{"kind":"session","id":"s1"}` {
		t.Fatalf("%s %v", encoded, err)
	}
}
