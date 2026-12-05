// Port of DSH packages/api/remote-access/src/types.ts.
//
// Method-level access control contracts: actions, roles, bindings, policies,
// decision requests, and the access snapshot stream.

package remoteaccess

import (
	"github.com/zeokeel/zeokeel/packages/api/gateway"
)

// RemoteAccessResource is one resource a call or event touches.
type RemoteAccessResource = gateway.RemoteAccessResource

// Principal is one caller identity.
type Principal = gateway.Principal

// RemoteAccessDecision is allow (Kind "allow") or deny with a reason.
type RemoteAccessDecision = gateway.AccessDecision

// RemoteAccessRequest is one access question: may Principal take Action on
// Resources. Args are the validated named arguments of a concrete call; nil
// for events, snapshots, and list filtering.
type RemoteAccessRequest = gateway.AccessRequest

// RemoteAccessRole is a named action set over one resource kind.
type RemoteAccessRole struct {
	// Name is for diagnostics; decisions read only Resource and Actions.
	Name string
	// Resource is the resource kind every binding of this role names.
	Resource string
	// Actions are `<namespace>/<method>` endpoints or `event:<name>`.
	Actions []string
}

// ConditionRequest is what a binding's condition refines: the action, the
// binding's resource, and a concrete call's arguments (nil for events,
// snapshots, and list filtering).
type ConditionRequest struct {
	Action   string
	Resource RemoteAccessResource
	Args     map[string]any
}

// RemoteAccessCondition refines one binding for one action on its resource;
// a panic or error counts as a policy failure.
type RemoteAccessCondition func(request ConditionRequest) (RemoteAccessDecision, error)

// RemoteAccessBinding is one role on one resource of the role's kind.
type RemoteAccessBinding struct {
	Role     *RemoteAccessRole
	Resource RemoteAccessResource
	// Condition is optional; without one the binding allows every action its
	// role lists.
	Condition RemoteAccessCondition
}

// RemoteAccessPolicy is the business rules for one non-owner principal kind.
// Every member answers synchronously from in-memory state.
type RemoteAccessPolicy interface {
	// Bindings lists the principal's bindings; called once per Decide, once
	// per Allows, and once per snapshot computation; never cached.
	Bindings(principal Principal) ([]RemoteAccessBinding, error)
}

// RemoteAccessExplainer is the optional `explain()` of a policy: the reason
// for a request no binding allows ("" for `no-allow`).
type RemoteAccessExplainer interface {
	Explain(request RemoteAccessRequest) (string, error)
}

// RemoteAccessGrant is the endpoint actions one principal may call on one
// resource, sorted.
type RemoteAccessGrant struct {
	Resource RemoteAccessResource `json:"resource"`
	Actions  []string             `json:"actions"`
}

// RemoteAccessFrame is one frame of `remoteAccess/follow`: OwnerBaseline,
// Baseline, Upsert or Remove.
type RemoteAccessFrame interface{ isFrame() }

// OwnerBaseline is `{ type: 'baseline', owner: true }`.
type OwnerBaseline struct {
	Type  string `json:"type"`
	Owner bool   `json:"owner"`
}

// Baseline is `{ type: 'baseline', owner: false, grants }`.
type Baseline struct {
	Type   string              `json:"type"`
	Owner  bool                `json:"owner"`
	Grants []RemoteAccessGrant `json:"grants"`
}

// Upsert is `{ type: 'upsert', grant }`.
type Upsert struct {
	Type  string            `json:"type"`
	Grant RemoteAccessGrant `json:"grant"`
}

// Remove is `{ type: 'remove', resource }`.
type Remove struct {
	Type     string               `json:"type"`
	Resource RemoteAccessResource `json:"resource"`
}

func (OwnerBaseline) isFrame() {}
func (Baseline) isFrame()      {}
func (Upsert) isFrame()        {}
func (Remove) isFrame()        {}
