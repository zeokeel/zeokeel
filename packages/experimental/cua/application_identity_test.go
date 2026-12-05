// Port of DSH packages/experimental/cua/tests/application-identity.spec.ts.

package cua

import (
	"encoding/json"
	"strings"
	"testing"
)

type attrRecord struct{ attributes ApplicationAttributes }

func (r attrRecord) attributesOf() ApplicationAttributes { return r.attributes }

func attrs(pairs ...any) ApplicationAttributes {
	out := newOrderedMap[[]string]()
	for i := 0; i+1 < len(pairs); i += 2 {
		out.Set(pairs[i].(string), pairs[i+1].([]string))
	}
	return out
}

func attrsJSON(t *testing.T, a ApplicationAttributes) string {
	raw, err := json.Marshal(a)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

var (
	idA = CuaApplicationId(strings.Repeat("a", 64))
	idB = CuaApplicationId(strings.Repeat("b", 64))
	idC = CuaApplicationId(strings.Repeat("c", 64))
)

func TestApplicationIdentitySingleKeyWithoutAttributes(t *testing.T) {
	if got := attrsJSON(t, applicationAttributesOf(ApplicationIdentity{ID: idA})); got != `{"cua.id":["`+string(idA)+`"]}` {
		t.Fatal(got)
	}
	apps := newOrderedMap[attrRecord]()
	apps.Set(string(idA), attrRecord{})
	if got := matchingApplications(apps, ApplicationIdentity{ID: idA}); len(got) != 1 || got[0].ID != idA {
		t.Fatalf("%v", got)
	}
	if got := matchingApplications(apps, ApplicationIdentity{ID: idB}); len(got) != 0 {
		t.Fatalf("%v", got)
	}
}

func TestApplicationIdentityConnectingRecordAfterUnmatched(t *testing.T) {
	apps := newOrderedMap[attrRecord]()
	apps.Set(string(idA), attrRecord{attrs("path", []string{"A"})})
	apps.Set(string(idB), attrRecord{attrs("aumid", []string{"B"}, "path", []string{"A"})})
	apps.Set(string(idC), attrRecord{attrs("other", []string{"B"})})
	var ids []CuaApplicationId
	for _, m := range matchingApplications(apps, ApplicationIdentity{ID: idC, Attributes: attrs("aumid", []string{"B"})}) {
		ids = append(ids, m.ID)
	}
	if len(ids) != 3 || ids[0] != idB || ids[1] != idC || ids[2] != idA {
		t.Fatalf("%v", ids)
	}
	got := attrsJSON(t, applicationAttributesOf(
		ApplicationIdentity{ID: idA, Attributes: attrs("path", []string{"A", "A"})},
		ApplicationIdentity{ID: idB, Attributes: attrs("path", []string{"B"})}))
	if want := `{"path":["A","B"],"cua.id":["` + string(idA) + `","` + string(idB) + `"]}`; got != want {
		t.Fatalf("%s != %s", got, want)
	}
}
