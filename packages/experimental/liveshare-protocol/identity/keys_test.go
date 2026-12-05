// Port of DSH packages/experimental/liveshare-protocol/tests/identity.spec.ts.

package identity

import "testing"

func actorFixture() IdentityActor {
	return IdentityActor{
		IdentityTriple: IdentityTriple{ProviderID: "example", TenantID: "tenant/a", SubjectID: "user:one"},
		DisplayName:    "Alice",
	}
}

func TestIdentityKeyOfDerivesOneStableEncodedKey(t *testing.T) {
	actor := actorFixture()
	if got := IdentityKeyOf(actor.IdentityTriple); got != "example:tenant%2Fa:user%3Aone" {
		t.Fatalf("key = %q", got)
	}
	// The display name is presentation data: it never reaches the key.
	if IdentityKeyOf(actor.IdentityTriple) != IdentityKeyOf(IdentityTriple{
		ProviderID: actor.ProviderID, TenantID: actor.TenantID, SubjectID: actor.SubjectID,
	}) {
		t.Fatal("key depends on the display name")
	}
	parsed, ok := IdentityFromKey(IdentityKeyOf(actor.IdentityTriple))
	if !ok || parsed != actor.IdentityTriple {
		t.Fatalf("parsed = %+v %v", parsed, ok)
	}
	if _, ok := IdentityFromKey("example:only-two"); ok {
		t.Fatal("two-segment key accepted")
	}
	if _, ok := IdentityFromKey("example:%E0%A4%A:user"); ok {
		t.Fatal("invalid escape accepted")
	}
	// The key codec reads the triple it is given: a caller that skips
	// normalization can build a key whose empty tenant its own parser refuses.
	unnormalized := IdentityTriple{ProviderID: "example", TenantID: "", SubjectID: "user"}
	if got := IdentityKeyOf(unnormalized); got != "example::user" {
		t.Fatalf("key = %q", got)
	}
	if _, ok := IdentityFromKey("example::user"); ok {
		t.Fatal("empty tenant key accepted")
	}
}

func TestNormalizeIdentityFillsThePlaceholderOnlyWhenNoTenantWasIssued(t *testing.T) {
	normalized, ok := NormalizeIdentity(IdentityTriple{ProviderID: "example", TenantID: "", SubjectID: "user"})
	if !ok || normalized.TenantID != TenantPlaceholder {
		t.Fatalf("normalized = %+v %v", normalized, ok)
	}
	given := IdentityTriple{ProviderID: "example", TenantID: "tenant-a", SubjectID: "user"}
	if normalized, ok := NormalizeIdentity(given); !ok || normalized != given {
		t.Fatalf("normalized = %+v %v", normalized, ok)
	}
	if _, ok := NormalizeIdentity(IdentityTriple{ProviderID: "", SubjectID: "user"}); ok {
		t.Fatal("empty provider accepted")
	}
	if _, ok := NormalizeIdentity(IdentityTriple{ProviderID: "example", SubjectID: ""}); ok {
		t.Fatal("empty subject accepted")
	}
	if _, ok := NormalizeIdentityWithTenant(IdentityTriple{ProviderID: "example", SubjectID: "user"}, ""); ok {
		t.Fatal("empty fallback accepted")
	}
	normalized, ok = NormalizeIdentityWithTenant(IdentityTriple{ProviderID: "example", SubjectID: "user"}, "tenant-b")
	if !ok || normalized.TenantID != "tenant-b" {
		t.Fatalf("normalized = %+v %v", normalized, ok)
	}
}

func TestRequireIdentityTenantRejectsAnEmptyTenant(t *testing.T) {
	given := IdentityTriple{ProviderID: "example", TenantID: "tenant-a", SubjectID: "user"}
	if identity, ok := RequireIdentityTenant(given); !ok || identity != given {
		t.Fatalf("identity = %+v %v", identity, ok)
	}
	for _, identity := range []IdentityTriple{
		{ProviderID: "example", TenantID: "", SubjectID: "user"},
		{ProviderID: "", TenantID: "tenant-a", SubjectID: "user"},
		{ProviderID: "example", TenantID: "tenant-a", SubjectID: ""},
	} {
		if _, ok := RequireIdentityTenant(identity); ok {
			t.Fatalf("identity accepted: %+v", identity)
		}
	}
}

// TestEncodeURIComponentMatchesJavaScript fixes the codec vectors the ACL keys
// depend on; the JavaScript encoder leaves exactly these characters alone.
func TestEncodeURIComponentMatchesJavaScript(t *testing.T) {
	cases := map[string]string{
		"example":   "example",
		"tenant/a":  "tenant%2Fa",
		"user:one":  "user%3Aone",
		"-_.!~*'()": "-_.!~*'()",
		"a b":       "a%20b",
		"é":         "%C3%A9",
		"":          "",
	}
	for input, want := range cases {
		if got := encodeURIComponent(input); got != want {
			t.Fatalf("encodeURIComponent(%q) = %q, want %q", input, got, want)
		}
		decoded, ok := decodeURIComponent(want)
		if !ok || decoded != input {
			t.Fatalf("decodeURIComponent(%q) = %q %v", want, decoded, ok)
		}
	}
	for _, invalid := range []string{"%", "%E0%A4%A", "%zz"} {
		if _, ok := decodeURIComponent(invalid); ok {
			t.Fatalf("decodeURIComponent(%q) accepted", invalid)
		}
	}
}
