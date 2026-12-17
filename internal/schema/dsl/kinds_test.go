package dsl

import "testing"

func TestKindPrefixes(t *testing.T) {
	want := map[Kind]string{KindApplication: "app_", KindObject: "obj_", KindRole: "rol_", KindWorkflow: "flw_",
		KindApproval: "apv_", KindAction: "act_", KindScript: "scr_", KindForm: "frm_", KindView: "viw_",
		KindNavigation: "nav_", KindPrompt: "prm_", KindConnector: "con_",
		KindPosting: "pst_", KindConversion: "cnv_",
		KindInbound: "inb_", KindPublicForm: "pbf_", KindPrintTemplate: "prt_"}
	if len(AllKinds) != len(want) {
		t.Fatal("kind 数量")
	}
	for k, p := range want {
		if k.IDPrefix() != p || !k.Known() {
			t.Errorf("%s: %q", k, k.IDPrefix())
		}
	}
	if Kind("Foo").Known() {
		t.Error("未知 kind")
	}
	if !KindApplication.Singleton() || !KindNavigation.Singleton() || KindObject.Singleton() {
		t.Error("Singleton")
	}
}
