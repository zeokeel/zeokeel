// Port of the factory cases of DSH
// packages/typert/protocol/tests/remote-info.spec.ts that describe the
// assembled descriptors. The named-input parsers, lazy projections and
// `invoke()` facade are the generated Client face (`input()`/`invoke()`), which
// Go has no counterpart for; see PARITY.md.

package protocol

import "testing"

func strictCodec() Codec {
	return Codec{Mode: CodecStrict, TypeSymbol: "T", Create: func() Schema {
		return SchemaFunc(func(value any) (any, error) { return value, nil })
	}}
}

func TestRemoteInfoAssemblesDescriptors(t *testing.T) {
	codec := strictCodec()
	info := CreateTypertRemoteInfo(RemoteSpec{Package: "@fixture/goals", Methods: map[string]RemoteMethodSpec{
		"goals/set": {
			InvocationDescriptor: InvocationDescriptor{Service: "goals", Result: codec, Description: "Set."},
			Parameters: []RemoteParameterSpec{
				{InvocationParameterDescriptor: InvocationParameterDescriptor{Name: "agent", Wire: "agentId", Source: SourceLookup, Lookup: "agent", Codec: codec}},
				{InvocationParameterDescriptor: InvocationParameterDescriptor{Name: "label", Source: SourceJSON, AcceptsUndefined: true, Codec: codec}, StrictCodec: codec},
			},
		},
		"goals/catalog": {
			InvocationDescriptor: InvocationDescriptor{Service: "goals", Result: codec},
		},
	}})
	if info.Package != "@fixture/goals" || len(info.Descriptors) != 2 || len(info.Methods) != 2 {
		t.Fatalf("%+v", info)
	}
	set := info.Methods["goals/set"]
	if set == nil || set.ID != "@fixture/goals#goals/set" || set.Namespace != "goals" || set.Method != "set" ||
		set.Endpoint() != "goals/set" || set.Service != "goals" || set.Description != "Set." {
		t.Fatalf("%+v", set)
	}
	if set.Invocation.Kind != ReceiverDirect || set.Result.Mode != CodecStrict {
		t.Fatalf("%+v", set)
	}
	if parameters := set.Parameters; len(parameters) != 2 ||
		parameters[0].Wire != "agentId" || parameters[0].Source != SourceLookup || parameters[0].Lookup != "agent" ||
		parameters[1].Wire != "label" || !parameters[1].AcceptsUndefined {
		t.Fatalf("%+v", set.Parameters)
	}
	if !IsTypertRemoteMethod(set) || !IsTypertRemoteMethod(info.Methods["goals/catalog"]) {
		t.Fatal("generated direct methods")
	}
}

func TestRemoteInfoKeepsOnlyDirectMethods(t *testing.T) {
	codec := strictCodec()
	info := CreateTypertRemoteInfo(RemoteSpec{Package: "@fixture/goals", Methods: map[string]RemoteMethodSpec{
		"goals/stream": {
			InvocationDescriptor: InvocationDescriptor{Service: "goals", Result: codec, Mode: ModeStream,
				Uplink: &InvocationUplink{Codec: codec}, Cancellation: &InvocationCancellation{Parameter: "signal"}},
		},
		"agents/run": {
			InvocationDescriptor: InvocationDescriptor{Service: "goals", Result: codec,
				Invocation: InvocationReceiver{Kind: ReceiverContext, Context: "agent", Wire: "agentId", Codec: codec}},
		},
	}})
	if len(info.Descriptors) != 2 || len(info.Methods) != 1 {
		t.Fatalf("methods index only direct descriptors: %+v", info.Methods)
	}
	if info.Methods["goals/stream"] == nil {
		t.Fatal("stream direct method")
	}
	if info.Methods["agents/run"] != nil {
		t.Fatal("a Context receiver is not a generated method")
	}
	for _, descriptor := range info.Descriptors {
		if descriptor.Method == "run" && IsTypertRemoteMethod(descriptor) {
			t.Fatal("a Context receiver is not a generated method")
		}
	}
	srcJSON := InvocationDescriptor{Invocation: InvocationReceiver{Kind: ReceiverDirect}, Result: Codec{Mode: CodecSrcJSON}}
	if IsTypertRemoteMethod(&srcJSON) {
		t.Fatal("a src-json result is not a generated method")
	}
	if IsTypertRemoteMethod(nil) {
		t.Fatal("nil descriptor")
	}
}
