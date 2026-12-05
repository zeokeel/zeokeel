// Ports the Linux process-inspection cases of DSH
// packages/subprocess/subprocess-local/tests/process-inspector.spec.ts: the
// syscall-blocked-on-stdin probe (read/select/poll/epoll families), the
// foreground group read, and the full stdin-waiting decision. DSH drives these
// through koffi and real /proc; the Go internals hook makes the same records
// table-driven.

package subprocesslocal

import (
	"encoding/binary"
	"encoding/hex"
	"errors"
	"testing"

	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
)

func TestReadSyscallParsesOnlyRunnableBlockedStates(t *testing.T) {
	internals := func(content string) ProcessInspectorInternals {
		return ProcessInspectorInternals{ReadFile: func(string) (string, error) { return content, nil }}
	}
	for _, text := range []string{"running", "-1 0x0 0x0 0x0", "", "garbage"} {
		if info := readSyscall(internals(text), 10, 10); info != nil {
			t.Fatalf("%q parsed as %+v", text, info)
		}
	}
	info := readSyscall(internals("0 0x0000000000000000 0x7ffd 0x0 0x0 0x0 0x0\n"), 10, 10)
	if info == nil || info.number != 0 || len(info.args) != 6 || info.args[0] != 0 || info.args[1] != 0x7ffd {
		t.Fatalf("%+v", info)
	}
	// Unused slots hold stale registers: a full 64-bit value must not drop the
	// line (pwsh blocked in read(0) on a CI runner reported this exact text).
	stale := readSyscall(internals("0 0x0 0x7ffccd38cc80 0x400 0xffffffffffffff58 0x0 0x0 0x7ffccd38cb80 0x7f2701b1bd2a"), 10, 10)
	if stale == nil || stale.number != 0 || stale.args[0] != 0 || stale.args[3] != 0xffffffffffffff58 {
		t.Fatalf("%+v", stale)
	}
	if info := readSyscall(internals("0 0x0 zz"), 10, 10); info != nil {
		t.Fatalf("an unparsable argument parsed as %+v", info)
	}
	missing := ProcessInspectorInternals{ReadFile: func(string) (string, error) { return "", errors.New("ENOENT") }}
	if info := readSyscall(missing, 10, 10); info != nil {
		t.Fatal(info)
	}
}

func TestSyscallWaitsOnStdinAcrossTheKernelFamilies(t *testing.T) {
	x64 := syscallTables["x64"]
	tables := []syscallTable{x64}
	fdSet := make([]byte, 8)
	fdSet[0] = 0b0000_0001 // fd 0 is the only descriptor in the set
	pollfd := make([]byte, 16)
	binary.LittleEndian.PutUint32(pollfd[0:], 0)    // fd 0
	binary.LittleEndian.PutUint16(pollfd[4:], 0x1)  // readable
	binary.LittleEndian.PutUint32(pollfd[8:], 5)    // fd 5
	binary.LittleEndian.PutUint16(pollfd[12:], 0x1) // readable
	// memory serves data[address-base:], so an address that starts at a later
	// pollfd entry sees exactly that entry.
	memoryAt := func(base uint64, data []byte) func(int, uint64, int) ([]byte, error) {
		return func(_ int, address uint64, length int) ([]byte, error) {
			if address < base {
				return nil, errors.New("outside the block")
			}
			offset := int(address - base)
			if offset >= len(data) {
				return nil, errors.New("outside the block")
			}
			end := min(len(data), offset+length)
			return data[offset:end], nil
		}
	}
	memory := func(data []byte) func(int, uint64, int) ([]byte, error) { return memoryAt(0x5000, data) }
	pollMemory := memoryAt(0x7000, pollfd)
	cases := []struct {
		name      string
		number    int64
		args      []uint64
		internals ProcessInspectorInternals
		want      bool
	}{
		{"read on fd 0", x64.read, []uint64{0, 0x1000, 10}, ProcessInspectorInternals{}, true},
		{"read on fd 3", x64.read, []uint64{3, 0x1000, 10}, ProcessInspectorInternals{}, false},
		{"select watching fd 0", x64.selectCall, []uint64{1, 0x5000}, ProcessInspectorInternals{ReadMemory: memory(fdSet)}, true},
		{"select with an empty set", x64.selectCall, []uint64{0, 0x5000}, ProcessInspectorInternals{ReadMemory: memory(fdSet)}, false},
		{"pselect watching fd 0", x64.pselect, []uint64{1, 0x5000}, ProcessInspectorInternals{ReadMemory: memory(fdSet)}, true},
		{"poll with fd 0", x64.poll, []uint64{0x7000, 2}, ProcessInspectorInternals{ReadMemory: pollMemory}, true},
		{"poll with only fd 5", x64.poll, []uint64{0x7008, 1}, ProcessInspectorInternals{ReadMemory: pollMemory}, false},
		{"poll without a memory reader", x64.poll, []uint64{0x7000, 2}, ProcessInspectorInternals{}, false},
		{"ppoll with fd 0", x64.ppoll, []uint64{0x7000, 2}, ProcessInspectorInternals{ReadMemory: pollMemory}, true},
		{"epoll waiting on fd 0", x64.epollWait, []uint64{9, 0x8000, 8},
			ProcessInspectorInternals{ReadFile: func(string) (string, error) { return "tfd: 0 events: 1 data: 1\ntfd: 3 events: 1 data: 2\n", nil }}, true},
		{"epoll waiting on fd 3", x64.epollWait, []uint64{9, 0x8000, 8},
			ProcessInspectorInternals{ReadFile: func(string) (string, error) { return "tfd: 3 events: 1 data: 2\n", nil }}, false},
		{"epoll_pwait with fd 0", x64.epollPwait, []uint64{9, 0x8000, 8},
			ProcessInspectorInternals{ReadFile: func(string) (string, error) { return "tfd: 0 events: 1 data: 1\n", nil }}, true},
		{"unrelated syscall", 60, []uint64{0}, ProcessInspectorInternals{}, false},
	}
	for _, c := range cases {
		info := &syscallInfo{number: c.number, args: c.args}
		if got := syscallWaitsOnStdin(c.internals, 10, 11, info, tables); got != c.want {
			t.Errorf("%s: %v", c.name, got)
		}
	}
	// arm64 numbers also resolve (user-mode emulation exposes the other ABI).
	arm := linuxSyscallTables("arm64")
	if len(arm) != 2 {
		t.Fatalf("tables %d", len(arm))
	}
	if !syscallWaitsOnStdin(ProcessInspectorInternals{}, 10, 11, &syscallInfo{number: 63, args: []uint64{0}}, arm) {
		t.Fatal("arm64 read(0) must wait on stdin regardless of the host ABI")
	}
	if linuxSyscallTables("riscv64") != nil {
		t.Fatal("unsupported architecture must yield no table")
	}
}

func TestPollAndFdSetProbesStayBounded(t *testing.T) {
	if fdSetHasStdin(ProcessInspectorInternals{}, 10, 0) {
		t.Fatal("null address")
	}
	if !fdSetHasStdin(ProcessInspectorInternals{ReadMemory: func(int, uint64, int) ([]byte, error) {
		return []byte{0x01}, nil
	}}, 10, 0x1000) {
		t.Fatal("odd low bit must mean stdin is in the set")
	}
	if pollHasStdin(ProcessInspectorInternals{ReadMemory: func(int, uint64, int) ([]byte, error) {
		return nil, errors.New("unreadable")
	}}, 10, 0x1000, 2) {
		t.Fatal("unreadable memory")
	}
	if pollHasStdin(ProcessInspectorInternals{}, 10, 0x1000, 0) {
		t.Fatal("empty poll set")
	}
	if epollHasStdin(ProcessInspectorInternals{ReadFile: func(string) (string, error) {
		return "", errors.New("ENOENT")
	}}, 10, 11, 9) {
		t.Fatal("unreadable fdinfo")
	}
}

// craftedProc is an in-memory /proc for the inspector.
type craftedProc struct {
	files     map[string]string
	links     map[string]string
	stats     map[string]FileStatus
	dirs      map[string][]string
	memory    map[string][]byte
	processes []int
}

func (p *craftedProc) internals() ProcessInspectorInternals {
	return ProcessInspectorInternals{
		ReadFile: func(path string) (string, error) {
			if text, ok := p.files[path]; ok {
				return text, nil
			}
			return "", errors.New("ENOENT")
		},
		ReadLink: func(path string) (string, error) {
			if target, ok := p.links[path]; ok {
				return target, nil
			}
			return "", errors.New("ENOENT")
		},
		Stat: func(path string) (FileStatus, error) {
			if status, ok := p.stats[path]; ok {
				return status, nil
			}
			return FileStatus{}, errors.New("ENOENT")
		},
		ReadDir: func(path string) ([]string, error) {
			if entries, ok := p.dirs[path]; ok {
				return entries, nil
			}
			return nil, errors.New("ENOENT")
		},
		ReadMemory: func(pid int, address uint64, length int) ([]byte, error) {
			if data, ok := p.memory[hex.EncodeToString([]byte{byte(pid)})+":"+strconvUint(address)]; ok {
				return data, nil
			}
			return nil, errors.New("unreadable")
		},
		Kill: func(int, subprocess.TerminalSignal) error { return nil },
	}
}

func strconvUint(value uint64) string {
	const digits = "0123456789abcdef"
	if value == 0 {
		return "0"
	}
	var buffer [16]byte
	index := len(buffer)
	for value > 0 {
		index--
		buffer[index] = digits[value&0xf]
		value >>= 4
	}
	return string(buffer[index:])
}

func TestLinuxInspectorReadsTheForegroundGroupAndStdinWaiters(t *testing.T) {
	proc := &craftedProc{
		files: map[string]string{
			// shell 100: foreground group 100, tty device 5 (0x5).
			"/proc/100/stat": procStat(100, 100, 100, 100, "1", 1, "S"),
			// child 101 in the same group, blocked in read(0).
			"/proc/101/stat":             procStat(101, 100, 100, 100, "2", 100, "S"),
			"/proc/101/task/101/syscall": "0 0x0000000000000000 0x7ffd0000 0x200 0x0 0x0 0x0\n",
			// a second group member blocked on another fd.
			"/proc/102/stat":             procStat(102, 100, 100, 100, "3", 100, "S"),
			"/proc/102/task/102/syscall": "0 0x0000000000000003 0x7ffd0000 0x200 0x0 0x0 0x0\n",
			// an unrelated process in another group.
			"/proc/200/stat": procStat(200, 200, 200, 200, "4", 1, "S"),
		},
		links: map[string]string{
			"/proc/100/fd/0":          "/dev/pts/3",
			"/proc/101/task/101/fd/0": "/dev/pts/3",
			"/proc/102/task/102/fd/0": "/dev/pts/3",
		},
		// procStat renders tty_nr as 99, so the terminal device is 99.
		stats: map[string]FileStatus{
			"/proc/100/fd/0":          {Rdev: 99, CharacterFile: true},
			"/proc/101/task/101/fd/0": {Rdev: 99, CharacterFile: true},
			"/proc/102/task/102/fd/0": {Rdev: 99, CharacterFile: true},
		},
		dirs: map[string][]string{
			"/proc":          {"100", "101", "102", "200", "self", "thread-self"},
			"/proc/101/task": {"101"},
			"/proc/102/task": {"102"},
		},
	}
	inspector := &linuxProcessInspector{posixInspector: posixInspector{internals: proc.internals()}, arch: "x64"}
	if pgid, ok := inspector.ForegroundPgid(100); !ok || pgid != 100 {
		t.Fatalf("%d %v", pgid, ok)
	}
	if !inspector.IsStdinWaiting(100, 100) {
		t.Fatal("a group member blocked in read(0) on the shell's terminal must report input waiting")
	}
	// Without a blocked member nothing waits.
	proc.files["/proc/101/task/101/syscall"] = "running"
	proc.files["/proc/102/task/102/syscall"] = "60 0x0 0x0"
	if inspector.IsStdinWaiting(100, 100) {
		t.Fatal("no blocked reader")
	}
	// A waiter on a different terminal does not count.
	proc.files["/proc/101/task/101/syscall"] = "0 0x0000000000000000 0x7ffd0000 0x200 0x0 0x0 0x0\n"
	proc.stats["/proc/101/task/101/fd/0"] = FileStatus{Rdev: 0x9, CharacterFile: true}
	proc.links["/proc/101/task/101/fd/0"] = "/dev/pts/9"
	if inspector.IsStdinWaiting(100, 100) {
		t.Fatal("a reader on another terminal must not count")
	}
	// An unknown architecture cannot answer.
	unknown := &linuxProcessInspector{posixInspector: posixInspector{internals: proc.internals()}, arch: "riscv64"}
	if unknown.IsStdinWaiting(100, 100) {
		t.Fatal("unsupported architecture")
	}
}

func TestSnapshotReportsCompletenessAndQuiescence(t *testing.T) {
	proc := &craftedProc{
		files: map[string]string{
			"/proc/10/stat": procStat(10, 10, 10, -1, "1", 1, "S"),
			"/proc/11/stat": procStat(11, 10, 10, -1, "2", 10, "Z"),
		},
		dirs: map[string][]string{"/proc": {"10", "11", "12", "self"}},
	}
	inspector := &linuxProcessInspector{posixInspector: posixInspector{internals: proc.internals()}, arch: "x64"}
	snapshot, err := inspector.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if complete, ok := snapshot.Complete(); complete || !ok {
		t.Fatalf("an unreadable row must report an incomplete scan (complete=%v ok=%v)", complete, ok)
	}
	tree := snapshot.Tree(10)
	if len(tree) != 2 || tree[0].Pid != 11 || tree[1].Pid != 10 {
		t.Fatalf("%+v", tree)
	}
	if snapshot.Alive(ProcessIdentity{Pid: 11, Started: "2"}) {
		t.Fatal("a zombie is not alive")
	}
	if !snapshot.Alive(ProcessIdentity{Pid: 10, Started: "1"}) {
		t.Fatal("the shell must read as alive")
	}
	if snapshot.Alive(ProcessIdentity{Pid: 10, Started: "996"}) {
		t.Fatal("a recycled pid must not match")
	}
	missing := &linuxProcessInspector{posixInspector: posixInspector{internals: ProcessInspectorInternals{
		ReadDir: func(string) ([]string, error) { return nil, errors.New("ENOENT") },
	}}, arch: "x64"}
	if _, err := missing.Snapshot(); err == nil || err.Error() != "Cannot inspect processes: /proc directory is unreadable" {
		t.Fatalf("%v", err)
	}
}
