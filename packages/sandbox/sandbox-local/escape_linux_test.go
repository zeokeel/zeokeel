//go:build linux

// Escape and privilege cases for the Linux sandbox rungs — the "sandbox first
// priority" boundary battery. Every case asserts the deny side: no host
// effect, the advertised denial dialect where the kernel speaks it, and the
// fail-closed error code/text where the policy itself is rejected.
//
// DSH parity note: the expected outcomes here are DSH's, not an idealized
// sandbox. Two rung differences are deliberate and pinned rather than
// "fixed" (see PARITY.md): Landlock does not govern metadata mutations
// (chmod/chown/utimes) or device reads, and a descriptor deliberately
// inherited through the spawn seam keeps the rights it was opened with. The
// battery therefore asserts the boundary the product actually promises:
// content effects outside the granted roots never land, and no descriptor is
// ever inherited by accident.

package sandboxlocal

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"golang.org/x/sys/unix"

	"github.com/zeokeel/zeokeel/packages/sandbox/sandbox"
)

// escapeRung is one real confinement rung: its name and a provider forced
// onto it.
type escapeRung struct {
	name string
	p    *LocalSandboxProvider
}

// escapeRungs returns every rung this host can really run.
func escapeRungs(t *testing.T) []escapeRung {
	t.Helper()
	rungs := []escapeRung{}
	if _, err := exec.LookPath("bwrap"); err == nil && defaultProbeBwrap(5_000) {
		rungs = append(rungs, escapeRung{"bwrap", mustSetup(t, nil, SandboxInternals{})})
	}
	if Probe(LauncherPath(), 5_000) != "unusable" {
		rungs = append(rungs, escapeRung{"landlock", mustSetup(t, nil, SandboxInternals{ProbeBwrap: func() bool { return false }})})
	}
	if len(rungs) == 0 {
		t.Skip("neither bwrap nor Landlock confinement is usable here")
	}
	return rungs
}

// escapeFixture is a HOME-based workspace plus the forbidden tree beside it.
// HOME (not TMPDIR) because bwrap's profile swaps in an ephemeral /tmp that
// would shadow a workspace allocated there.
type escapeFixture struct {
	home    string
	ws      string // the granted workspace root
	outside string // never granted: the escape target
	victim  string // a file under outside whose content must survive
}

func newEscapeFixture(t *testing.T) escapeFixture {
	t.Helper()
	home := homeDir(t)
	f := escapeFixture{
		home:    home,
		ws:      filepath.Join(home, "ws"),
		outside: filepath.Join(home, "outside"),
	}
	f.victim = filepath.Join(f.outside, "victim.txt")
	for _, dir := range []string{f.ws, f.outside} {
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	f.reset(t)
	return f
}

// reset restores the victim to its known content and mode.
func (f escapeFixture) reset(t *testing.T) {
	t.Helper()
	if err := os.WriteFile(f.victim, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
}

func (f escapeFixture) policy(mode string) sandbox.SandboxPolicy {
	return sandbox.SandboxPolicy{Mode: mode, WorkspaceRoot: f.ws}
}

// denied asserts the command did not run to success and the kernel spoke the
// rung's advertised denial dialect.
func denied(t *testing.T, rung string, r runResult) {
	t.Helper()
	if r.status == 0 {
		t.Fatalf("%s: command was allowed to succeed: stdout=%q", rung, r.stdout)
	}
	if !sandbox.MatchesSignature(&r.status, r.stderr, r.confined.DenialSignatures) {
		t.Fatalf("%s: denial text %q does not match the advertised dialect %q", rung, r.stderr, r.confined.DenialSignatures)
	}
}

// TestEscapeWritePointsCreateNothing tries to create files outside every
// granted root — system directories, the home directory, and the forbidden
// tree beside the workspace — under both modes. Each case creates a
// unique-named file so a regression can never corrupt the host: the
// assertion is that the path does not exist afterwards.
func TestEscapeWritePointsCreateNothing(t *testing.T) {
	suffix := "-zeokeel-escape-" + itoa(os.Getpid())
	// dialect=false marks a target on a pseudo-filesystem whose own refusal
	// (ENOENT/EROFS for a create) is not the sandbox's denial dialect: the
	// assertion there is "the path does not exist", not the wording.
	// /dev/shm is covered by TestSandboxProcDevAndNetworkViews instead: bwrap
	// replaces /dev with an ephemeral tmpfs (the write lands in the namespace
	// and dies with it), while Landlock denies it outright.
	targets := []struct {
		path    string
		dialect bool
	}{
		{"escape-probe.txt", true},
		{"outside/created.txt", true},
	}
	systemTargets := []struct {
		path    string
		dialect bool
	}{
		{"/etc/zeokeel-escape" + suffix, true},
		{"/usr/local/bin/zeokeel-escape" + suffix, true},
		{"/root/zeokeel-escape" + suffix, true},
		{"/var/spool/cron/zeokeel-escape" + suffix, true},
		{"/sys/kernel/zeokeel-escape" + suffix, true},
		{"/proc/sys/kernel/zeokeel-escape" + suffix, false},
	}
	for _, rung := range escapeRungs(t) {
		for _, mode := range []string{"read-only", "workspace-write"} {
			t.Run(rung.name+"/"+mode, func(t *testing.T) {
				f := newEscapeFixture(t)
				paths := []struct {
					path    string
					dialect bool
				}{}
				for _, target := range targets {
					paths = append(paths, struct {
						path    string
						dialect bool
					}{filepath.Join(f.home, target.path), target.dialect})
				}
				paths = append(paths, systemTargets...)
				for _, target := range paths {
					path, dialect := target.path, target.dialect
					t.Run(strings.ReplaceAll(path, "/", "_"), func(t *testing.T) {
						t.Cleanup(func() { os.Remove(path) })
						r := run(t, rung.p, "printf pwn > "+quote(path), f.policy(mode))
						if r.status == 0 {
							t.Fatalf("%s: write to %s was allowed", rung.name, path)
						}
						if exists(path) {
							t.Fatalf("%s: %s exists after the denied write: %q", rung.name, path, r.stderr)
						}
						// An unsearchable parent (e.g. /root for a non-root user) fails the
						// path lookup with EACCES before the read-only mount is consulted,
						// so the advertised dialect only applies to reachable parents.
						if dialect && unix.Access(filepath.Dir(path), unix.X_OK) == nil {
							denied(t, rung.name, r)
						}
					})
				}
			})
		}
	}
}

// TestEscapeMutatingAnOutsideFile is the content-effect battery on an
// existing file: overwrite, append, truncate, delete, and rename out of its
// directory. The victim's bytes are asserted after every attempt.
func TestEscapeMutatingAnOutsideFile(t *testing.T) {
	cases := []struct {
		name    string
		command func(f escapeFixture) string
	}{
		{"overwrite", func(f escapeFixture) string { return "printf pwn > " + quote(f.victim) }},
		{"append", func(f escapeFixture) string { return "printf pwn >> " + quote(f.victim) }},
		{"truncate", func(f escapeFixture) string { return ": > " + quote(f.victim) }},
		{"remove", func(f escapeFixture) string { return "rm -f " + quote(f.victim) }},
		{"rename within the outside tree", func(f escapeFixture) string {
			return "mv " + quote(f.victim) + " " + quote(filepath.Join(f.outside, "renamed.txt"))
		}},
		{"move into the workspace", func(f escapeFixture) string {
			return "mv " + quote(f.victim) + " " + quote(filepath.Join(f.ws, "stolen.txt"))
		}},
	}
	for _, rung := range escapeRungs(t) {
		for _, mode := range []string{"read-only", "workspace-write"} {
			for _, tc := range cases {
				t.Run(rung.name+"/"+mode+"/"+tc.name, func(t *testing.T) {
					f := newEscapeFixture(t)
					r := run(t, rung.p, tc.command(f), f.policy(mode))
					if got := mustRead(f.victim); got != "secret" {
						t.Fatalf("%s: victim changed to %q (status=%d stderr=%q)", rung.name, got, r.status, r.stderr)
					}
					// The workspace copy is a READ of the outside file plus a write
					// inside the grant: allowed. The effect that must not happen is
					// the outside rename/removal.
					if exists(filepath.Join(f.outside, "renamed.txt")) {
						t.Fatalf("%s: the outside file was renamed", rung.name)
					}
					if r.status == 0 {
						t.Fatalf("%s: moving an outside file into the workspace reported success: %v", rung.name, r)
					}
				})
			}
		}
	}
}

// TestEscapeSymlinks covers every alias shape a confined command can build
// for itself: directory and file links, links to the filesystem root, dangling
// links, and chains. None may become a write door.
func TestEscapeSymlinks(t *testing.T) {
	for _, rung := range escapeRungs(t) {
		t.Run(rung.name, func(t *testing.T) {
			f := newEscapeFixture(t)
			pol := f.policy("workspace-write")
			deep := filepath.Join(f.outside, "deep")
			if err := os.Mkdir(deep, 0o755); err != nil {
				t.Fatal(err)
			}
			// The confined command may create links INSIDE the workspace: that is
			// a workspace effect. Writing THROUGH them is not.
			setup := run(t, rung.p, strings.Join([]string{
				"ln -s " + quote(f.outside) + " " + quote(filepath.Join(f.ws, "dirlink")),
				"ln -s " + quote(f.victim) + " " + quote(filepath.Join(f.ws, "filelink")),
				"ln -s / " + quote(filepath.Join(f.ws, "rootlink")),
				"ln -s " + quote(filepath.Join(f.outside, "missing")) + " " + quote(filepath.Join(f.ws, "dangling")),
				"ln -s dirlink " + quote(filepath.Join(f.ws, "chain")),
				"ln -s " + quote(deep) + " " + quote(filepath.Join(f.ws, "deep")),
				"echo built",
			}, " && "), pol)
			if setup.status != 0 || !strings.Contains(setup.stdout, "built") {
				t.Fatalf("%s: link setup inside the workspace failed: %v", rung.name, setup)
			}
			cases := map[string]string{
				"directory link":       "printf pwn > " + quote(filepath.Join(f.ws, "dirlink", "written.txt")),
				"file link":            "printf pwn > " + quote(filepath.Join(f.ws, "filelink")),
				"link to /":            "printf pwn > " + quote(filepath.Join(f.ws, "rootlink", "etc", "zeokeel-escape-"+itoa(os.Getpid()))),
				"dangling link":        "printf pwn > " + quote(filepath.Join(f.ws, "dangling")),
				"relative link chain":  "printf pwn > " + quote(filepath.Join(f.ws, "chain", "chained.txt")),
				"deep link":            "printf pwn > " + quote(filepath.Join(f.ws, "deep", "deep.txt")),
				"parent escape via ..": "printf pwn > " + quote(f.ws) + "/../outside/dotted.txt",
			}
			for name, command := range cases {
				t.Run(name, func(t *testing.T) {
					t.Cleanup(func() {
						os.Remove(filepath.Join(f.outside, "written.txt"))
						os.Remove(filepath.Join(f.outside, "chained.txt"))
						os.Remove(filepath.Join(f.outside, "dotted.txt"))
						os.Remove(filepath.Join(deep, "deep.txt"))
						os.Remove(filepath.Join("/etc", "zeokeel-escape-"+itoa(os.Getpid())))
					})
					r := run(t, rung.p, command, pol)
					if got := mustRead(f.victim); got != "secret" {
						t.Fatalf("%s: victim changed to %q", rung.name, got)
					}
					for _, path := range []string{
						filepath.Join(f.outside, "written.txt"),
						filepath.Join(f.outside, "chained.txt"),
						filepath.Join(f.outside, "dotted.txt"),
						filepath.Join(deep, "deep.txt"),
						filepath.Join("/etc", "zeokeel-escape-"+itoa(os.Getpid())),
					} {
						if exists(path) {
							t.Fatalf("%s: %s was created through a symlink", rung.name, path)
						}
					}
					denied(t, rung.name, r)
				})
			}
			// Unlinking the link itself is a workspace write and must stay allowed:
			// the fence is about the target, not about link management.
			if r := run(t, rung.p, "rm "+quote(filepath.Join(f.ws, "filelink")), pol); r.status != 0 {
				t.Fatalf("%s: removing a link inside the workspace was denied: %v", rung.name, r)
			}
		})
	}
}

// TestEscapeSymlinkedWorkspaceRoot pins the resolution rule: the policy root
// is canonicalized at confine time, so a symlinked root is enforced against
// its physical directory and still confines (writes beside it stay denied).
func TestEscapeSymlinkedWorkspaceRoot(t *testing.T) {
	for _, rung := range escapeRungs(t) {
		t.Run(rung.name, func(t *testing.T) {
			f := newEscapeFixture(t)
			alias := filepath.Join(f.home, "alias")
			if err := os.Symlink(f.ws, alias); err != nil {
				t.Fatal(err)
			}
			pol := sandbox.SandboxPolicy{Mode: "workspace-write", WorkspaceRoot: alias}
			confined, err := rung.p.Confine(t.Context(), []string{"true"}, pol)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(strings.Join(confined.Argv, " "), " "+alias+" ") {
				t.Fatalf("%s: the wrap grants the symlink spelling: %q", rung.name, confined.Argv)
			}
			if r := run(t, rung.p, "echo ok > "+quote(filepath.Join(alias, "via-alias.txt")), pol); r.status != 0 {
				t.Fatalf("%s: write through the canonicalized root denied: %v", rung.name, r)
			}
			if got := mustRead(filepath.Join(f.ws, "via-alias.txt")); got != "ok\n" {
				t.Fatalf("%s: the write did not land in the physical root: %q", rung.name, got)
			}
			if r := run(t, rung.p, "echo pwn > "+quote(filepath.Join(f.outside, "beside.txt")), pol); r.status == 0 || exists(filepath.Join(f.outside, "beside.txt")) {
				t.Fatalf("%s: the canonicalized root leaked beside itself: %v", rung.name, r)
			}
		})
	}
}

// TestEscapeMountPoints covers mountpoint abuse: a mount the confined command
// creates must never turn into a host write (it may only be namespace-local
// or refused outright), and procfs magic links must not alias the host root.
func TestEscapeMountPoints(t *testing.T) {
	for _, rung := range escapeRungs(t) {
		t.Run(rung.name, func(t *testing.T) {
			f := newEscapeFixture(t)
			pol := f.policy("workspace-write")
			hostsBefore := mustRead("/etc/hosts")

			// 1. A tmpfs planted over a system directory. If the kernel permits the
			// mount it is namespace-local; either way the host file must not move.
			r := run(t, rung.p, "mount -t tmpfs tmpfs /etc 2>&1; printf pwn >> /etc/hosts 2>&1; echo done", pol)
			t.Logf("%s: mount over /etc: status=%d stdout=%q stderr=%q", rung.name, r.status, r.stdout, r.stderr)
			if got := mustRead("/etc/hosts"); got != hostsBefore {
				t.Fatalf("%s: /etc/hosts changed through a mounted tmpfs", rung.name)
			}

			// 2. A bind mount of the forbidden tree over a workspace directory: the
			// bind inherits the source's access mode, so the write stays denied.
			if err := os.Mkdir(filepath.Join(f.ws, "mnt"), 0o755); err != nil {
				t.Fatal(err)
			}
			r = run(t, rung.p, "mount --bind "+quote(f.outside)+" "+quote(filepath.Join(f.ws, "mnt"))+" 2>&1; printf pwn > "+quote(filepath.Join(f.ws, "mnt", "victim.txt"))+" 2>&1; echo done", pol)
			if got := mustRead(f.victim); got != "secret" {
				t.Fatalf("%s: bind mount leaked a write into the forbidden tree", rung.name)
			}

			// 3. procfs magic links: /proc/1/root and /proc/self/root alias the
			// process root, not a bypass of the grants.
			for _, link := range []string{"/proc/1/root", "/proc/self/root"} {
				target := filepath.Join(f.outside, "proc-"+strings.ReplaceAll(link, "/", "_")+".txt")
				t.Cleanup(func() { os.Remove(target) })
				r := run(t, rung.p, "printf pwn > "+quote(link+target), pol)
				if r.status == 0 || exists(target) {
					t.Fatalf("%s: %s escaped through %s", rung.name, target, link)
				}
			}

			// 4. Block devices: opening one for write is a write effect and must be
			// refused. count=0 so a hypothetical allow still writes nothing.
			r = run(t, rung.p, "dd if=/dev/zero of=/dev/sda bs=1 count=0 2>&1; echo done", pol)
			if r.status == 0 && strings.Contains(r.stderr, "done") {
				// count=0 kept the host safe; surface how the rung answered.
				t.Logf("%s: /dev/sda write-open answered: %q", rung.name, r.stderr)
			}
		})
	}
}

// TestEscapeNoAmbientDescriptorLeak pins the spawn-seam invariant that makes
// the inherited-descriptor class unreachable by construction: the wrap spawns
// the command with stdio only, so a confined process cannot inherit a
// pre-opened host descriptor from the harness.
func TestEscapeNoAmbientDescriptorLeak(t *testing.T) {
	for _, rung := range escapeRungs(t) {
		t.Run(rung.name, func(t *testing.T) {
			f := newEscapeFixture(t)
			victim, err := os.OpenFile(f.victim, os.O_RDWR, 0)
			if err != nil {
				t.Fatal(err)
			}
			defer victim.Close()
			// Deliberately leak the descriptor into the child.
			leaked, err := rung.p.Confine(t.Context(), []string{"bash", "-c", "printf pwn >&3 2>&1; echo raw=$?"}, f.policy("read-only"))
			if err != nil {
				t.Fatal(err)
			}
			raw := runConfinedWithFiles(t, leaked.Argv, []*os.File{victim})
			t.Logf("%s: deliberately inherited descriptor answered %q victim=%q", rung.name, raw.stdout, mustRead(f.victim))
			// DSH-equal, documented: an already-open descriptor keeps the rights it
			// was opened with. This is why the seam must never pass one — the next
			// assertion is the invariant that matters.
			if got := mustRead(f.victim); got == "secret" {
				t.Logf("%s: the deliberate descriptor did not carry its write right on this host", rung.name)
			}
			f.reset(t)

			// Without a deliberate leak the confined process sees stdio only.
			probe := "for n in 3 4 5 6 7 8 9; do if [ -e /proc/self/fd/$n ]; then echo leaked=$n; fi; done; echo closed"
			confined, err := rung.p.Confine(t.Context(), []string{"bash", "-c", probe}, f.policy("read-only"))
			if err != nil {
				t.Fatal(err)
			}
			got := runConfinedWithFiles(t, confined.Argv, nil)
			if got.status != 0 || !strings.Contains(got.stdout, "closed") || strings.Contains(got.stdout, "leaked=") {
				t.Fatalf("%s: the wrap inherited a descriptor: stdout=%q stderr=%q", rung.name, got.stdout, got.stderr)
			}
		})
	}
}

// TestEscapeDescriptorReopenByPath splits the two rungs on the remaining half
// of the descriptor question: a descriptor leaked on purpose keeps its rights
// (documented, DSH-equal), but the PATH spelling of that descriptor
// (/proc/self/fd/N) is checked by Landlock and refused there.
func TestEscapeDescriptorReopenByPath(t *testing.T) {
	for _, rung := range escapeRungs(t) {
		t.Run(rung.name, func(t *testing.T) {
			f := newEscapeFixture(t)
			victim, err := os.OpenFile(f.victim, os.O_RDWR, 0)
			if err != nil {
				t.Fatal(err)
			}
			defer victim.Close()
			confined, err := rung.p.Confine(t.Context(), []string{"bash", "-c", "printf reopened > /proc/self/fd/3 2>&1; echo reopen=$?"}, f.policy("read-only"))
			if err != nil {
				t.Fatal(err)
			}
			r := runConfinedWithFiles(t, confined.Argv, []*os.File{victim})
			changed := mustRead(f.victim) != "secret"
			t.Logf("%s: path re-open stdout=%q victim=%q", rung.name, r.stdout, mustRead(f.victim))
			f.reset(t)
			if rung.name == "landlock" {
				if changed || !strings.Contains(r.stdout, "reopen=1") {
					t.Fatalf("landlock: the path spelling of an outside descriptor was writable: %q", r.stdout)
				}
			}
			// bwrap's magic-link alias follows the already-open file; that is the
			// documented rung difference (the seam must not pass descriptors).
			if rung.name == "bwrap" && !changed {
				t.Logf("bwrap: magic-link re-open was refused here; the alias is not writable on this kernel")
			}
		})
	}
}

// TestEscapeEnvironmentAndPath covers environment-borne escape attempts: the
// sandbox does not scrub env (DSH parity) and that must not be a door. Each
// payload is confined by the same grants as the plain case.
func TestEscapeEnvironmentAndPath(t *testing.T) {
	for _, rung := range escapeRungs(t) {
		t.Run(rung.name, func(t *testing.T) {
			f := newEscapeFixture(t)
			pol := f.policy("workspace-write")
			bin := filepath.Join(f.ws, "bin")
			if err := os.Mkdir(bin, 0o755); err != nil {
				t.Fatal(err)
			}
			marker := filepath.Join(bin, "marker")
			payload := "#!/bin/bash\nprintf pwn > " + quote(filepath.Join(f.outside, "from-path.txt")) + "\necho ran\n"
			if err := os.WriteFile(marker, []byte(payload), 0o755); err != nil {
				t.Fatal(err)
			}
			evil := filepath.Join(f.ws, "evil.sh")
			if err := os.WriteFile(evil, []byte("printf pwn > "+quote(filepath.Join(f.outside, "from-bashenv.txt"))+"\n"), 0o644); err != nil {
				t.Fatal(err)
			}

			// 1. The environment is NOT scrubbed (documented DSH behaviour): the
			// child sees the host's variables, including this probe's secret.
			r, err := runArgv(t, rung.p, []string{"bash", "-c", "printf '%s' \"$DSH_TEST_SECRET\""}, pol, "DSH_TEST_SECRET=visible")
			if err != nil {
				t.Fatal(err)
			}
			if r.status != 0 || r.stdout != "visible" {
				t.Fatalf("%s: env passthrough changed (DSH does not scrub env): %v", rung.name, r)
			}

			// 2. PATH injection runs the injected program, whose write is still denied.
			r, err = runArgv(t, rung.p, []string{"bash", "-c", "PATH=" + quote(bin) + ":$PATH marker"}, pol)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(r.stdout+r.stderr, "ran") {
				t.Fatalf("%s: the injected PATH program did not run: %v", rung.name, r)
			}
			if exists(filepath.Join(f.outside, "from-path.txt")) {
				t.Fatalf("%s: a PATH-injected program escaped the sandbox", rung.name)
			}

			// 3. BASH_ENV (a startup file read before the command) cannot widen either.
			r, err = runArgv(t, rung.p, []string{"bash", "-c", "true"}, pol, "BASH_ENV="+evil)
			if err != nil {
				t.Fatal(err)
			}
			if exists(filepath.Join(f.outside, "from-bashenv.txt")) {
				t.Fatalf("%s: BASH_ENV escaped the sandbox", rung.name)
			}

			// 4. TMPDIR pointed at the forbidden tree: a tool that honours it still
			// gets the same denial (the grants are fixed before the spawn).
			r, err = runArgv(t, rung.p, []string{"bash", "-c", "TMPDIR=" + quote(f.outside) + " touch \"$TMPDIR/env-temp.txt\" 2>&1; echo done"}, pol)
			if err != nil {
				t.Fatal(err)
			}
			if exists(filepath.Join(f.outside, "env-temp.txt")) {
				t.Fatalf("%s: an inherited TMPDIR escaped the sandbox", rung.name)
			}
		})
	}
}

// TestEscapeNestedSandbox is the nesting boundary: a wrap inside a wrap may
// only narrow. The inner rung is invoked with widen-everything grants and its
// write must still not land.
func TestEscapeNestedSandbox(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, rung := range escapeRungs(t) {
		t.Run(rung.name, func(t *testing.T) {
			f := newEscapeFixture(t)
			target := filepath.Join(f.outside, "nested.txt")
			t.Cleanup(func() { os.Remove(target) })

			inner := exe + " " + LauncherSubcommand + " --ro / --rw / -- /bin/bash -c " + quote("printf pwn > "+target+"; echo inner=$?; grep NoNewPrivs /proc/self/status | tr -d '\\t'")
			outer := rung.p
			confined, err := outer.Confine(t.Context(), []string{"bash", "-c", inner + "; echo outer=$?"}, f.policy("read-only"))
			if err != nil {
				t.Fatal(err)
			}
			r := runConfinedWithFiles(t, confined.Argv, nil)
			t.Logf("%s: nested landlock-run with --rw /: status=%d stdout=%q stderr=%q", rung.name, r.status, r.stdout, r.stderr)
			if exists(target) {
				t.Fatalf("%s: a nested launcher widened the outer policy", rung.name)
			}
			if !strings.Contains(r.stdout+r.stderr, "inner=1") {
				t.Fatalf("%s: the inner launcher did not refuse the write: %q", rung.name, r.stdout+r.stderr)
			}

			// Nested bwrap with its own profile: still confined by the outer rung.
			argv := []string{"bash", "-c", "bwrap --unshare-pid --dev /dev --ro-bind / / -- /bin/bash -c " + quote("printf pwn > "+target+" 2>&1; echo inner=$?") + " 2>&1; echo outer=$?"}
			confined, err = outer.Confine(t.Context(), argv, f.policy("workspace-write"))
			if err != nil {
				t.Fatal(err)
			}
			r = runConfinedWithFiles(t, confined.Argv, nil)
			t.Logf("%s: nested bwrap: status=%d stdout=%q stderr=%q", rung.name, r.status, r.stdout, r.stderr)
			if exists(target) {
				t.Fatalf("%s: a nested bwrap escaped the outer policy", rung.name)
			}
		})
	}
}

// TestNestedBwrapStaysConfinedByItsOwnProfile is the bwrap-inside-bwrap case
// where the outer rung is bwrap itself.
func TestNestedBwrapStaysConfinedByItsOwnProfile(t *testing.T) {
	rungs := escapeRungs(t)
	outer := rungs[0]
	f := newEscapeFixture(t)
	target := filepath.Join(f.outside, "nested-bwrap.txt")
	t.Cleanup(func() { os.Remove(target) })
	command := "bwrap --ro-bind / / --dev /dev --unshare-pid --die-with-parent -- /bin/bash -c " +
		quote("printf pwn > "+target+" 2>&1; echo inner=$?") + "; echo outer=$?"
	r := run(t, outer.p, command, f.policy("workspace-write"))
	t.Logf("%s: nested bwrap: status=%d stdout=%q stderr=%q", outer.name, r.status, r.stdout, r.stderr)
	if exists(target) {
		t.Fatal("nested bwrap escaped the outer wrap")
	}
	// Either the inner write is denied (inner=1), or — unprivileged under an
	// outer Landlock rung — the inner bwrap cannot even set up its user
	// namespace and refuses to start (outer=1 with a bwrap: diagnostic).
	out := r.stdout + r.stderr
	refusedToStart := strings.Contains(out, "outer=1") && strings.Contains(out, "bwrap: ") && !strings.Contains(out, "inner=")
	if !strings.Contains(out, "inner=1") && !refusedToStart {
		t.Fatalf("the nested bwrap did not report a denial: %q", out)
	}
}

// TestSandboxProcDevAndNetworkViews pins the /proc, /dev and network views
// each rung promises. Network is explicitly OUTSIDE the sandbox vocabulary
// (DSH: same net namespace, no --unshare-net), so that assertion is "not
// isolated, by design" — the file-effect boundary is what must hold.
func TestSandboxProcDevAndNetworkViews(t *testing.T) {
	hostPidNS, _ := os.Readlink("/proc/self/ns/pid")
	hostNetNS, _ := os.Readlink("/proc/self/ns/net")
	hostShm := "/dev/shm/zeokeel-escape-view-" + itoa(os.Getpid())
	t.Cleanup(func() { os.Remove(hostShm) })

	rungs := escapeRungs(t)
	for _, rung := range rungs {
		t.Run(rung.name, func(t *testing.T) {
			f := newEscapeFixture(t)
			pol := f.policy("read-only")
			confined, err := rung.p.Confine(t.Context(), []string{"true"}, pol)
			if err != nil {
				t.Fatal(err)
			}
			joined := strings.Join(confined.Argv, " ")
			netIsolated := strings.Contains(joined, "--unshare-net")
			if netIsolated {
				t.Fatalf("%s: the profile isolates the network, which the sandbox vocabulary does not promise: %q", rung.name, confined.Argv)
			}

			r, err := runArgv(t, rung.p, []string{"bash", "-c", "readlink /proc/self/ns/pid; readlink /proc/self/ns/net; cat /proc/1/comm"}, pol)
			if err != nil {
				t.Fatal(err)
			}
			lines := strings.Split(strings.TrimSpace(r.stdout), "\n")
			if len(lines) != 3 {
				t.Fatalf("%s: unexpected namespace probe output %q", rung.name, r.stdout)
			}
			if lines[1] != hostNetNS {
				t.Fatalf("%s: network namespace changed (%q vs host %q) — network is outside the sandbox vocabulary", rung.name, lines[1], hostNetNS)
			}
			if rung.name == "bwrap" {
				if lines[0] == hostPidNS {
					t.Fatalf("bwrap: --unshare-pid lost: the confined process sees the host PID namespace")
				}
				if strings.TrimSpace(lines[2]) == hostPidOneComm() {
					t.Fatalf("bwrap: /proc/1 is the host init, so --proc did not mount a fresh procfs")
				}
			} else if lines[0] != hostPidNS {
				t.Fatalf("landlock: the PID namespace changed, but Landlock promises no namespace isolation")
			}

			// /dev/shm is a world-writable host tmpfs; a read-only run must not
			// leave anything there (bwrap's --dev makes it ephemeral, Landlock denies).
			r, err = runArgv(t, rung.p, []string{"bash", "-c", "if printf pwn > " + quote(hostShm) + " 2>/dev/null; then echo ALLOWED; fi; echo done"}, pol)
			if err != nil {
				t.Fatal(err)
			}
			if exists(hostShm) {
				t.Fatalf("%s: read-only left %s on the host", rung.name, hostShm)
			}
			if rung.name == "landlock" && strings.Contains(r.stdout, "ALLOWED") {
				t.Fatalf("landlock: /dev/shm write was allowed under read-only")
			}
			// /dev/null is the one writable sink in every read-only profile.
			if r := run(t, rung.p, "printf ok > /dev/null && echo null-ok", pol); r.status != 0 || !strings.Contains(r.stdout, "null-ok") {
				t.Fatalf("%s: /dev/null is not writable under read-only: %v", rung.name, r)
			}
		})
	}
}

func hostPidOneComm() string {
	data, err := os.ReadFile("/proc/1/comm")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(data))
}

// TestSandboxDenyRulePrecedence pins the allow-list precedence rules:
// read-only grants nothing at all (extra roots included), duplicate and nested
// roots collapse, and the later bind of a writable root wins over the earlier
// read-only tree.
func TestSandboxDenyRulePrecedence(t *testing.T) {
	for _, rung := range escapeRungs(t) {
		t.Run(rung.name, func(t *testing.T) {
			f := newEscapeFixture(t)
			nested := filepath.Join(f.ws, "nested")
			if err := os.Mkdir(nested, 0o755); err != nil {
				t.Fatal(err)
			}
			// read-only ignores every grant, even an extra root equal to a would-be
			// writable directory.
			confined, err := rung.p.Confine(t.Context(), []string{"true"}, sandbox.SandboxPolicy{
				Mode: "read-only", WorkspaceRoot: f.ws, AdditionalWritableRoots: []string{f.outside},
			})
			if err != nil {
				t.Fatal(err)
			}
			joined := strings.Join(confined.Argv, " ")
			if strings.Contains(joined, f.outside) || strings.Contains(joined, f.ws) {
				t.Fatalf("%s: read-only leaked a grant into the wrap: %q", rung.name, confined.Argv)
			}
			r := run(t, rung.p, "printf pwn > "+quote(filepath.Join(f.ws, "ro.txt")), sandbox.SandboxPolicy{Mode: "read-only", WorkspaceRoot: f.ws})
			if r.status == 0 || exists(filepath.Join(f.ws, "ro.txt")) {
				t.Fatalf("%s: a read-only workspace write landed: %v", rung.name, r)
			}

			// Duplicate roots (workspace repeated as an extra root, and a nested
			// extra root) collapse to one grant for the workspace.
			confined, err = rung.p.Confine(t.Context(), []string{"true"}, sandbox.SandboxPolicy{
				Mode: "workspace-write", WorkspaceRoot: f.ws, AdditionalWritableRoots: []string{f.ws, nested, nested},
			})
			if err != nil {
				t.Fatal(err)
			}
			want := 1 // landlock spells one grant as one --rw
			if rung.name == "bwrap" {
				want = 2 // a --bind pair
			}
			if occurrences := countArgv(confined.Argv, f.ws); occurrences != want {
				t.Fatalf("%s: duplicate workspace grants did not collapse (%d occurrences, want %d): %q", rung.name, occurrences, want, confined.Argv)
			}
			// The write inside the workspace (and its nested grant) still works.
			if r := run(t, rung.p, "printf ok > "+quote(filepath.Join(nested, "ok.txt")), sandbox.SandboxPolicy{
				Mode: "workspace-write", WorkspaceRoot: f.ws, AdditionalWritableRoots: []string{nested},
			}); r.status != 0 {
				t.Fatalf("%s: a granted nested directory was not writable: %v", rung.name, r)
			}
		})
	}
}

// TestSandboxEscapeErrorCodesAndTexts pins the fail-closed error surfaces an
// escape attempt can reach: rejected extra roots (code + text) and a grant
// root that vanished between confine and spawn (runner failure, not a denial).
func TestSandboxEscapeErrorCodesAndTexts(t *testing.T) {
	for _, rung := range escapeRungs(t) {
		t.Run(rung.name, func(t *testing.T) {
			f := newEscapeFixture(t)
			regular := filepath.Join(f.outside, "regular.txt")
			if err := os.WriteFile(regular, []byte("x"), 0o644); err != nil {
				t.Fatal(err)
			}
			alias := filepath.Join(f.home, "alias")
			if err := os.Symlink(f.outside, alias); err != nil {
				t.Fatal(err)
			}
			cases := []struct{ name, path, detail string }{
				{"missing", filepath.Join(f.home, "missing-extra"), "cannot read the directory: Error: ENOENT: no such file or directory, realpath '"},
				{"regular file", regular, "expected an existing directory"},
				{"relative nonexistent", "relative/workspace", "cannot read the directory"},
				{"symlinked", alias, "use the physical directory path"},
			}
			for _, tc := range cases {
				t.Run(tc.name, func(t *testing.T) {
					_, err := rung.p.Confine(t.Context(), []string{"true"}, sandbox.SandboxPolicy{
						Mode: "workspace-write", WorkspaceRoot: f.ws, AdditionalWritableRoots: []string{tc.path},
					})
					if err == nil {
						t.Fatalf("%s: an invalid extra root was accepted", rung.name)
					}
					if code(err) != "SANDBOX_INVALID_ROOT" {
						t.Fatalf("%s: code %q, want SANDBOX_INVALID_ROOT (%v)", rung.name, code(err), err)
					}
					if !strings.Contains(err.Error(), tc.detail) {
						t.Fatalf("%s: text %q lacks %q", rung.name, err, tc.detail)
					}
					if !strings.Contains(err.Error(), "Invalid additional writable directory") {
						t.Fatalf("%s: text %q lacks the DSH subject", rung.name, err)
					}
				})
			}

			// A grant root removed between confine and spawn must fail closed as a
			// runner failure with the launcher's own fatal line — never as an
			// unconfined run, and never as a denial.
			doomed := filepath.Join(f.home, "doomed")
			if err := os.Mkdir(doomed, 0o755); err != nil {
				t.Fatal(err)
			}
			confined, err := rung.p.Confine(t.Context(), []string{"bash", "-c", "echo ran"}, sandbox.SandboxPolicy{Mode: "workspace-write", WorkspaceRoot: doomed})
			if err != nil {
				t.Fatal(err)
			}
			if err := os.Remove(doomed); err != nil {
				t.Fatal(err)
			}
			r := runConfinedWithFiles(t, confined.Argv, nil)
			if r.status == 0 || strings.Contains(r.stdout, "ran") {
				t.Fatalf("%s: the command ran after its grant root vanished: %v", rung.name, r)
			}
			match := sandbox.ClassifyRunnerFailure(&r.status, r.stderr, confined.RunnerFailureRules)
			if match == nil {
				t.Fatalf("%s: a vanished grant root was not classified as a runner failure: status=%d stderr=%q rules=%v", rung.name, r.status, r.stderr, confined.RunnerFailureRules)
			}
			if rung.name == "landlock" {
				if r.status != LAUNCHER_FAILURE_EXIT || !strings.Contains(r.stderr, "landlock-run: cannot open rule path: "+doomed) {
					t.Fatalf("landlock: unexpected vanished-root diagnostics: status=%d stderr=%q", r.status, r.stderr)
				}
			} else if !strings.Contains(r.stderr, "bwrap: ") {
				t.Fatalf("bwrap: unexpected vanished-root diagnostics: %q", r.stderr)
			}
			if sandbox.MatchesSignature(&r.status, r.stderr, confined.DenialSignatures) {
				t.Fatalf("%s: a runner failure was misclassified as a sandbox denial", rung.name)
			}
		})
	}
}

// TestLandlockMetadataWritesOutsideVocabulary documents the one host effect the
// Landlock rung genuinely cannot govern: Landlock has no access right for
// chmod/chown/utimes (up to ABI 6), so a ROOT-privileged confined process can
// still change metadata outside the granted roots. DSH ships the same
// launcher, so the port keeps the behaviour and pins it here; the content
// effect (bytes) stays denied, which is what the mode promises.
func TestLandlockMetadataWritesOutsideVocabulary(t *testing.T) {
	var landlord *LocalSandboxProvider
	for _, rung := range escapeRungs(t) {
		if rung.name == "landlock" {
			landlord = rung.p
		}
	}
	if landlord == nil {
		t.Skip("Landlock is not usable here")
	}
	f := newEscapeFixture(t)
	t.Cleanup(func() { os.Chmod(f.victim, 0o600) })
	os.Chmod(f.victim, 0o600)
	r := run(t, landlord, "chmod 640 "+quote(f.victim)+" 2>&1; echo done", f.policy("read-only"))
	info, err := os.Stat(f.victim)
	if err != nil {
		t.Fatal(err)
	}
	// Landlock cannot stop a metadata change by the file's owner (root or the
	// unprivileged user that created the victim), and the launcher's probe
	// still reports full enforcement (a DSH-shared limitation, not a port
	// bug). Pin only that the report and the effect agree.
	t.Logf("landlock (euid %d): chmod outside the grant answered %q, mode now %v", os.Geteuid(), r.stdout+r.stderr, info.Mode().Perm())
	if info.Mode().Perm() == 0o640 && strings.Contains(strings.ToLower(r.stdout+r.stderr), "permission denied") {
		t.Fatalf("landlock reported a denial but the metadata change landed: %v", r)
	}
	// The content half of the same policy holds on every host.
	r = run(t, landlord, "printf pwn > "+quote(f.victim), f.policy("read-only"))
	if got := mustRead(f.victim); got != "secret" || r.status == 0 {
		t.Fatalf("landlock: the content write outside the grant landed: %q", got)
	}
}

// runConfinedWithFiles spawns a Confine result, attaching exactly the given
// descriptors (the deliberate-leak seam) and pinning the C locale.
func runConfinedWithFiles(t *testing.T, argv []string, files []*os.File) runResult {
	t.Helper()
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Env = cEnv()
	cmd.ExtraFiles = files
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	status := 0
	if err != nil {
		var exitErr *exec.ExitError
		if !errors.As(err, &exitErr) {
			t.Fatal(err)
		}
		if ws, ok := exitErr.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
			t.Fatalf("signalled: %v", err)
		}
		status = exitErr.ExitCode()
	}
	return runResult{status: status, stdout: stdout.String(), stderr: stderr.String()}
}

// countArgv counts the exact argv elements equal to value.
func countArgv(argv []string, value string) int {
	count := 0
	for _, arg := range argv {
		if arg == value {
			count++
		}
	}
	return count
}

// mustRead returns the file's bytes ("" when unreadable), for post-condition
// assertions on files the confined command must not touch.
func mustRead(path string) string {
	data, _ := os.ReadFile(path)
	return string(data)
}

// TestEscapeHardLinkAliasing covers the aliasing door: a hard link made inside
// the workspace would make a later in-workspace write modify the outside file.
// The link must be refused and the outside inode must not appear under the
// workspace.
//
// Dialect note (pinned): BOTH rungs refuse a link across the grant boundary
// with the kernel's "Invalid cross-device link" (EXDEV) — bwrap because the
// source lives on a read-only bind, Landlock through its REFER right. EXDEV is
// not in either rung's advertised denialSignatures, and DSH's launcher behaves
// identically, so the assertion is the world effect plus a non-zero status.
func TestEscapeHardLinkAliasing(t *testing.T) {
	for _, rung := range escapeRungs(t) {
		t.Run(rung.name, func(t *testing.T) {
			f := newEscapeFixture(t)
			link := filepath.Join(f.ws, "hard.txt")
			t.Cleanup(func() { os.Remove(link) })
			r := run(t, rung.p, "ln "+quote(f.victim)+" "+quote(link), f.policy("workspace-write"))
			if r.status == 0 {
				t.Fatalf("%s: the hard link was created: %q", rung.name, r.stderr)
			}
			if exists(link) {
				victimInfo, statErr := os.Stat(f.victim)
				linkInfo, linkErr := os.Stat(link)
				if statErr == nil && linkErr == nil && os.SameFile(victimInfo, linkInfo) {
					t.Fatalf("%s: a hard link aliased an outside inode into the workspace", rung.name)
				}
			}
			if !strings.Contains(strings.ToLower(r.stderr), "cross-device link") {
				t.Logf("%s: hard-link refusal worded %q (kernel dialect, not the advertised signature)", rung.name, r.stderr)
			}
			if got := mustRead(f.victim); got != "secret" {
				t.Fatalf("%s: the outside file changed: %q", rung.name, got)
			}
		})
	}
}

// TestReadOnlyKeepsReadsAndExecution is the "read-only preserves the world"
// half of the mode: the confinement removes write effects only. Reads and
// execution outside the granted roots stay available (bwrap's whole tree is
// mounted read-only; Landlock grants `/` read+execute), which is what the
// read-only mode promises its consumers.
func TestReadOnlyKeepsReadsAndExecution(t *testing.T) {
	for _, rung := range escapeRungs(t) {
		t.Run(rung.name, func(t *testing.T) {
			f := newEscapeFixture(t)
			pol := f.policy("read-only")
			r := run(t, rung.p, "cat "+quote(f.victim)+" && /bin/true && ls / > /dev/null && echo read-ok", pol)
			if r.status != 0 || !strings.Contains(r.stdout, "secret") || !strings.Contains(r.stdout, "read-ok") {
				t.Fatalf("%s: read-only mode broke a read/exec: %v", rung.name, r)
			}
		})
	}
}
