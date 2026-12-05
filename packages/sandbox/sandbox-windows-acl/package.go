// Package sandboxwindowsacl is the Go port of DSH
// packages/sandbox/sandbox-windows-acl (@deepseek-ai/dsh-sandbox-windows-acl):
// the Windows ACL write-restriction sandbox backend for the DeepSeek Harness
// sandbox seam. Mirrors the mechanism of
// github.com/huoyaoyuan/windows-acl-restrict-poc @ 10e4dfb (the fixed
// revision): a WRITE_RESTRICTED token whose restricting SIDs include distinct
// workspace and temp write SIDs that this sandbox adds to their owning
// directories' DACLs — the intersection check then allows writes exactly
// where either capability has a Write ACE, and nowhere else those SIDs are
// concerned (the check ALSO inherits the ambient write ACEs of the other
// restricting SIDs — the keep-alive group logon SID + Everyone;
// Authenticated Users, INTERACTIVE, and LOCAL are absent from both lists).
// The intersection covers only the object's own access check, so the token is
// also lowered to Low integrity and every granted directory carries a Low
// no-write-up label and the ambient-delete deny the acl file documents. The
// write SID is the per-WORKSPACE identity (WorkspaceWriteSid); each private
// temp directory receives its own SID (TempWriteSid). Every API failure
// returns an error with the API name and exact Win32 code; a child is NEVER
// spawned unrestricted.
//
// Known boundaries (inherent to restricted tokens, not this port):
//   - writes are restricted; reads, network, and process visibility are NOT;
//   - console isolation is unavailable — children share the host console;
//   - the private temp directory and every writable directory must be owned
//     by the caller (owner-implicit WRITE_DAC);
//   - grants are standing ACE mutations on real directories. WORKSPACE grants
//     are deliberately never revoked (the cross-session reuse cache); TEMP
//     grants are revocable. With ManageDacls false the CALLER owns the DACLs.
//
// DSH reaches Win32 through koffi (lazy-required); this port calls
// golang.org/x/sys/windows directly. The library exports no Cordis plugin, so
// no Loader row is registered. The runner (DSH `./runner` subpath, a node
// entry) is RunnerMain.
package sandboxwindowsacl

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-sandbox-windows-acl"
