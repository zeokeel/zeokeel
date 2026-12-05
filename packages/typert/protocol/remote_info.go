// Port of DSH packages/typert/protocol/src/remote-info.ts: assembly of
// generated Remote definitions into descriptors, without parsers.

package protocol

import (
	"sort"
	"strings"
)

// RemoteParameterSpec is one ordered parameter of a generated method; an
// empty Wire resolves to Name.
type RemoteParameterSpec struct {
	InvocationParameterDescriptor
	// StrictCodec rejects undeclared fields in explicit input objects.
	StrictCodec Codec
}

// RemoteMethodSpec is the static facts of one generated method.
type RemoteMethodSpec struct {
	InvocationDescriptor
	Parameters []RemoteParameterSpec
}

// RemoteSpec is a compiler-produced set of method definitions keyed by
// `<namespace>/<method>`.
type RemoteSpec struct {
	Package string
	Methods map[string]RemoteMethodSpec
}

// RemoteInfo is a mountable contribution assembled from a RemoteSpec.
type RemoteInfo struct {
	RemoteContribution
	// Methods indexes the direct descriptors by endpoint.
	Methods map[string]*InvocationDescriptor
}

// CreateTypertRemoteInfo assembles descriptors (`<package>#<endpoint>` ids,
// split namespace/method, wire defaulting to name) from spec. Endpoints are
// assembled in sorted order (DSH: object insertion order).
func CreateTypertRemoteInfo(spec RemoteSpec) *RemoteInfo {
	info := &RemoteInfo{
		RemoteContribution: RemoteContribution{Package: spec.Package},
		Methods:            map[string]*InvocationDescriptor{},
	}
	endpoints := make([]string, 0, len(spec.Methods))
	for endpoint := range spec.Methods {
		endpoints = append(endpoints, endpoint)
	}
	sort.Strings(endpoints)
	for _, endpoint := range endpoints {
		definition := spec.Methods[endpoint]
		namespace, method, _ := strings.Cut(endpoint, "/")
		descriptor := definition.InvocationDescriptor
		descriptor.ID = spec.Package + "#" + endpoint
		descriptor.Namespace, descriptor.Method = namespace, method
		descriptor.Parameters = make([]InvocationParameterDescriptor, len(definition.Parameters))
		for i, parameter := range definition.Parameters {
			p := parameter.InvocationParameterDescriptor
			if p.Wire == "" {
				p.Wire = p.Name
			}
			descriptor.Parameters[i] = p
		}
		if descriptor.Invocation.Kind == "" {
			descriptor.Invocation.Kind = ReceiverDirect
		}
		info.Descriptors = append(info.Descriptors, &descriptor)
		if descriptor.Invocation.Kind == ReceiverDirect {
			info.Methods[endpoint] = &descriptor
		}
	}
	return info
}

// IsTypertRemoteMethod reports a direct descriptor with a strict result.
func IsTypertRemoteMethod(descriptor *InvocationDescriptor) bool {
	return descriptor != nil && descriptor.Invocation.Kind == ReceiverDirect && descriptor.Result.Mode == CodecStrict
}
