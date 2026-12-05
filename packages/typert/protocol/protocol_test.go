package protocol

import (
	"context"
	"errors"
	"fmt"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"
)

type peer struct{ principal Principal }

func (p peer) ID() PeerID              { return "p" }
func (p peer) Ctx() cordis.Context     { return cordis.Context{} }
func (p peer) Principal() Principal    { return p.principal }
func (p peer) Signal() context.Context { return context.Background() }
func (p peer) Interactions() string    { return "answer" }
func (p peer) Dispose() error          { return nil }

type invocation struct{ peer PeerScope }

func (i invocation) RemotePeer() PeerScope { return i.peer }

func TestPrincipalOf(t *testing.T) {
	if PrincipalOf(nil) != nil {
		t.Fatal("trusted in-process code records no principal")
	}
	if PrincipalOf(invocation{peer{OwnerPrincipal()}}) != nil {
		t.Fatal("owner records no principal")
	}
	got := PrincipalOf(invocation{peer{Principal{Kind: "guest"}}})
	if got == nil || got.Kind != "guest" {
		t.Fatalf("got %v", got)
	}
}

func TestRemoteErrorOf(t *testing.T) {
	remote := NewRemoteError(CodeBadRequest, "nope", map[string]any{"issues": []any{}})
	wrapped := fmt.Errorf("outer: %w", remote)
	if RemoteErrorOf(wrapped) != remote || RemoteErrorOf(errors.New("x")) != nil {
		t.Fatal("RemoteErrorOf")
	}
	if remote.Error() != "nope" || remote.Name() != "RemoteError" {
		t.Fatal(remote.Error())
	}
}

func TestSegments(t *testing.T) {
	for value, want := range map[string]bool{"agent": true, "a.b-c_$": true, ".": false, "..": false, "a/b": false, "": false} {
		if IsTypertRemoteSegment(value) != want {
			t.Fatalf("%q", value)
		}
	}
	if err := ValidateName("namespace", "a/b"); err == nil || err.Error() != "typert-protocol: namespace must contain only RPC endpoint segment characters" {
		t.Fatalf("got %v", err)
	}
}

func TestCreateTypertRemoteInfo(t *testing.T) {
	strict := Codec{Mode: CodecStrict, TypeSymbol: "T", Create: func() Schema { return SchemaFunc(func(v any) (any, error) { return v, nil }) }}
	info := CreateTypertRemoteInfo(RemoteSpec{Package: "@x/pkg", Methods: map[string]RemoteMethodSpec{
		"agent/run": {
			InvocationDescriptor: InvocationDescriptor{Service: "agent", Result: strict},
			Parameters:           []RemoteParameterSpec{{InvocationParameterDescriptor: InvocationParameterDescriptor{Name: "input", Source: SourceJSON, Codec: strict}}},
		},
	}})
	descriptor := info.Methods["agent/run"]
	if descriptor == nil || descriptor.ID != "@x/pkg#agent/run" || descriptor.Namespace != "agent" || descriptor.Method != "run" ||
		descriptor.Parameters[0].Wire != "input" || descriptor.Endpoint() != "agent/run" || !IsTypertRemoteMethod(descriptor) {
		t.Fatalf("%+v", descriptor)
	}
	if len(info.Descriptors) != 1 || info.Package != "@x/pkg" {
		t.Fatal("contribution")
	}
}

func TestJSONValues(t *testing.T) {
	if !IsRemoteJSONValue(map[string]any{"a": []any{1.0, "x", nil, true}}) || IsRemoteJSONValue(func() {}) {
		t.Fatal("IsRemoteJSONValue")
	}
}
