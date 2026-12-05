// Ports of the platform-neutral DSH packages/sandbox/sandbox-windows-acl
// specs: workspace-sid.spec.ts, path-boundary.spec.ts, ffi.spec.ts (pure
// parts), acl-failure-paths.spec.ts (the ACL-walk / skip / label-edit
// decisions), token-failure-paths.spec.ts (restricting lists),
// index-failure-paths.spec.ts (constructor validation), runner.spec.ts
// (runner-side failures) and acl-skill.spec.ts.

package sandboxwindowsacl

import (
	"bytes"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"
	"unicode/utf16"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/skill/skill"
	win32process "github.com/zeokeel/zeokeel/packages/subprocess/win32-process"
)

func TestWorkspaceWriteSid(t *testing.T) {
	first := WorkspaceWriteSid(`C:\Users\agent\repo`)
	if first != WorkspaceWriteSid(`C:\Users\agent\repo`) || !regexp.MustCompile(`^S-1-4-\d+-\d+$`).MatchString(first) {
		t.Fatal(first)
	}
	if WorkspaceWriteSid(`C:\Users\agent\repo-a`) == WorkspaceWriteSid(`C:\Users\agent\repo-b`) {
		t.Fatal("distinct workspaces")
	}
	if WorkspaceWriteSid(`C:\Repo`) == WorkspaceWriteSid(`c:\repo`) || WorkspaceWriteSid(`C:\Repo\`) == WorkspaceWriteSid(`C:\Repo`) {
		t.Fatal("byte-sensitive")
	}
	temp := TempWriteSid(`C:\Users\agent\AppData\Local\Temp\dsh-abc123`)
	if temp != TempWriteSid(`C:\Users\agent\AppData\Local\Temp\dsh-abc123`) || !regexp.MustCompile(`^S-1-4-\d+-\d+-1$`).MatchString(temp) ||
		temp == WorkspaceWriteSid(`C:\Users\agent\AppData\Local\Temp\dsh-abc123`) {
		t.Fatal(temp)
	}
	if TempWriteSid(`C:\Temp\dsh-a`) == TempWriteSid(`C:\Temp\dsh-b`) {
		t.Fatal("distinct temps")
	}
}

// TestCapabilitySidGolden pins the derivation to DSH's (sha256 of the UTF-8
// path, LE uint32 % (2^30-1) + 1); the values were computed independently
// from that formula.
func TestCapabilitySidGolden(t *testing.T) {
	if got := WorkspaceWriteSid(`C:\Users\agent\repo`); got != "S-1-4-907248133-152761708" {
		t.Fatal(got)
	}
	if got := TempWriteSid(`C:\Temp\dsh-a`); got != "S-1-4-486551534-917162856-1" {
		t.Fatal(got)
	}
}

func TestTempPathBoundary(t *testing.T) {
	workspace := t.TempDir()
	nested := filepath.Join(workspace, "temp")
	if err := os.Mkdir(nested, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, temp := range []string{workspace, nested} {
		if err := AssertTempRootOutsideWorkspace(workspace, temp); err == nil || !strings.Contains(err.Error(), "temp root must be outside the workspace") {
			t.Fatalf("%s: %v", temp, err)
		}
	}
	tempRoot := t.TempDir()
	inner := filepath.Join(tempRoot, "workspace")
	_ = os.Mkdir(inner, 0o755)
	if err := AssertTempRootOutsideWorkspace(inner, tempRoot); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	ws := filepath.Join(root, "workspace")
	nestedTemp := filepath.Join(ws, "temp")
	sibling := filepath.Join(root, "sibling-temp")
	for _, dir := range []string{ws, nestedTemp, sibling} {
		_ = os.Mkdir(dir, 0o755)
	}
	for _, c := range [][2]string{{ws, nestedTemp}, {nestedTemp, ws}} {
		if err := assertPrivateTempDisjoint([]string{c[0]}, c[1]); err == nil || !strings.Contains(err.Error(), "must be disjoint") {
			t.Fatal(c, err)
		}
	}
	if err := assertPrivateTempDisjoint([]string{ws}, sibling); err != nil {
		t.Fatal(err)
	}
	if _, err := IsTempRootInsideWorkspace(filepath.Join(root, "missing"), ws); err == nil {
		t.Fatal("unresolvable directory must fail")
	}
	// A symlinked alias of the workspace resolves to the same directory.
	if runtime.GOOS != "windows" {
		alias := filepath.Join(root, "alias")
		if err := os.Symlink(ws, alias); err == nil {
			if inside, _ := IsTempRootInsideWorkspace(alias, nestedTemp); !inside {
				t.Fatal("realpath must converge aliases")
			}
		}
	}
}

func TestRelationContained(t *testing.T) {
	sep := string(filepath.Separator)
	root := sep + "a" + sep + "b"
	for candidate, want := range map[string]bool{
		root:                              true,
		root + sep + "c":                  true,
		root + sep + "..c":                true,
		sep + "a":                         false,
		sep + "a" + sep + "bc":            false,
		sep + "a" + sep + "x" + sep + "b": false,
	} {
		if got := relationContained(root, candidate); got != want {
			t.Errorf("%s: %v", candidate, got)
		}
	}
}

func TestDecodeTempPath(t *testing.T) {
	temp := utf16.Encode([]rune(`C:\Users\agent\AppData\Local\Temp\`))
	buffer := make([]uint16, tempPathBufferChars)
	copy(buffer, temp)
	if got, err := decodeTempPath(buffer, uint32(len(temp)), 0); err != nil || got != `C:\Users\agent\AppData\Local\Temp\` {
		t.Fatal(got, err)
	}
	var win32Err *win32process.Win32Error
	if _, err := decodeTempPath(buffer, 0, 5); !errors.As(err, &win32Err) || win32Err.API != "GetTempPathW" || win32Err.Win32Code != 5 {
		t.Fatal(err)
	}
	_, err := decodeTempPath(buffer, 600, 0)
	if !errors.As(err, &win32Err) || win32Err.Win32Code != ERROR_INSUFFICIENT_BUFFER ||
		!strings.Contains(err.Error(), "required 600 chars exceed the 261-char buffer; nothing was written") {
		t.Fatal(err)
	}
}

func TestDecodeInheritedDescriptor(t *testing.T) {
	block, err := win32process.EncodeInheritedControlStdio(func(uint64) uint32 { return 3 }, win32process.InheritedControlStdio{
		Stdin: 1, Stdout: 2, Stderr: 3, ControlFileDescriptor: 7, ControlHandle: 0x1234,
	})
	if err != nil {
		t.Fatal(err)
	}
	if handle, err := decodeInheritedDescriptor(block, 7, "control"); err != nil || handle != 0x1234 {
		t.Fatal(handle, err)
	}
	for _, fd := range []int{5, 8} {
		if _, err := decodeInheritedDescriptor(block, fd, "control"); err == nil ||
			!strings.Contains(err.Error(), "uv_get_osfhandle returned an invalid handle for target control fd") {
			t.Fatal(fd, err)
		}
	}
	if _, err := decodeInheritedDescriptor(nil, 7, "control"); err == nil {
		t.Fatal("no block")
	}
}

// craftSid is one SID: revision@0, subAuthorityCount@1, identifierAuthority@2 (6 bytes), subauthorities@8.
func craftSid(revision, count byte, authority []byte, subauthorities ...uint32) []byte {
	if authority == nil {
		authority = []byte{0, 0, 0, 0, 0, 5}
	}
	sid := make([]byte, 8+4*len(subauthorities))
	sid[0], sid[1] = revision, count
	copy(sid[2:8], authority)
	for i, value := range subauthorities {
		binary.LittleEndian.PutUint32(sid[8+4*i:], value)
	}
	return sid
}

func craftLowLabelSid() []byte { return craftSid(1, 0, []byte{0, 0, 0, 0, 0, 16}) }
func craftWorldSid() []byte    { return craftSid(1, 0, []byte{0, 0, 0, 0, 0, 1}) }

// writeAce writes one 16-byte ACE (AceType@0, AceFlags@1, AceSize@2, Mask@4, inline SID@8).
func writeAce(acl []byte, offset int, aceType byte, mask uint32, sid []byte, match bool, inheritance byte) {
	acl[offset], acl[offset+1] = aceType, inheritance
	binary.LittleEndian.PutUint16(acl[offset+2:], 16)
	binary.LittleEndian.PutUint32(acl[offset+4:], mask)
	for b := 0; b < 8; b++ {
		switch {
		case match:
			acl[offset+8+b] = sid[b]
		case b == 0:
			acl[offset+8+b] = 9
		default:
			acl[offset+8+b] = 0
		}
	}
}

func aclHeader(size, count int, capacity int) []byte {
	acl := make([]byte, capacity)
	acl[0] = 2
	binary.LittleEndian.PutUint16(acl[2:], uint16(size))
	binary.LittleEndian.PutUint16(acl[4:], uint16(count))
	return acl
}

func craftAcl(aceType byte, mask uint32, sid []byte, match bool) []byte {
	acl := aclHeader(24, 1, 32)
	writeAce(acl, 8, aceType, mask, sid, match, SUB_CONTAINERS_AND_OBJECTS_INHERIT)
	return acl
}

func craftPair(grantSid, world []byte, denyType byte, denyMask uint32, denyMatches, grantMatches bool) []byte {
	acl := aclHeader(40, 2, 64)
	writeAce(acl, 8, denyType, denyMask, world, denyMatches, CONTAINER_INHERIT_ACE)
	writeAce(acl, 24, ACCESS_ALLOWED_ACE_TYPE, GRANT_MASK, grantSid, grantMatches, SUB_CONTAINERS_AND_OBJECTS_INHERIT)
	return acl
}

func craftGrantedAcl(sid, world []byte, grantMatches, includeDeny bool) []byte {
	if !includeDeny {
		acl := aclHeader(24, 1, 64)
		writeAce(acl, 8, ACCESS_ALLOWED_ACE_TYPE, GRANT_MASK, sid, grantMatches, SUB_CONTAINERS_AND_OBJECTS_INHERIT)
		return acl
	}
	return craftPair(sid, world, ACCESS_DENIED_ACE_TYPE, FILE_DELETE_CHILD, true, grantMatches)
}

func craftAclWithLabel(sid []byte, match bool) []byte {
	return craftAcl(SYSTEM_MANDATORY_LABEL_ACE_TYPE, SYSTEM_MANDATORY_LABEL_NO_WRITE_UP, sid, match)
}

func TestSameSidAtBoundedComparison(t *testing.T) {
	if sameSidAt(craftSid(1, 0, nil), 0, craftSid(2, 0, nil), 0) {
		t.Fatal("revision mismatch")
	}
	if sameSidAt(craftSid(1, 1, nil, 42), 0, craftSid(1, 2, nil, 42, 43), 0) {
		t.Fatal("count mismatch")
	}
	if sameSidAt(craftSid(1, SID_MAX_SUB_AUTHORITIES+1, nil), 0, craftSid(1, SID_MAX_SUB_AUTHORITIES+1, nil), 0) {
		t.Fatal("implausible count")
	}
	if sameSidAt(craftSid(1, 0, []byte{0, 0, 0, 0, 0, 5}), 0, craftSid(1, 0, []byte{0, 0, 0, 0, 0, 6}), 0) {
		t.Fatal("authority mismatch")
	}
	sid := craftSid(1, 1, nil, 42)
	left := append([]byte{0x11, 0x11, 0x11, 0x11}, sid...)
	right := append([]byte{0x22, 0x22, 0x22, 0x22}, sid...)
	if !sameSidAt(left, 4, right, 4) || sameSidAt(left, 0, right, 0) {
		t.Fatal("offsets")
	}
	if sameSidAt(sid[:9], 0, sid, 0) {
		t.Fatal("truncated SID must not match")
	}
}

func TestExactSkipAndAclWalkDefenses(t *testing.T) {
	sid := craftSid(1, 0, nil)
	low := craftLowLabelSid()
	world := craftWorldSid()
	if !grantIsStanding(craftGrantedAcl(sid, world, true, true), craftAclWithLabel(low, true), sid, low, world) {
		t.Fatal("the standing exact ACE, deny, and label skip the apply")
	}
	for name, c := range map[string][2][]byte{
		"earlier build without the deny": {craftGrantedAcl(sid, world, true, false), craftAclWithLabel(low, true)},
		"deny names another trustee":     {craftPair(sid, world, ACCESS_DENIED_ACE_TYPE, FILE_DELETE_CHILD, false, true), craftAclWithLabel(low, true)},
		"deny of another right":          {craftPair(sid, world, ACCESS_DENIED_ACE_TYPE, GRANT_MASK, true, true), craftAclWithLabel(low, true)},
		"allow ACE as the deny":          {craftPair(sid, world, ACCESS_ALLOWED_ACE_TYPE, FILE_DELETE_CHILD, true, true), craftAclWithLabel(low, true)},
		"label ACL absent":               {craftGrantedAcl(sid, world, true, true), nil},
		"label names another level":      {craftGrantedAcl(sid, world, true, true), craftAclWithLabel(low, false)},
		"standing ACE names another SID": {craftGrantedAcl(sid, world, false, true), craftAclWithLabel(low, true)},
		"no DACL":                        {nil, craftAclWithLabel(low, true)},
		"tiny DACL":                      {aclHeader(4, 1, 32), craftAclWithLabel(low, true)},
		"huge DACL":                      {aclHeader(0xffff, 1, 32), craftAclWithLabel(low, true)},
	} {
		if grantIsStanding(c[0], c[1], sid, low, world) {
			t.Errorf("%s: must fall back to the merge path", name)
		}
	}
	// An ACE size that runs past AclSize stops the walk.
	lying := aclHeader(8, 1, 32)
	binary.LittleEndian.PutUint16(lying[10:], 100)
	if hasExactGrant(lying, sid) {
		t.Fatal("lying ACE size")
	}
}

func TestRevokeLabelHandling(t *testing.T) {
	sid := craftSid(1, 0, nil)
	other := craftSid(1, 0, []byte{0, 0, 0, 0, 0, 6})
	world := craftWorldSid()
	if revokeLabelEdit(craftPair(other, world, ACCESS_DENIED_ACE_TYPE, FILE_DELETE_CHILD, true, true), sid) != labelKeep {
		t.Fatal("keeps the shared Low label while another capability grant stands")
	}
	if revokeLabelEdit(craftGrantedAcl(sid, world, true, true), sid) != labelClear {
		t.Fatal("clears the label once the last grant is revoked")
	}
	if revokeLabelEdit(aclHeader(4, 1, 32), sid) != labelClear {
		t.Fatal("malformed tiny DACL")
	}
	lying := aclHeader(8, 1, 32)
	binary.LittleEndian.PutUint16(lying[10:], 100)
	if revokeLabelEdit(lying, sid) != labelClear {
		t.Fatal("lying ACE size")
	}
}

func TestGrantMaskAndLockPath(t *testing.T) {
	if GRANT_MASK&DELETE == 0 || GRANT_MASK&FILE_DELETE_CHILD == 0 || GRANT_MASK&0x00040000 != 0 || GRANT_MASK&0x00080000 != 0 {
		t.Fatalf("GRANT_MASK = %#x", GRANT_MASK)
	}
	if GRANT_MASK != 0x0011_0156 {
		t.Fatalf("GRANT_MASK = %#x", GRANT_MASK)
	}
	a := lockFilePath("/tmp", `C:\Work\Repo`)
	b := lockFilePath("/tmp", `c:\work\repo`)
	if a != b || !regexp.MustCompile(`dsh-acl-locks[\\/][0-9a-f]{16}\.lock$`).MatchString(a) {
		t.Fatal(a, b)
	}
}

func TestRestrictingSidLists(t *testing.T) {
	if got, _ := restrictingSidList("read-only", "logon", "world", []string{"ws"}); !slices.Equal(got, []string{"logon", "world"}) {
		t.Fatal(got)
	}
	if got, _ := restrictingSidList("workspace-write", "logon", "world", []string{"ws", "tmp"}); !slices.Equal(got, []string{"logon", "world", "ws", "tmp"}) {
		t.Fatal(got)
	}
	if _, err := restrictingSidList[string]("workspace-write", "logon", "world", nil); err == nil ||
		err.Error() != "createRestrictedToken: workspace-write restricting list requires at least one write SID" {
		t.Fatal(err)
	}
}

func TestAclSandboxConstructorValidation(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "missing")
	if _, err := NewAclSandbox(AclSandboxOptions{WritableDirs: []string{missing}, TempDir: NoTempDir(), Mode: ModeReadOnly}); err == nil ||
		!strings.Contains(err.Error(), "writable dir does not exist") {
		t.Fatal(err)
	}
	dir := t.TempDir()
	// Resolve the relative spelling against a cwd on the same volume (on CI
	// the checkout and the temp dir sit on different drives, where no relative
	// path exists).
	t.Chdir(filepath.Dir(dir))
	wd, _ := os.Getwd()
	relative, err := filepath.Rel(wd, dir)
	if err != nil {
		t.Fatal(err)
	}
	sandbox, err := NewAclSandbox(AclSandboxOptions{WritableDirs: []string{relative}, TempDir: NoTempDir(), Mode: ModeReadOnly})
	if err != nil || !slices.Equal(sandbox.WritableDirs, []string{dir}) || sandbox.Mode != ModeReadOnly {
		t.Fatal(sandbox, err)
	}
	if _, known := sandbox.TempDir(); known {
		t.Fatal("temp dir is undefined before init")
	}
	workspace, temp := t.TempDir(), t.TempDir()
	for _, c := range []struct {
		options AclSandboxOptions
		want    string
	}{
		{AclSandboxOptions{WritableDirs: []string{workspace}, TempDir: PrivateTempDir(temp), Mode: ModeReadOnly}, "read-only does not accept a temp directory"},
		{AclSandboxOptions{WritableDirs: []string{workspace}, TempDir: NoTempDir(), WriteSid: "S-1-4-9000-1", Mode: ModeReadOnly}, "read-only does not accept write SIDs"},
		{AclSandboxOptions{WritableDirs: []string{workspace}, TempDir: NoTempDir(), TempWriteSid: "S-1-4-9000-1-1", Mode: ModeReadOnly}, "read-only does not accept write SIDs"},
		{AclSandboxOptions{WritableDirs: []string{workspace}, TempDir: NoTempDir(), WriteSid: "S-1-4-9000-2", TempWriteSid: "S-1-4-9000-2-1", Mode: ModeWorkspaceWrite}, "temp write SID requires a temp directory"},
		{AclSandboxOptions{WritableDirs: []string{workspace}, TempDir: NoTempDir(), Mode: ModeWorkspaceWrite}, "workspace-write requires a write SID"},
		{AclSandboxOptions{WritableDirs: []string{workspace}, WriteSid: "S-1-4-1-2", Mode: ModeWorkspaceWrite}, "requires an explicit private temp directory or null"},
		{AclSandboxOptions{WritableDirs: []string{workspace}, TempDir: PrivateTempDir(temp), WriteSid: "S-1-4-1-2", Mode: ModeWorkspaceWrite}, "with temp requires a temp write SID"},
		{AclSandboxOptions{WritableDirs: []string{workspace}, TempDir: PrivateTempDir(temp), WriteSid: "S-1-4-1-2", TempWriteSid: "S-1-4-1-2", Mode: ModeWorkspaceWrite}, "must be distinct"},
	} {
		if _, err := NewAclSandbox(c.options); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v", c.want, err)
		}
	}
	ok, err := NewAclSandbox(AclSandboxOptions{WritableDirs: []string{workspace}, TempDir: PrivateTempDir(temp), WriteSid: "S-1-4-1-2", TempWriteSid: "S-1-4-1-2-1", Mode: ModeWorkspaceWrite})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ok.Spawn(AclSandboxSpawnOptions{Command: "x"}); err == nil || err.Error() != "AclSandbox is not initialized: call init() first" {
		t.Fatal(err)
	}
	if err := ok.Dispose(); err != nil {
		t.Fatal("dispose before init is a no-op")
	}
	// Init's temp resolution rejects an overlapping private temp before any grant.
	nested := filepath.Join(workspace, "tmp")
	_ = os.Mkdir(nested, 0o755)
	overlapping, _ := NewAclSandbox(AclSandboxOptions{WritableDirs: []string{workspace}, TempDir: PrivateTempDir(nested), WriteSid: "S-1-4-1-2", TempWriteSid: "S-1-4-1-2-1", Mode: ModeWorkspaceWrite})
	if _, err := overlapping.resolveTempDir(); err == nil || !strings.Contains(err.Error(), "must be disjoint") {
		t.Fatal(err)
	}
	gone, _ := NewAclSandbox(AclSandboxOptions{WritableDirs: []string{workspace}, TempDir: PrivateTempDir(missing), WriteSid: "S-1-4-1-2", TempWriteSid: "S-1-4-1-2-1", Mode: ModeWorkspaceWrite})
	if _, err := gone.resolveTempDir(); err == nil || !strings.Contains(err.Error(), "AclSandbox temp dir does not exist or is not a directory") {
		t.Fatal(err)
	}
	ok.native = &nativeState{}
	if _, err := ok.Spawn(AclSandboxSpawnOptions{Command: "x", ControlFileDescriptor: 7}); err == nil || err.Error() != "control pipe requires inherited stdio" {
		t.Fatal(err)
	}
	ok.native = nil
}

func TestRunnerSideFailures(t *testing.T) {
	workspace, temp := t.TempDir(), t.TempDir()
	missing := filepath.Join(temp, "missing")
	for _, c := range []struct {
		argv []string
		want string
	}{
		{[]string{"--workspace", workspace, "--temp", temp, "--mode", "workspace-write"}, "missing command after --"},
		{[]string{"--workspace"}, "missing value after --workspace"},
		{[]string{"--bogus", "x"}, "unknown argument: --bogus"},
		{[]string{"--temp", temp, "--mode", "read-only", "--", "cmd"}, "missing --workspace"},
		{[]string{"--workspace", workspace, "--mode", "read-only", "--", "cmd"}, "missing --temp"},
		{[]string{"--workspace", workspace, "--temp", temp, "--", "cmd"}, "unknown mode: undefined"},
		{[]string{"--workspace", workspace, "--temp", temp, "--mode", "write", "--", "cmd"}, "unknown mode: write"},
		{[]string{"--workspace", missing, "--temp", temp, "--mode", "read-only", "--", "cmd"}, "--workspace is not an existing directory: " + missing},
		{[]string{"--workspace", workspace, "--temp", missing, "--mode", "read-only", "--", "cmd"}, "--temp is not an existing directory: " + missing},
		{[]string{"--workspace", workspace, "--temp", temp, "--mode", "read-only", "--write-sid", "S-1-4-1-2", "--", "cmd"}, "read-only does not accept --write-sid or --temp-write-sid"},
		{[]string{"--workspace", workspace, "--temp", temp, "--mode", "workspace-write", "--write-sid", WorkspaceWriteSid(workspace), "--", "cmd"}, "workspace-write requires --write-sid and --temp-write-sid together"},
		{[]string{"--workspace", workspace, "--temp", workspace, "--mode", "workspace-write", "--", "cmd"}, "Windows ACL temp root must be outside the workspace"},
	} {
		var stderr bytes.Buffer
		if code := RunnerMain(c.argv, &stderr); code != RunnerFailureExit {
			t.Errorf("%v: exit %d", c.argv, code)
		}
		if line := stderr.String(); !strings.HasPrefix(line, "windows-acl-run: ") || !strings.Contains(line, c.want) || strings.Count(line, "\n") != 1 {
			t.Errorf("%v: stderr %q", c.argv, line)
		}
	}
}

func TestRegistersTheBundledAclDiagnosisSkill(t *testing.T) {
	root := cordis.Root()
	if _, err := root.Plugin(skill.Plugin{}, nil); err != nil {
		t.Fatal(err)
	}
	registry, _ := root.Get(skill.Key)
	fiber, err := root.Inject([]string{skill.ServiceName}, func(inner cordis.Context) error { return RegisterAclDiagnosisSkill(inner) })
	if err != nil {
		t.Fatal(err)
	}
	catalog, err := registry.List(skill.SkillViewOptions{})
	if err != nil || len(catalog) != 1 || catalog[0].Name != ACL_DIAGNOSIS_SKILL {
		t.Fatal(catalog, err)
	}
	entry := catalog[0]
	if len(entry.Description) == 0 || len(entry.Description) > 500 || entry.Source != "bundled" || entry.Provider != "dsh-windows-acl" ||
		entry.Invocation != (skill.SkillInvocationPolicy{ModelInvocable: true, UserInvocable: true}) {
		t.Fatal(entry)
	}
	loaded, err := registry.Get(ACL_DIAGNOSIS_SKILL, skill.SkillViewOptions{})
	if err != nil || loaded.ResourceBase == nil || loaded.ResourceBase.Kind != "directory" {
		t.Fatal(loaded, err)
	}
	resources := loaded.ResourceBase.Path
	copied, _ := os.ReadFile(filepath.Join(resources, "scripts", "diagnose-windows-sandbox-acl.ps1"))
	packaged, _ := os.ReadFile(filepath.Join("assets", "diagnose-windows-sandbox-acl", "scripts", "diagnose-windows-sandbox-acl.ps1"))
	if len(packaged) == 0 || !bytes.Equal(copied, packaged) {
		t.Fatal("script copy differs from the packaged asset")
	}
	if !strings.Contains(loaded.Content, `scripts\diagnose-windows-sandbox-acl.ps1`) || len(loaded.Content) >= 7000 {
		t.Fatal(len(loaded.Content))
	}
	for _, c := range []struct{ raw, want string }{
		{"# Invalid skill", "has no YAML frontmatter"},
		{"---\nnull\n---\nBody", "has no description"},
		{"---\ndescription: \"\"\n---\nBody", "has no description"},
	} {
		if err := os.WriteFile(filepath.Join(resources, "SKILL.md"), []byte(c.raw), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := registry.Get(ACL_DIAGNOSIS_SKILL, skill.SkillViewOptions{}); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Fatal(c.raw, err)
		}
	}
	fiber.Dispose()
	if listed, _ := registry.List(skill.SkillViewOptions{}); len(listed) != 0 {
		t.Fatal(listed)
	}
	if _, err := os.Stat(resources); !os.IsNotExist(err) {
		t.Fatal("resource directory survives disposal")
	}
}
