// Port of DSH packages/sandbox/sandbox-windows-acl/src/win32-abi.ts:
// ACL/token-specific Win32 constants.

package sandboxwindowsacl

// Constant names keep DSH's (Win32) spelling.
const (
	// PROCESS_QUERY_INFORMATION is the OpenProcess access required to query the current process token.
	PROCESS_QUERY_INFORMATION = 0x0400
	// TOKEN_ASSIGN_PRIMARY is the token right required by CreateProcessAsUserW.
	TOKEN_ASSIGN_PRIMARY = 0x0001
	// TOKEN_DUPLICATE is the token right required by DuplicateTokenEx.
	TOKEN_DUPLICATE = 0x0002
	// TOKEN_QUERY is the token right required to read token information.
	TOKEN_QUERY = 0x0008
	// TOKEN_ADJUST_DEFAULT is the token right required to replace the token default DACL.
	TOKEN_ADJUST_DEFAULT = 0x0080
	// SE_GROUP_LOGON_ID is the group attribute identifying the token logon SID.
	SE_GROUP_LOGON_ID = 0xC0000000
	// STANDARD_RIGHTS_WRITE is the standard-rights portion excluded from the write capability grant.
	STANDARD_RIGHTS_WRITE = 0x00020000
	// FILE_GENERIC_WRITE is the generic file write access bits.
	FILE_GENERIC_WRITE = 0x00120116
	// DELETE deletes or renames an object.
	DELETE = 0x00010000
	// FILE_DELETE_CHILD deletes or renames a directory child.
	FILE_DELETE_CHILD = 0x0040
	// GRANT_MASK is the capability-SID access mask granting write, delete,
	// and child deletion. WRITE_DAC and WRITE_OWNER stay excluded so a
	// confined child cannot rewrite DACLs or take ownership to escape the
	// allowlist.
	GRANT_MASK = (FILE_GENERIC_WRITE | DELETE | FILE_DELETE_CHILD) &^ STANDARD_RIGHTS_WRITE
	// FILE_ALL_ACCESS is the full access used in the restricted token default DACL.
	FILE_ALL_ACCESS = 0x1F01FF
	// DISABLE_MAX_PRIVILEGE is the CreateRestrictedToken flag that disables maximum privileges.
	DISABLE_MAX_PRIVILEGE = 0x1
	// LUA_TOKEN is the CreateRestrictedToken limited-user flag.
	LUA_TOKEN = 0x4
	// WRITE_RESTRICTED restricts write access to the listed restricting SIDs.
	WRITE_RESTRICTED = 0x8
	// WinWorldSid is the WELL_KNOWN_SID_TYPE value for Everyone.
	WinWorldSid = 1
	// TokenGroups is the TOKEN_INFORMATION_CLASS value for token groups.
	TokenGroups = 2
	// TokenDefaultDacl is the TOKEN_INFORMATION_CLASS value for the token default DACL.
	TokenDefaultDacl = 6
	// DACL_SECURITY_INFORMATION is the SECURITY_INFORMATION flag selecting the DACL.
	DACL_SECURITY_INFORMATION = 0x00000004
	// LABEL_SECURITY_INFORMATION is the SECURITY_INFORMATION flag selecting the mandatory integrity label.
	LABEL_SECURITY_INFORMATION = 0x00000010
	// SYSTEM_MANDATORY_LABEL_ACE_TYPE is the ACE type carrying a mandatory integrity label.
	SYSTEM_MANDATORY_LABEL_ACE_TYPE = 0x11
	// SYSTEM_MANDATORY_LABEL_NO_WRITE_UP is the mandatory policy denying
	// write-class access to higher-integrity objects. The kernel applies it
	// inside the access check, so it also covers writes and deletes granted
	// through a parent directory's FILE_DELETE_CHILD right — the path the
	// write-restricted pass-2 intersection does not reach.
	SYSTEM_MANDATORY_LABEL_NO_WRITE_UP = 0x00000001
	// TokenIntegrityLevel is the TOKEN_INFORMATION_CLASS value for the token's integrity level.
	TokenIntegrityLevel = 25
	// SE_GROUP_INTEGRITY is the group attribute marking the integrity SID of a TOKEN_MANDATORY_LABEL.
	SE_GROUP_INTEGRITY = 0x00000020
	// WinLowLabelSid is the WELL_KNOWN_SID_TYPE value for the Low mandatory level (S-1-16-4096).
	WinLowLabelSid = 66
	// TOKEN_MANDATORY_LABEL_SIZE is the x64 TOKEN_MANDATORY_LABEL byte size (the SID is referenced, not embedded).
	TOKEN_MANDATORY_LABEL_SIZE = 16
	// ACL_HEADER_SIZE is the x64 ACL header byte size (AclRevision, Sbz1, AclSize, AceCount, Sbz2).
	ACL_HEADER_SIZE = 8
	// MANDATORY_ACE_OVERHEAD is the bytes a SYSTEM_MANDATORY_LABEL_ACE occupies beyond the ACL header and its SID.
	MANDATORY_ACE_OVERHEAD = 8
	// ACL_REVISION is the ACL revision accepted by InitializeAcl and AddMandatoryAce.
	ACL_REVISION = 2
	// LPTR is the LocalAlloc flag selecting zero-initialized fixed memory (LMEM_FIXED | LMEM_ZEROINIT).
	LPTR = 0x0040
	// SE_FILE_OBJECT is the SE_OBJECT_TYPE value for filesystem objects.
	SE_FILE_OBJECT = 1
	// TRUSTEE_IS_UNKNOWN is the TRUSTEE_TYPE value used when trustee classification is unknown.
	TRUSTEE_IS_UNKNOWN = 0
	// TRUSTEE_IS_SID is the TRUSTEE_FORM value indicating a SID pointer.
	TRUSTEE_IS_SID = 0
	// NO_MULTIPLE_TRUSTEE says the trustee record has no chained trustee.
	NO_MULTIPLE_TRUSTEE = 0
	// GRANT_ACCESS is the EXPLICIT_ACCESS mode that grants access.
	GRANT_ACCESS = 1
	// DENY_ACCESS is the EXPLICIT_ACCESS mode that denies access.
	DENY_ACCESS = 3
	// REVOKE_ACCESS is the EXPLICIT_ACCESS mode that revokes access.
	REVOKE_ACCESS = 4
	// SUB_CONTAINERS_AND_OBJECTS_INHERIT is the ACE inheritance flags for child containers and objects.
	SUB_CONTAINERS_AND_OBJECTS_INHERIT = 0x3
	// CONTAINER_INHERIT_ACE is the ACE inheritance flag for child containers only (directories; files do not inherit).
	CONTAINER_INHERIT_ACE = 0x2
	// MAX_PATH is the legacy Win32 maximum path character count used by GetTempPathW.
	MAX_PATH = 260
	// ERROR_SUCCESS is the successful Win32 status code.
	ERROR_SUCCESS = 0
	// ERROR_INSUFFICIENT_BUFFER is the Win32 code for a too-small caller buffer.
	ERROR_INSUFFICIENT_BUFFER = 122
	// ERROR_LOCK_VIOLATION is the Win32 error reported when an immediate byte-range lock cannot be obtained.
	ERROR_LOCK_VIOLATION = 33
	// GENERIC_READ is the generic read access bit.
	GENERIC_READ = 0x80000000
	// GENERIC_WRITE is the generic write access bit.
	GENERIC_WRITE = 0x40000000
	// FILE_SHARE_READ is the CreateFile share-read flag.
	FILE_SHARE_READ = 0x00000001
	// FILE_SHARE_WRITE is the CreateFile share-write flag.
	FILE_SHARE_WRITE = 0x00000002
	// FILE_SHARE_DELETE is the CreateFile share-delete flag.
	FILE_SHARE_DELETE = 0x00000004
	// OPEN_ALWAYS is the CreateFile disposition that opens or creates the file.
	OPEN_ALWAYS = 4
	// LOCKFILE_EXCLUSIVE_LOCK is the LockFileEx exclusive-lock flag.
	LOCKFILE_EXCLUSIVE_LOCK = 0x2
	// LOCKFILE_FAIL_IMMEDIATELY is the LockFileEx immediate-failure flag.
	LOCKFILE_FAIL_IMMEDIATELY = 0x1
	// ACCESS_ALLOWED_ACE_TYPE is the ACE type for an allowed-access entry.
	ACCESS_ALLOWED_ACE_TYPE = 0
	// ACCESS_DENIED_ACE_TYPE is the ACE type for a denied-access entry (shares the allowed ACE's Mask/SID layout).
	ACCESS_DENIED_ACE_TYPE = 1
	// SID_MAX_SUB_AUTHORITIES is the maximum SID sub-authority count.
	SID_MAX_SUB_AUTHORITIES = 15
	// INHERITED_ACE is the ACE flag marking inherited entries.
	INHERITED_ACE = 0x10
	// SECURITY_MAX_SID_SIZE is the maximum SID allocation size in bytes.
	SECURITY_MAX_SID_SIZE = 68
	// SID_AND_ATTRIBUTES_SIZE is the x64 SID_AND_ATTRIBUTES byte size.
	SID_AND_ATTRIBUTES_SIZE = 16
	// TOKEN_GROUPS_OFFSET is the x64 TOKEN_GROUPS offset of the first group entry.
	TOKEN_GROUPS_OFFSET = 8
	// EXPLICIT_ACCESS_W_SIZE is the x64 EXPLICIT_ACCESS_W byte size.
	EXPLICIT_ACCESS_W_SIZE = 48
	// TRUSTEE_W_OFFSET is the x64 offset of TRUSTEE_W inside EXPLICIT_ACCESS_W.
	TRUSTEE_W_OFFSET = 16
	// TRUSTEE_W_PTSTRNAME_OFFSET is the x64 offset of ptstrName inside TRUSTEE_W.
	TRUSTEE_W_PTSTRNAME_OFFSET = 24
)
