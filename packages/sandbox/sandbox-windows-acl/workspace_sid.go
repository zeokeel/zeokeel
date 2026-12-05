// Port of DSH packages/sandbox/sandbox-windows-acl/src/workspace-sid.ts.
//
// The per-workspace write identity: a deterministic `S-1-4-x-y` SID derived
// from the canonical workspace path, whose ACEs form that workspace's write
// allowlist. Every confined execution of the same workspace — across
// sessions, server restarts, and calls — carries the SAME write SID, so the
// workspace-root ACE materializes once per workspace per machine (the grant's
// exact-ACE skip then makes every later provision O(1)) instead of once per
// session. The SID's power is defined solely by the ACEs that name it, and
// only tokens minted for that workspace carry it — the SID string itself is
// not a secret. Temporary directories use a separate, per-directory identity
// from TempWriteSid; sharing the workspace identity with temp would let
// sibling sessions write one another's temp trees.
//
// The input MUST be the canonical workspace path (the realpath on Windows —
// the sandbox-policy workspace resolution already applies it):
// canonicalization converges case/alias spellings, so two spellings of one
// workspace derive one SID. Renaming the workspace directory derives a new
// SID — the old standing ACEs are inert residue.

package sandboxwindowsacl

import (
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"hash"
)

const sidSubauthorityModulus = 1<<30 - 1

func capabilitySubauthorities(digest hash.Hash) (uint32, uint32) {
	sum := digest.Sum(nil)
	first := binary.LittleEndian.Uint32(sum[0:4])%sidSubauthorityModulus + 1
	second := binary.LittleEndian.Uint32(sum[4:8])%sidSubauthorityModulus + 1
	return first, second
}

// WorkspaceWriteSid derives the workspace's write SID (`S-1-4-x-y`;
// subauthorities 30-bit, matching the workspace-capability shape the token
// and ACE layers carry) from the canonical workspace path.
func WorkspaceWriteSid(workspaceRoot string) string {
	digest := sha256.New()
	digest.Write([]byte(workspaceRoot))
	first, second := capabilitySubauthorities(digest)
	return fmt.Sprintf("S-1-4-%d-%d", first, second)
}

// TempWriteSid derives one private temp directory's write SID. The random
// directory path is the capability identity; a fixed third subauthority
// domain-separates the result from every two-subauthority workspace SID.
func TempWriteSid(tempDir string) string {
	digest := sha256.New()
	digest.Write([]byte("temp\x00"))
	digest.Write([]byte(tempDir))
	first, second := capabilitySubauthorities(digest)
	return fmt.Sprintf("S-1-4-%d-%d-1", first, second)
}
