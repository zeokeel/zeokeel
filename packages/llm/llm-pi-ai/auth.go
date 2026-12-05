// Port of DSH packages/llm/llm-pi-ai/src/auth.ts: pi-ai's credential store
// and auth context over the harness credentials service. The Go build reads
// api-key records; grant (OAuth) records surface as pi-ai "oauth"
// credentials, which the Go runtime refuses to use.

package llmpiai

import (
	"encoding/json"
	"fmt"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/credentials/credentials"
	launchenv "github.com/zeokeel/zeokeel/packages/util/launch-environment"
)

// RecordScope is RECORD_SCOPE.
const RecordScope = "llm-pi-ai"

// recordKeyFor is auth.ts recordKeyFor.
func recordKeyFor(providerID string) credentials.CredentialKey {
	return credentials.MustCredentialKey(RecordScope, providerID)
}

func toPiCredential(record *credentials.CredentialRecord) *piCredential {
	if record == nil {
		return nil
	}
	if record.Kind == "api-key" {
		return &piCredential{Type: "api_key", Key: record.Key, Env: record.Env}
	}
	// A grant payload is pi-ai's own credential, kept verbatim: refresh fields
	// and provider extras included.
	return &piCredential{Type: "oauth", Grant: grantFromPayload(record.Payload)}
}

// grantFromPayload converts a stored grant payload into the ordered JS object
// the flows read.
func grantFromPayload(payload any) *jsObject {
	switch value := payload.(type) {
	case nil:
		return nil
	case *jsObject:
		return value
	case map[string]any:
		return jsonOf(value).(*jsObject)
	case credentials.OrderedObject:
		object := newJSObject()
		for _, field := range value.Fields {
			object.set(field.Key, jsonOf(field.Value))
		}
		return object
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return nil
	}
	parsed, err := jsonParse(string(raw))
	if err != nil {
		return nil
	}
	object, _ := parsed.(*jsObject)
	return object
}

// toRecord is auth.ts toRecord: an api-key record is structural; a grant is the
// credential's JSON image, kept verbatim (pi-ai owns the token format).
func toRecord(credential *piCredential) credentials.CredentialRecord {
	if credential.Type == "api_key" {
		return credentials.CredentialRecord{Kind: "api-key", Key: credential.Key, Env: credential.Env}
	}
	return credentials.CredentialRecord{Kind: "grant", Payload: grantPayload(credential.Grant)}
}

// jsonCompatValue is a js value as a credentials-payload value (plain JSON
// shapes, ordered objects for nested objects).
func jsonCompatValue(value any) any {
	switch v := value.(type) {
	case *jsObject:
		object := credentials.OrderedObject{}
		for _, key := range v.ordered() {
			member, _ := v.get(key)
			object.Fields = append(object.Fields, credentials.OrderedField{Key: key, Value: jsonCompatValue(member)})
		}
		return object
	case []any:
		out := make([]any, len(v))
		for i, entry := range v {
			out[i] = jsonCompatValue(entry)
		}
		return out
	case undefinedValue:
		return nil
	default:
		return v
	}
}

// grantPayload is the JSON image of a grant with its field order preserved.
func grantPayload(grant *jsObject) credentials.OrderedObject {
	out := credentials.OrderedObject{}
	if grant == nil {
		return out
	}
	for _, key := range grant.ordered() {
		value, _ := grant.get(key)
		out.Fields = append(out.Fields, credentials.OrderedField{Key: key, Value: jsonCompatValue(value)})
	}
	return out
}

type credentialStore struct{ ctx cordis.Context }

// credentialStoreFrom is auth.ts credentialStoreFrom (read side).
func credentialStoreFrom(ctx cordis.Context) piCredentialStore { return credentialStore{ctx} }

func (s credentialStore) read(providerID string) (*piCredential, error) {
	provider, mounted := s.ctx.Get(credentials.Key)
	if !mounted || provider == nil || !credentials.IsCredentialKeySegment(providerID) {
		return nil, nil
	}
	record, err := provider.ReadRecord(recordKeyFor(providerID))
	if err != nil {
		return nil, err
	}
	return toPiCredential(record), nil
}

// modify is auth.ts credentialStoreFrom's modify: one serialized
// read-modify-write through the credentials service.
func (s credentialStore) modify(providerID string, mutate func(*piCredential) (*piCredential, error)) (*piCredential, error) {
	provider, mounted := s.ctx.Get(credentials.Key)
	if !mounted || provider == nil {
		return nil, &piError{message: "llm-pi-ai: this composition mounts no credentials service, so there is nowhere to store the credential a sign-in produces"}
	}
	if !credentials.IsCredentialKeySegment(providerID) {
		return nil, &piError{message: fmt.Sprintf("llm-pi-ai: provider id %q cannot address a stored credential record", providerID)}
	}
	record, err := provider.ModifyRecord(recordKeyFor(providerID), func(current *credentials.CredentialRecord) (*credentials.CredentialRecord, error) {
		next, err := mutate(toPiCredential(current))
		if err != nil || next == nil {
			return nil, err
		}
		record := toRecord(next)
		return &record, nil
	})
	if err != nil {
		return nil, err
	}
	return toPiCredential(record), nil
}

type authContext struct{ ctx cordis.Context }

// authContextFrom is auth.ts authContextFrom (env lookups).
func authContextFrom(ctx cordis.Context) piAuthContext { return authContext{ctx} }

func (a authContext) env(name string) (string, bool) {
	if credentials.IsCredentialRefName(name) {
		if provider, mounted := a.ctx.Get(credentials.Key); mounted && provider != nil {
			if hit, err := provider.Resolve(credentials.CredentialRef(name)); err == nil && hit != nil {
				return hit.Value, true
			}
		}
	}
	entry, ok := launchenv.LaunchEnvironmentOf(a.ctx).Get(name)
	if !ok {
		return "", false
	}
	return entry.Value, true
}
