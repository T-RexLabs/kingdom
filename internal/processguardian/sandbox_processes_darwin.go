package processguardian

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

// Every sandboxed command may look up one Mach service name of its own, which
// no process ever registers. A process can neither leave its sandbox nor change
// it, and its children inherit it, so whoever may look up the name belongs to
// the command. Process groups cannot prove this: posix_spawn lets a child leave
// its group.
const (
	seatbeltCommandNamePrefix = "kingdom.command."
	// seatbeltUnassignedName is granted to no command. Processes without a
	// sandbox may look up every name, this one included.
	seatbeltUnassignedName = seatbeltCommandNamePrefix + "unassigned"
	// seatbeltScanLimit bounds how often a busy host can postpone an answer.
	seatbeltScanLimit = 100
	// seatbeltStopMinimum gives a command that keeps forking enough time to be
	// caught. Others stop at the first attempt.
	seatbeltStopMinimum = 10 * time.Second
)

func seatbeltCommandName(guardID string) string { return seatbeltCommandNamePrefix + guardID }

//go:cgo_import_dynamic libc_dlsym dlsym "/usr/lib/libSystem.B.dylib"
var libc_dlsym_trampoline_addr uintptr

//go:linkname syscall_syscall9 syscall.syscall9
func syscall_syscall9(fn, a1, a2, a3, a4, a5, a6, a7, a8, a9 uintptr) (r1, r2 uintptr, err syscall.Errno)

// Apple does not document sandbox_check. It is looked up at run time, so a
// macOS release without it refuses shell commands instead of Kingdom itself.
var seatbeltCheckFunction = sync.OnceValue(func() uintptr { return librarySymbol("sandbox_check") })

func librarySymbol(name string) uintptr {
	const searchLoadedLibraries = ^uintptr(1) // RTLD_DEFAULT
	symbol, err := unix.BytePtrFromString(name)
	if err != nil {
		return 0
	}
	address, _, _ := syscall_syscall9(libc_dlsym_trampoline_addr, searchLoadedLibraries, uintptr(unsafe.Pointer(symbol)), 0, 0, 0, 0, 0, 0, 0)
	return address
}

// seatbeltProcessQuery asks the kernel which processes belong to one command.
type seatbeltProcessQuery struct {
	check                       uintptr
	operation, name, unassigned *byte
}

func newSeatbeltProcessQuery(name string) (seatbeltProcessQuery, error) {
	query := seatbeltProcessQuery{check: seatbeltCheckFunction()}
	if query.check == 0 {
		return query, fmt.Errorf("macOS no longer provides sandbox_check")
	}
	for _, text := range []struct {
		target **byte
		value  string
	}{{&query.operation, "mach-lookup"}, {&query.name, name}, {&query.unassigned, seatbeltUnassignedName}} {
		pointer, err := unix.BytePtrFromString(text.value)
		if err != nil {
			return query, err
		}
		*text.target = pointer
	}
	return query, nil
}

// mayLookUp also answers no for a process that has exited.
func (q seatbeltProcessQuery) mayLookUp(pid int, name *byte) bool {
	const globalNameWithoutReport = 2 | 0x40000000 // SANDBOX_FILTER_GLOBAL_NAME | SANDBOX_CHECK_NO_REPORT
	// The name is a variadic argument. Apple silicon passes those on the stack,
	// which is where the ninth argument goes. Intel uses the next register.
	denied, _, _ := syscall_syscall9(q.check, uintptr(pid), uintptr(unsafe.Pointer(q.operation)), globalNameWithoutReport,
		uintptr(unsafe.Pointer(name)), 0, 0, 0, 0, uintptr(unsafe.Pointer(name)))
	return int32(denied) == 0
}

// member checks the command's own name last, so a process that exits in between
// is never mistaken for a member.
func (q seatbeltProcessQuery) member(pid int) bool {
	return !q.mayLookUp(pid, q.unassigned) && q.mayLookUp(pid, q.name)
}

// seatbeltScan is one look at the process list.
type seatbeltScan struct {
	members []int
	// vanished processes exited before they could be checked. Such a process
	// may have been a member that left a child behind after the list was made.
	vanished map[int]bool
}

// provesStopped needs two scans in a row without a member, and no process that
// vanished since the first. Other programs' zombies vanish from both.
func (s seatbeltScan) provesStopped(previous seatbeltScan) bool {
	if len(s.members) > 0 || len(previous.members) > 0 {
		return false
	}
	for pid := range s.vanished {
		if !previous.vanished[pid] {
			return false
		}
	}
	return true
}

// scan signals each member as soon as it is found. A process that keeps forking
// has replaced itself by the time a whole scan is done. Signal 0 only looks.
func (q seatbeltProcessQuery) scan(signal syscall.Signal) (seatbeltScan, error) {
	pids, err := currentUserProcesses()
	if err != nil {
		return seatbeltScan{}, err
	}
	scan := seatbeltScan{vanished: map[int]bool{}}
	for _, listed := range pids {
		pid := int(listed)
		if pid <= 0 {
			continue
		}
		if q.member(pid) {
			scan.members = append(scan.members, pid)
			if killErr := syscall.Kill(pid, signal); killErr != nil && !errors.Is(killErr, syscall.ESRCH) {
				err = fmt.Errorf("signal sandboxed process %d: %w", pid, killErr)
			}
		} else if _, err := unix.Getpgid(pid); errors.Is(err, unix.ESRCH) {
			scan.vanished[pid] = true
		}
	}
	return scan, err
}

// signal sends the signal to every member and reports whether none were left.
func (q seatbeltProcessQuery) signal(signal syscall.Signal) (bool, error) {
	previous, err := q.scan(signal)
	for range seatbeltScanLimit {
		if err != nil || len(previous.members) > 0 {
			return false, err
		}
		var current seatbeltScan
		current, err = q.scan(signal)
		if err == nil && current.provesStopped(previous) {
			return true, nil
		}
		previous = current
	}
	return false, fmt.Errorf("processes kept exiting while the sandboxed command was checked")
}

// currentUserProcesses lists process IDs only. Reading their details in the same
// call is slow enough for a process that keeps forking to slip through unseen.
func currentUserProcesses() ([]int32, error) {
	const (
		procInfoCallListPIDs = 1
		procUIDOnly          = 4
		recordSize           = unsafe.Sizeof(int32(0))
	)
	for capacity := 4096; ; capacity *= 2 {
		pids := make([]int32, capacity)
		bytesRead, _, errno := syscall.Syscall6(unix.SYS_PROC_INFO, procInfoCallListPIDs, procUIDOnly, uintptr(os.Geteuid()), 0,
			uintptr(unsafe.Pointer(unsafe.SliceData(pids))), uintptr(capacity)*recordSize)
		if errno != 0 {
			return nil, fmt.Errorf("list processes: %w", errno)
		}
		if count := int(bytesRead / recordSize); count < capacity {
			return pids[:count], nil
		}
	}
}

// signalSeatbeltTree signals the command's processes and reports whether none
// were left. The first process joins its sandbox only after its release, so it
// is followed by its own identity as well.
func signalSeatbeltTree(ownership Ownership, guardID string, signal syscall.Signal) (bool, error) {
	if len(guardID) != 32 || ownership.ChildPID <= 0 || ownership.ChildIdentityToken == "" {
		return false, fmt.Errorf("sandboxed command identity is incomplete")
	}
	query, err := newSeatbeltProcessQuery(seatbeltCommandName(guardID))
	if err != nil {
		return false, err
	}
	first, err := ProcessIdentityMatches(ownership.ChildPID, ownership.ChildIdentityToken)
	if err != nil {
		return false, err
	}
	if first && !query.member(ownership.ChildPID) {
		_ = syscall.Kill(ownership.ChildPID, signal)
	}
	absent, err := query.signal(signal)
	return absent && !first, err
}

func nativeUnixTreeAbsent(ownership Ownership) (bool, bool, error) {
	guardID, ok := strings.CutPrefix(ownership.TreeIdentityToken, macOSSandboxToken)
	if !ok {
		return false, false, nil
	}
	absent, err := signalSeatbeltTree(ownership, guardID, 0)
	return absent, true, err
}

func terminateNativeUnixTree(ownership Ownership, grace, force time.Duration) (bool, error) {
	guardID, ok := strings.CutPrefix(ownership.TreeIdentityToken, macOSSandboxToken)
	if !ok {
		return false, nil
	}
	if absent, err := signalSeatbeltTree(ownership, guardID, syscall.SIGTERM); absent && err == nil {
		return true, nil
	}
	if absent, err := waitAcknowledgedTreeAbsent(ownership, grace); absent && err == nil {
		return true, nil
	}
	// Scan without pausing. A process that keeps forking must be caught before
	// it can fork again. One that refuses the signal must not protect the others.
	for deadline := time.Now().Add(max(force, seatbeltStopMinimum)); ; {
		absent, err := signalSeatbeltTree(ownership, guardID, syscall.SIGKILL)
		if absent && err == nil {
			return true, nil
		}
		if !time.Now().Before(deadline) {
			return true, errors.Join(fmt.Errorf("sandboxed command %s did not stop", guardID), err)
		}
	}
}
