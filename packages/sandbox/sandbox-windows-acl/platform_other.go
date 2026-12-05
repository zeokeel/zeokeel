//go:build !windows

// Off Windows there is no restricted-token backend: DSH fails at the koffi
// binding load; this port fails Init, NewAclWriteGrant and the runner with
// errUnsupported after the same platform-neutral validation.

package sandboxwindowsacl

type nativeState struct{}

var errUnsupported = errString("the Windows ACL sandbox requires Windows")

// Init fails off Windows.
func (s *AclSandbox) Init() error {
	if s.native != nil {
		return errString("AclSandbox is already initialized")
	}
	return errUnsupported
}

// Spawn fails off Windows (the instance can never be initialized).
func (s *AclSandbox) Spawn(options AclSandboxSpawnOptions) (*AclSandboxChild, error) {
	if err := s.validateSpawn(options); err != nil {
		return nil, err
	}
	return nil, errUnsupported
}

// Dispose is a no-op before Init.
func (s *AclSandbox) Dispose() error { return nil }

// AclWriteGrant is one write SID's grant materialization (Windows only).
type AclWriteGrant struct {
	// WriteSid is the write SID in SDDL string form.
	WriteSid string
}

// NewAclWriteGrant fails off Windows.
func NewAclWriteGrant(string) (*AclWriteGrant, error) { return nil, errUnsupported }

// Add fails off Windows.
func (g *AclWriteGrant) Add(string, bool) error { return errUnsupported }

// Paths is always empty off Windows.
func (g *AclWriteGrant) Paths() []string { return []string{} }

// Dispose is a no-op off Windows.
func (g *AclWriteGrant) Dispose() error { return nil }

func (r runnerIO) run(*parsedArgs, runnerPlan) (uint32, error) { return 0, errUnsupported }
