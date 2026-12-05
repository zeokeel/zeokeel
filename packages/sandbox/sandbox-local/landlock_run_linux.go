//go:build linux

// Port of DSH native/system/packages/entry/src/main.c — the Landlock half:
// self-restrict-then-exec. The ruleset is installed on the calling OS thread
// (pinned with LockOSThread) and inherited across execve by the wrapped
// command and every process it spawns.

package sandboxlocal

import (
	"os"
	"runtime"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/unix"
)

type landlockRulesetAttr struct {
	handledAccessFs uint64
}

// landlockPathBeneathAttr matches the kernel's packed struct: the kernel
// reads 12 bytes, and the Go padding after parentFd lies beyond them.
type landlockPathBeneathAttr struct {
	allowedAccess uint64
	parentFd      int32
}

const (
	landlockCreateRulesetVersion = 1 << 0
	landlockRulePathBeneath      = 1

	llFsExecute    = uint64(1) << 0 // ABI 1
	llFsWriteFile  = uint64(1) << 1
	llFsReadFile   = uint64(1) << 2
	llFsReadDir    = uint64(1) << 3
	llFsRemoveDir  = uint64(1) << 4
	llFsRemoveFile = uint64(1) << 5
	llFsMakeChar   = uint64(1) << 6
	llFsMakeDir    = uint64(1) << 7
	llFsMakeReg    = uint64(1) << 8
	llFsMakeSock   = uint64(1) << 9
	llFsMakeFifo   = uint64(1) << 10
	llFsMakeBlock  = uint64(1) << 11
	llFsMakeSym    = uint64(1) << 12
	llFsRefer      = uint64(1) << 13 // ABI 2
	llFsTruncate   = uint64(1) << 14 // ABI 3
	llFsIoctlDev   = uint64(1) << 15 // ABI 5

	llAbi1Mask = llFsRefer - 1

	// maxAbi is the newest ABI this build knows.
	maxAbi = 5

	sysLandlockCreateRuleset = 444
	sysLandlockAddRule       = 445
	sysLandlockRestrictSelf  = 446
)

func fsMaskForAbi(abi int) uint64 {
	mask := llAbi1Mask
	if abi >= 2 {
		mask |= llFsRefer
	}
	if abi >= 3 {
		mask |= llFsTruncate
	}
	if abi >= 5 {
		mask |= llFsIoctlDev
	}
	return mask
}

// addRule adds one path-beneath rule; 0 on success, else the exit code.
func (l launcherIO) addRule(rulesetFd int, path string, access uint64) int {
	pathFd, err := unix.Open(path, unix.O_PATH|unix.O_CLOEXEC, 0)
	if err != nil {
		// Fail closed on an unopenable grant root.
		l.stderr.Write([]byte("landlock-run: cannot open rule path: " + path + ": " + strerror(err) + "\n"))
		return LAUNCHER_FAILURE_EXIT
	}
	var st unix.Stat_t
	if unix.Fstat(pathFd, &st) == nil && st.Mode&unix.S_IFMT != unix.S_IFDIR {
		// The kernel rejects directory-only accesses on a non-directory rule.
		access &= llFsExecute | llFsWriteFile | llFsReadFile | llFsTruncate | llFsIoctlDev
	}
	attr := landlockPathBeneathAttr{allowedAccess: access, parentFd: int32(pathFd)}
	if _, _, errno := unix.Syscall6(sysLandlockAddRule, uintptr(rulesetFd), landlockRulePathBeneath, uintptr(unsafe.Pointer(&attr)), 0, 0, 0); errno != 0 {
		unix.Close(pathFd)
		detail := strerror(errno)
		return l.fail("landlock ruleset error", &detail)
	}
	unix.Close(pathFd)
	return 0
}

// restrictSelf installs the ruleset on the current thread, negotiating the
// kernel's ABI down from maxAbi. It returns whether enforcement is partial
// and 0, else the exit code. The calling goroutine stays locked to its OS
// thread so the subsequent execve carries the domain.
func (l launcherIO) restrictSelf(cli launcherCli) (bool, int) {
	runtime.LockOSThread()
	abi, _, errno := unix.Syscall(sysLandlockCreateRuleset, 0, 0, landlockCreateRulesetVersion)
	if errno != 0 || int(abi) < 0 {
		// ENOSYS / EOPNOTSUPP: not enforceable — fail CLOSED.
		return false, l.fail(notEnforcedMessage, nil)
	}
	partial := int(abi) < maxAbi
	negotiated := int(abi)
	if negotiated > maxAbi {
		negotiated = maxAbi
	}
	handled := fsMaskForAbi(negotiated)
	attr := landlockRulesetAttr{handledAccessFs: handled}
	fd, _, errno := unix.Syscall(sysLandlockCreateRuleset, uintptr(unsafe.Pointer(&attr)), unsafe.Sizeof(attr), 0)
	if errno != 0 {
		detail := strerror(errno)
		return false, l.fail("landlock ruleset error", &detail)
	}
	rulesetFd := int(fd)
	readSide := llFsExecute | llFsReadFile | llFsReadDir
	for _, root := range cli.ro {
		if code := l.addRule(rulesetFd, root, readSide&handled); code != 0 {
			return false, code
		}
	}
	for _, root := range cli.rw {
		if code := l.addRule(rulesetFd, root, handled); code != 0 {
			return false, code
		}
	}
	if err := unix.Prctl(unix.PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0); err != nil {
		detail := strerror(err)
		return false, l.fail("landlock ruleset error", &detail)
	}
	if _, _, errno := unix.Syscall(sysLandlockRestrictSelf, uintptr(rulesetFd), 0, 0); errno != 0 {
		detail := strerror(errno)
		return false, l.fail("landlock ruleset error", &detail)
	}
	unix.Close(rulesetFd)
	return partial, 0
}

// execvp is musl's execvp: a name containing `/` is exec'd directly;
// otherwise each PATH entry (default `/usr/local/bin:/bin:/usr/bin`) is
// tried, skipping ENOENT/ENOTDIR/EACCES (EACCES is remembered and reported
// when nothing else ran). It returns only on failure.
func execvp(file string, argv []string) error {
	env := os.Environ()
	if file == "" {
		return syscall.ENOENT
	}
	if strings.Contains(file, "/") {
		return syscall.Exec(file, argv, env)
	}
	path, ok := os.LookupEnv("PATH")
	if !ok {
		path = "/usr/local/bin:/bin:/usr/bin"
	}
	if len(file) > 255 {
		return syscall.ENAMETOOLONG
	}
	seenEacces := false
	for _, dir := range strings.Split(path, ":") {
		err := syscall.Exec(dir+"/"+file, argv, env)
		switch err {
		case syscall.EACCES:
			seenEacces = true
		case syscall.ENOENT, syscall.ENOTDIR:
		default:
			return err
		}
	}
	if seenEacces {
		return syscall.EACCES
	}
	return syscall.ENOENT
}
