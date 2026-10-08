package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"unsafe"

	"golang.org/x/sys/unix"
)

// killedSyscalls create sockets, start processes, or change the filesystem.
var killedSyscalls = []uintptr{
	unix.SYS_SOCKET, unix.SYS_CONNECT, unix.SYS_BIND, unix.SYS_IO_URING_SETUP,
	unix.SYS_EXECVE, unix.SYS_EXECVEAT,
	unix.SYS_CREAT, unix.SYS_OPENAT2, unix.SYS_MKNOD, unix.SYS_MKNODAT,
	unix.SYS_MKDIR, unix.SYS_MKDIRAT, unix.SYS_RMDIR, unix.SYS_UNLINK, unix.SYS_UNLINKAT,
	unix.SYS_RENAME, unix.SYS_RENAMEAT, unix.SYS_RENAMEAT2,
	unix.SYS_LINK, unix.SYS_LINKAT, unix.SYS_SYMLINK, unix.SYS_SYMLINKAT,
	unix.SYS_CHMOD, unix.SYS_FCHMOD, unix.SYS_FCHMODAT, unix.SYS_FCHMODAT2,
	unix.SYS_CHOWN, unix.SYS_FCHOWN, unix.SYS_LCHOWN, unix.SYS_FCHOWNAT,
	unix.SYS_TRUNCATE, unix.SYS_FTRUNCATE,
	unix.SYS_UTIME, unix.SYS_UTIMES, unix.SYS_UTIMENSAT, unix.SYS_FUTIMESAT,
	unix.SYS_SETXATTR, unix.SYS_LSETXATTR, unix.SYS_FSETXATTR,
	unix.SYS_REMOVEXATTR, unix.SYS_LREMOVEXATTR, unix.SYS_FREMOVEXATTR,
}

const writeOpenFlags = unix.O_WRONLY | unix.O_RDWR | unix.O_CREAT | unix.O_TRUNC | unix.O_APPEND

// seccomp_data: nr u32 @0, arch u32 @4, ip u64 @8, args[6] u64 @16 (low word first on amd64).
const (
	offNr    = 0
	offArch  = 4
	offArg1  = 16 + 8*1
	offArg2  = 16 + 8*2
	ldAbs    = unix.BPF_LD | unix.BPF_W | unix.BPF_ABS
	jeq      = unix.BPF_JMP | unix.BPF_JEQ | unix.BPF_K
	jset     = unix.BPF_JMP | unix.BPF_JSET | unix.BPF_K
	ret      = unix.BPF_RET | unix.BPF_K
	retAllow = unix.SECCOMP_RET_ALLOW
	retKill  = unix.SECCOMP_RET_KILL_PROCESS
)

func helpSandboxFilter() []unix.SockFilter {
	var prog []unix.SockFilter
	// Jump targets are patched once the label positions are known.
	type patch struct{ at, target int }
	var patches []patch
	const killLabel, openatLabel, openLabel = -1, -2, -3
	emit := func(code uint16, k uint32) int {
		prog = append(prog, unix.SockFilter{Code: code, K: k})
		return len(prog) - 1
	}
	jumpIf := func(code uint16, k uint32, label int) {
		patches = append(patches, patch{emit(code, k), label})
	}

	emit(ldAbs, offArch)
	prog = append(prog, unix.SockFilter{Code: jeq, K: unix.AUDIT_ARCH_X86_64, Jt: 1})
	emit(ret, retKill)
	emit(ldAbs, offNr)
	for _, nr := range killedSyscalls {
		jumpIf(jeq, uint32(nr), killLabel)
	}
	jumpIf(jeq, unix.SYS_OPENAT, openatLabel)
	jumpIf(jeq, unix.SYS_OPEN, openLabel)
	emit(ret, retAllow)
	openatAt := emit(ldAbs, offArg2)
	jumpIf(jset, writeOpenFlags, killLabel)
	emit(ret, retAllow)
	openAt := emit(ldAbs, offArg1)
	jumpIf(jset, writeOpenFlags, killLabel)
	emit(ret, retAllow)
	killAt := emit(ret, retKill)

	labels := map[int]int{killLabel: killAt, openatLabel: openatAt, openLabel: openAt}
	for _, p := range patches {
		prog[p.at].Jt = uint8(labels[p.target] - p.at - 1)
	}
	return prog
}

// applyHelpSandbox kills the whole process on any socket, exec, or
// filesystem-changing syscall, on every thread.
func applyHelpSandbox() error {
	if err := unix.Prctl(unix.PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0); err != nil {
		return fmt.Errorf("no_new_privs: %w", err)
	}
	filter := helpSandboxFilter()
	prog := unix.SockFprog{Len: uint16(len(filter)), Filter: &filter[0]}
	if _, _, errno := unix.Syscall(unix.SYS_SECCOMP, unix.SECCOMP_SET_MODE_FILTER,
		unix.SECCOMP_FILTER_FLAG_TSYNC, uintptr(unsafe.Pointer(&prog))); errno != 0 {
		return fmt.Errorf("seccomp: %w", errno)
	}
	return nil
}

// violations are deliberate side effects that prove the sandbox kills them.
var violations = map[string]func(){
	"tcp-socket":  func() { _, _ = unix.Socket(unix.AF_INET, unix.SOCK_STREAM, 0) },
	"unix-socket": func() { _, _ = unix.Socket(unix.AF_UNIX, unix.SOCK_STREAM, 0) },
	"create-file": func() { _ = os.WriteFile(filepath.Join(os.TempDir(), "x"), nil, 0o600) },
	"mkdir":       func() { _ = os.Mkdir(filepath.Join(os.TempDir(), "d"), 0o700) },
	"remove":      func() { _ = os.Remove(filepath.Join(os.TempDir(), "missing")) },
	"exec":        func() { _ = exec.Command("/bin/true").Run() }, //nolint:noctx // killed before it matters
}
