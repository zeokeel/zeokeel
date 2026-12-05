// Contract check against the published DSH artifacts: every package that
// exports `./typert` ships a generated host-face manifest
// (`lib/typert.host.js`), whose invocation descriptors are the wire contract
// this package's manifest validation and the registry's descriptor validation
// must accept unchanged. testdata/dsh/typert-artifacts.json is recorded from
// the npm packages by tools/dshgolden/typert-artifacts.mjs.

package loader

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/typert/protocol"
	"github.com/zeokeel/zeokeel/packages/typert/registry"
)

const artifactGoldenPath = "../../../testdata/dsh/typert-artifacts.json"

type artifactCodec struct {
	Mode            string   `json:"mode"`
	TypeSymbol      string   `json:"typeSymbol"`
	Create          bool     `json:"create"`
	Decode          *string  `json:"decode"`
	Encode          *string  `json:"encode"`
	Description     bool     `json:"description"`
	JSONSchemaError bool     `json:"jsonSchemaError"`
	JSONSchemaKeys  []string `json:"jsonSchemaKeys"`
}

type artifactParameter struct {
	Name             string         `json:"name"`
	Description      bool           `json:"description"`
	Wire             string         `json:"wire"`
	Source           string         `json:"source"`
	Lookup           string         `json:"lookup"`
	Codec            artifactCodec  `json:"codec"`
	StrictCodec      *artifactCodec `json:"strictCodec"`
	AcceptsUndefined bool           `json:"acceptsUndefined"`
}

type artifactReceiver struct {
	Kind    string         `json:"kind"`
	Context string         `json:"context"`
	Wire    string         `json:"wire"`
	Codec   *artifactCodec `json:"codec"`
}

type artifactInvocation struct {
	ID             string                    `json:"id"`
	Service        string                    `json:"service"`
	Namespace      string                    `json:"namespace"`
	Method         string                    `json:"method"`
	Implementation string                    `json:"implementation"`
	Mode           string                    `json:"mode"`
	Invocation     artifactReceiver          `json:"invocation"`
	Scope          *protocol.InvocationScope `json:"scope"`
	Parameters     []artifactParameter       `json:"parameters"`
	Uplink         *struct {
		Codec artifactCodec `json:"codec"`
	} `json:"uplink"`
	Cancellation   *protocol.InvocationCancellation   `json:"cancellation"`
	Result         artifactCodec                      `json:"result"`
	Description    bool                               `json:"description"`
	SourceLocation *protocol.InvocationSourceLocation `json:"sourceLocation"`
	Input          bool                               `json:"input"`
	Invoke         bool                               `json:"invoke"`
}

type artifactMember struct {
	Kind      string `json:"kind"`
	Name      string `json:"name"`
	Signature bool   `json:"signature"`
}

type artifactType struct {
	Name        string `json:"name"`
	Declaration bool   `json:"declaration"`
}

type artifactService struct {
	Documented bool             `json:"documented"`
	Key        string           `json:"key"`
	ExportName string           `json:"exportName"`
	Members    []artifactMember `json:"members"`
	Types      []artifactType   `json:"types"`
}

type artifactEvent struct {
	Documented bool   `json:"documented"`
	Name       string `json:"name"`
	Mode       string `json:"mode"`
	Signature  bool   `json:"signature"`
}

type artifactObject struct {
	Documented bool             `json:"documented"`
	Name       string           `json:"name"`
	ExportName string           `json:"exportName"`
	Members    []artifactMember `json:"members"`
	Types      []artifactType   `json:"types"`
}

type artifactModel struct {
	Services []artifactService `json:"services"`
	Events   []artifactEvent   `json:"events"`
	Objects  []artifactObject  `json:"objects"`
}

type artifactPackage struct {
	Package     string               `json:"package"`
	Face        string               `json:"face"`
	Schemas     []artifactSchema     `json:"schemas"`
	Model       artifactModel        `json:"model"`
	Invocations []artifactInvocation `json:"invocations"`
}

type artifactSchema struct {
	Name   string `json:"name"`
	Create bool   `json:"create"`
}

type artifactGolden struct {
	DSHVersion string `json:"dshVersion"`
	// RemoteClientMatches counts packages whose generated client face
	// (lib/typert.remote-client.js) equals its host face field for field.
	RemoteClientMatches int               `json:"remoteClientMatches"`
	Packages            []artifactPackage `json:"packages"`
}

func artifactSchemaStub() protocol.Schema {
	return protocol.SchemaFunc(func(value any) (any, error) { return value, nil })
}

func artifactCodecToProtocol(codec artifactCodec) protocol.Codec {
	out := protocol.Codec{Mode: codec.Mode, TypeSymbol: codec.TypeSymbol}
	if codec.Create {
		out.Create = artifactSchemaStub
	}
	if codec.Decode != nil {
		out.Decode = func(value any) (any, error) { return value, nil }
	}
	if codec.Encode != nil {
		out.Encode = func(value any, _ func([]byte, []any) any) (any, error) { return value, nil }
	}
	if codec.Description {
		out.Description = "documented"
	}
	if codec.JSONSchemaKeys != nil {
		out.JSONSchema = map[string]any{}
		for _, key := range codec.JSONSchemaKeys {
			out.JSONSchema[key] = nil
		}
	}
	if codec.JSONSchemaError {
		out.JSONSchemaError = "unavailable"
	}
	return out
}

func artifactContribution(pkg artifactPackage) registry.Contribution {
	contribution := registry.Contribution{Package: pkg.Package, Face: pkg.Face}
	for _, schema := range pkg.Schemas {
		factory := registry.SchemaFactory{Name: schema.Name}
		if schema.Create {
			factory.Create = artifactSchemaStub
		}
		contribution.Schemas = append(contribution.Schemas, factory)
	}
	for _, service := range pkg.Model.Services {
		model := registry.ServiceModel{Key: service.Key, ExportName: service.ExportName}
		for _, member := range service.Members {
			entry := registry.MemberModel{Kind: member.Kind, Name: member.Name}
			if member.Signature {
				entry.Signature = "signature"
			}
			model.Members = append(model.Members, entry)
		}
		for _, typ := range service.Types {
			entry := registry.TypeModel{Name: typ.Name}
			if typ.Declaration {
				entry.Declaration = "declaration"
			}
			model.Types = append(model.Types, entry)
		}
		contribution.Model.Services = append(contribution.Model.Services, model)
	}
	for _, event := range pkg.Model.Events {
		entry := registry.EventModel{Name: event.Name, Mode: event.Mode}
		if event.Signature {
			entry.Signature = "signature"
		}
		contribution.Model.Events = append(contribution.Model.Events, entry)
	}
	for _, object := range pkg.Model.Objects {
		model := registry.ObjectModel{Name: object.Name, ExportName: object.ExportName}
		for _, member := range object.Members {
			entry := registry.MemberModel{Kind: member.Kind, Name: member.Name}
			if member.Signature {
				entry.Signature = "signature"
			}
			model.Members = append(model.Members, entry)
		}
		for _, typ := range object.Types {
			entry := registry.TypeModel{Name: typ.Name}
			if typ.Declaration {
				entry.Declaration = "declaration"
			}
			model.Types = append(model.Types, entry)
		}
		contribution.Model.Objects = append(contribution.Model.Objects, model)
	}
	for _, invocation := range pkg.Invocations {
		descriptor := &protocol.InvocationDescriptor{
			ID: invocation.ID, Service: invocation.Service, Namespace: invocation.Namespace,
			Method: invocation.Method, Implementation: invocation.Implementation, Mode: invocation.Mode,
			Invocation:     protocol.InvocationReceiver{Kind: invocation.Invocation.Kind, Context: invocation.Invocation.Context, Wire: invocation.Invocation.Wire},
			Scope:          invocation.Scope,
			Cancellation:   invocation.Cancellation,
			Result:         artifactCodecToProtocol(invocation.Result),
			SourceLocation: invocation.SourceLocation,
		}
		if invocation.Description {
			descriptor.Description = "documented"
		}
		if invocation.Invocation.Codec != nil {
			descriptor.Invocation.Codec = artifactCodecToProtocol(*invocation.Invocation.Codec)
		}
		if invocation.Uplink != nil {
			descriptor.Uplink = &protocol.InvocationUplink{Codec: artifactCodecToProtocol(invocation.Uplink.Codec)}
		}
		for _, parameter := range invocation.Parameters {
			entry := protocol.InvocationParameterDescriptor{
				Name: parameter.Name, Wire: parameter.Wire, Source: parameter.Source, Lookup: parameter.Lookup,
				Codec: artifactCodecToProtocol(parameter.Codec), AcceptsUndefined: parameter.AcceptsUndefined,
			}
			if parameter.Description {
				entry.Description = "documented"
			}
			descriptor.Parameters = append(descriptor.Parameters, entry)
		}
		contribution.Invocations = append(contribution.Invocations, descriptor)
	}
	return contribution
}

func loadArtifactGolden(t *testing.T) artifactGolden {
	t.Helper()
	data, err := os.ReadFile(artifactGoldenPath)
	if err != nil {
		t.Fatalf("read the DSH artifact golden (run `node tools/dshgolden/typert-artifacts.mjs`): %v", err)
	}
	var golden artifactGolden
	if err := json.Unmarshal(data, &golden); err != nil {
		t.Fatal(err)
	}
	if golden.DSHVersion == "" || len(golden.Packages) == 0 {
		t.Fatalf("empty golden: %+v", golden)
	}
	if golden.RemoteClientMatches != len(golden.Packages) {
		t.Fatalf("%d of %d packages have a differing remote-client face", len(golden.Packages)-golden.RemoteClientMatches, len(golden.Packages))
	}
	return golden
}

// TestPublishedTypertArtifacts lists every generated host-face descriptor
// field the shipped artifacts use, so a missing field in this port's
// vocabulary is visible.
func TestPublishedTypertArtifacts(t *testing.T) {
	golden := loadArtifactGolden(t)
	invocationKeys := map[string]bool{}
	parameterKeys := map[string]bool{}
	codecKeys := map[string]bool{}
	invocations := 0
	for _, pkg := range golden.Packages {
		raw, err := json.Marshal(pkg.Invocations)
		if err != nil {
			t.Fatal(err)
		}
		var listed []map[string]any
		if err := json.Unmarshal(raw, &listed); err != nil {
			t.Fatal(err)
		}
		for _, entry := range listed {
			for key := range entry {
				invocationKeys[key] = true
			}
			for _, parameter := range entry["parameters"].([]any) {
				for key := range parameter.(map[string]any) {
					parameterKeys[key] = true
				}
			}
			collect := func(value any) {
				object, ok := value.(map[string]any)
				if !ok {
					return
				}
				for key := range object {
					codecKeys[key] = true
				}
			}
			collect(entry["result"])
			if uplink, ok := entry["uplink"].(map[string]any); ok {
				collect(uplink["codec"])
			}
			if receiver, ok := entry["invocation"].(map[string]any); ok {
				collect(receiver["codec"])
			}
			for _, parameter := range entry["parameters"].([]any) {
				object, _ := parameter.(map[string]any)
				collect(object["codec"])
				collect(object["strictCodec"])
			}
		}
		invocations += len(pkg.Invocations)
	}
	if invocations == 0 {
		t.Fatal("no published invocations in the golden")
	}
	// The descriptor vocabulary of @deepseek-ai/dsh-typert-protocol. `input` and
	// `invoke` are the generated Client face; Go keeps them as the Gateway's
	// dispatch path instead.
	allowedInvocation := `cancellation description id implementation input invocation invoke method mode namespace parameters result scope service sourceLocation uplink`
	if got := sortedKeys(invocationKeys); got != allowedInvocation {
		t.Fatalf("invocation fields: %s", got)
	}
	allowedParameter := `acceptsUndefined codec description lookup name source strictCodec wire`
	if got := sortedKeys(parameterKeys); got != allowedParameter {
		t.Fatalf("parameter fields: %s", got)
	}
	if !invocationKeys["result"] || !parameterKeys["codec"] {
		t.Fatal("the descriptor vocabulary lacks result or parameter codecs")
	}
	// Codec fields, from the parameter/result/uplink/Context projections.
	allowedCodec := `create decode description encode jsonSchemaError jsonSchemaKeys mode typeSymbol`
	if got := sortedKeys(codecKeys); got != allowedCodec {
		t.Fatalf("codec fields: %s", got)
	}
}

func sortedKeys(set map[string]bool) string {
	keys := make([]string, 0, len(set))
	for key := range set {
		keys = append(keys, key)
	}
	for i := 1; i < len(keys); i++ {
		for j := i; j > 0 && keys[j] < keys[j-1]; j-- {
			keys[j], keys[j-1] = keys[j-1], keys[j]
		}
	}
	return strings.Join(keys, " ")
}

// TestPublishedTypertManifestsValidate feeds every shipped manifest through
// this port's validation and registry: a real generated artifact must register
// unchanged, so a new field or stricter rule cannot silently diverge.
func TestPublishedTypertManifestsValidate(t *testing.T) {
	golden := loadArtifactGolden(t)
	for _, pkg := range golden.Packages {
		pkg := pkg
		t.Run(strings.TrimPrefix(pkg.Package, "@deepseek-ai/"), func(t *testing.T) {
			contribution := artifactContribution(pkg)
			if _, err := ValidateTypertManifest(pkg.Package, &contribution); err != nil {
				t.Fatalf("manifest: %v", err)
			}
			root := cordis.Root()
			t.Cleanup(func() { _ = root.DisposeAll() })
			if _, err := root.Plugin(registry.Plugin{}, nil); err != nil {
				t.Fatal(err)
			}
			typert, err := cordis.Require(root, registry.Key)
			if err != nil {
				t.Fatal(err)
			}
			dispose, err := typert.Register(root, contribution)
			if err != nil {
				t.Fatalf("registry: %v", err)
			}
			for _, invocation := range pkg.Invocations {
				descriptor := typert.Local().Get(invocation.Namespace + "/" + invocation.Method)
				if descriptor == nil || descriptor.ID != invocation.ID {
					t.Fatalf("%s did not register", invocation.ID)
				}
				// The generated identity is `<package>#<namespace>/<method>` and
				// every segment is transportable.
				if invocation.ID != pkg.Package+"#"+invocation.Namespace+"/"+invocation.Method {
					t.Fatalf("identity %q", invocation.ID)
				}
				for _, segment := range []string{invocation.Service, invocation.Namespace, invocation.Method, invocation.Implementation} {
					if segment != "" && !protocol.IsTypertRemoteSegment(segment) {
						t.Fatalf("segment %q", segment)
					}
				}
				if invocation.Mode != "" && invocation.Mode != protocol.ModeStream {
					t.Fatalf("mode %q", invocation.Mode)
				}
				if invocation.Cancellation != nil && invocation.Cancellation.Parameter != "signal" {
					t.Fatalf("cancellation %q", invocation.Cancellation.Parameter)
				}
				// Generated direct methods carry the Client face; the Host
				// dispatches the same descriptors.
				if invocation.Invocation.Kind == protocol.ReceiverDirect && (!invocation.Input || !invocation.Invoke) {
					t.Fatalf("%s lacks its generated Client face", invocation.ID)
				}
				if !invocation.Input && !invocation.Invoke && invocation.Invocation.Kind == protocol.ReceiverDirect {
					t.Fatalf("%s", invocation.ID)
				}
				wires := map[string]bool{}
				for _, parameter := range invocation.Parameters {
					if wires[parameter.Wire] {
						t.Fatalf("%s repeats wire %q", invocation.ID, parameter.Wire)
					}
					wires[parameter.Wire] = true
					switch parameter.Source {
					case protocol.SourceJSON:
						if parameter.Lookup != "" {
							t.Fatalf("%s JSON parameter declares a lookup", invocation.ID)
						}
					case protocol.SourceLookup:
						if parameter.Lookup == "" || parameter.AcceptsUndefined {
							t.Fatalf("%s lookup parameter %q", invocation.ID, parameter.Name)
						}
					default:
						t.Fatalf("%s source %q", invocation.ID, parameter.Source)
					}
					if parameter.Codec.Mode != protocol.CodecStrict || parameter.Codec.TypeSymbol == "" || !parameter.Codec.Create {
						t.Fatalf("%s parameter codec %+v", invocation.ID, parameter.Codec)
					}
					if parameter.StrictCodec != nil && (parameter.StrictCodec.Mode != protocol.CodecStrict || parameter.StrictCodec.TypeSymbol == "") {
						t.Fatalf("%s strict codec %+v", invocation.ID, parameter.StrictCodec)
					}
				}
				if invocation.Result.Mode != protocol.CodecStrict || invocation.Result.TypeSymbol == "" || !invocation.Result.Create {
					t.Fatalf("%s result codec %+v", invocation.ID, invocation.Result)
				}
				if invocation.Invocation.Kind == protocol.ReceiverContext {
					if invocation.Invocation.Codec == nil || invocation.Invocation.Codec.Mode != protocol.CodecStrict {
						t.Fatalf("%s Context codec", invocation.ID)
					}
				}
				if scope := invocation.Scope; scope != nil {
					if invocation.Invocation.Kind != protocol.ReceiverDirect {
						t.Fatalf("%s scope on a Context receiver", invocation.ID)
					}
					selected := 0
					for _, parameter := range invocation.Parameters {
						if parameter.Source == protocol.SourceLookup && parameter.Wire == scope.Wire && parameter.Lookup == scope.Context {
							selected++
						}
					}
					if selected != 1 || len(invocation.Parameters) == 0 {
						t.Fatalf("%s scope %+v selects %d", invocation.ID, scope, selected)
					}
				}
				if uplink := invocation.Uplink; uplink != nil {
					if uplink.Codec.Mode != protocol.CodecStrict || uplink.Codec.TypeSymbol == "" {
						t.Fatalf("%s uplink %+v", invocation.ID, uplink.Codec)
					}
					if invocation.Mode != protocol.ModeStream {
						t.Fatalf("%s uplink without stream mode", invocation.ID)
					}
				}
			}
			dispose()
			if typert.Local().List() != nil && len(typert.Local().List()) != 0 {
				t.Fatal("disposal withdraws the generated methods")
			}
		})
	}
}
