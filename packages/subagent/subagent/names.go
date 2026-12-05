// Port of DSH packages/subagent/subagent/src/names.ts.
//
// Model-facing agent names. Each child's name is unique among its creator's
// children and is recorded in the creator's catalog; a member's full name is
// the slash-separated path of names from the root, whose own name is `lead`.

package subagent

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"sync"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
)

// ROOT_AGENT_NAME is the root agent's fixed name; no child may take it.
const ROOT_AGENT_NAME = "lead"

// namePattern matches one lower-case segment of at most 32 characters, so a
// 36-character UUID never matches.
var namePattern = regexp.MustCompile(`^[a-z][a-z0-9-]{0,31}$`)

// IsAgentName reports whether value is a valid child name: 1–32 lower-case
// letters, digits, or hyphens starting with a letter, other than `lead`.
func IsAgentName(value string) bool {
	return namePattern.MatchString(value) && value != ROOT_AGENT_NAME
}

// JoinAgentPath appends a child's name to its creator's path. The root's path
// is the empty string. The result is nil (absent) when an ancestor below the
// root has no name.
func JoinAgentPath(parentPath *string, name string) *string {
	if parentPath == nil {
		return nil
	}
	joined := name
	if *parentPath != "" {
		joined = *parentPath + "/" + name
	}
	return &joined
}

// AgentAddress selects the model-facing name of one tree member.
//
// path is the member's path ("" for the root, nil for unnamed history); id is
// the member's Session id, used when no complete path exists.
func AgentAddress(path *string, id string) string {
	if path != nil && *path == "" {
		return ROOT_AGENT_NAME
	}
	if path != nil {
		return *path
	}
	return id
}

// ParentAgentPath removes the last name from a descendant path, returning the
// creator's path ("" when the creator is the root).
func ParentAgentPath(path string) string {
	separator := strings.LastIndex(path, "/")
	if separator < 0 {
		return ""
	}
	return path[:separator]
}

// SiblingNameReservation is a sibling name held from admission until the
// creator's catalog commits or startup fails.
type SiblingNameReservation struct {
	// Name is the reserved name.
	Name string
	// Release returns the name to the pool; repeated calls are harmless.
	Release func()
}

// SiblingNameReservations tracks names claimed by in-flight creations, keyed
// by the exact live creator.
type SiblingNameReservations struct {
	mu      sync.Mutex
	pending map[coreagent.Agent]*nameSet
}

// nameSet is one creator's claimed names (DSH `Set<string>`).
type nameSet map[string]struct{}

// Reserve claims a name synchronously before startup awaits, so concurrent
// siblings cannot share it. requested "" selects the first free `agent-N`.
func (r *SiblingNameReservations) Reserve(parent coreagent.Agent, committed map[string]struct{}, requested string) (SiblingNameReservation, error) {
	r.mu.Lock()
	if r.pending == nil {
		r.pending = map[coreagent.Agent]*nameSet{}
	}
	pending := r.pending[parent]
	if pending == nil {
		set := nameSet{}
		pending = &set
		r.pending[parent] = pending
	}
	taken := func(name string) bool {
		if _, ok := committed[name]; ok {
			return true
		}
		_, ok := (*pending)[name]
		return ok
	}
	var name string
	if requested == "" {
		ordinal := 1
		for taken("agent-" + strconv.Itoa(ordinal)) {
			ordinal++
		}
		name = "agent-" + strconv.Itoa(ordinal)
	} else {
		if !IsAgentName(requested) {
			r.mu.Unlock()
			return SiblingNameReservation{}, NewSubagentError(
				fmt.Sprintf("agent name %s is invalid; use 1-32 lower-case letters, digits, or hyphens starting with a letter, other than %q",
					jsonString(requested), ROOT_AGENT_NAME),
				CodeInvalidAgentName, nil)
		}
		if taken(requested) {
			r.mu.Unlock()
			return SiblingNameReservation{}, NewSubagentError(
				fmt.Sprintf("agent name %s is already used by another subagent you created; choose another name", jsonString(requested)),
				CodeDuplicateAgentName, nil)
		}
		name = requested
	}
	(*pending)[name] = struct{}{}
	r.mu.Unlock()
	var once sync.Once
	return SiblingNameReservation{Name: name, Release: func() {
		once.Do(func() {
			r.mu.Lock()
			defer r.mu.Unlock()
			delete(*pending, name)
			// A later reservation for the same creator replaces the set; a
			// stale release must not drop it.
			if len(*pending) == 0 && r.pending[parent] == pending {
				delete(r.pending, parent)
			}
		})
	}}, nil
}

// jsonString renders one string the way DSH's `JSON.stringify` does.
func jsonString(value string) string {
	encoded, err := json.Marshal(value)
	if err != nil {
		return `"` + value + `"`
	}
	return string(encoded)
}
