//go:build windows

package procs

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

var (
	kernel32                       = syscall.NewLazyDLL("kernel32.dll")
	iphlpapi                       = syscall.NewLazyDLL("iphlpapi.dll")
	procCreateJobObjectW           = kernel32.NewProc("CreateJobObjectW")
	procSetInformationJobObject    = kernel32.NewProc("SetInformationJobObject")
	procAssignProcessToJobObject   = kernel32.NewProc("AssignProcessToJobObject")
	procQueryFullProcessImageNameW = kernel32.NewProc("QueryFullProcessImageNameW")
	procGetDiskFreeSpaceExW        = kernel32.NewProc("GetDiskFreeSpaceExW")
	procGetLogicalDrives           = kernel32.NewProc("GetLogicalDrives")
	procGetExtendedTcpTable        = iphlpapi.NewProc("GetExtendedTcpTable")
	procGetExtendedUdpTable        = iphlpapi.NewProc("GetExtendedUdpTable")
	user32                         = syscall.NewLazyDLL("user32.dll")
	procEnumWindows                = user32.NewProc("EnumWindows")
	procGetWindowThreadProcessId   = user32.NewProc("GetWindowThreadProcessId")
	procIsWindowVisible            = user32.NewProc("IsWindowVisible")
	procIsIconic                   = user32.NewProc("IsIconic")
	procShowWindow                 = user32.NewProc("ShowWindow")
	procSetForegroundWindow        = user32.NewProc("SetForegroundWindow")
	procKeybdEvent                 = user32.NewProc("keybd_event")
)

var (
	focusMu     sync.Mutex
	focusPID    uint32
	focusWindow uintptr
	enumWindows = syscall.NewCallback(func(hwnd, _ uintptr) uintptr {
		var pid uint32
		procGetWindowThreadProcessId.Call(hwnd, uintptr(unsafe.Pointer(&pid)))
		if pid == focusPID {
			if v, _, _ := procIsWindowVisible.Call(hwnd); v != 0 {
				focusWindow = hwnd
				return 0
			}
		}
		return 1
	})
)

// Focus brings the main window of process pid to the front.
func Focus(pid int) bool {
	focusMu.Lock()
	defer focusMu.Unlock()
	focusPID, focusWindow = uint32(pid), 0
	procEnumWindows.Call(enumWindows, 0)
	if focusWindow == 0 {
		return false
	}
	if iconic, _, _ := procIsIconic.Call(focusWindow); iconic != 0 {
		procShowWindow.Call(focusWindow, 9) // SW_RESTORE
	}
	// Windows lets only the program the user is using bring another window to
	// the front, and the launcher runs in the background (the user clicked in
	// its browser window). A synthetic Alt tap first is the long-standing way
	// to let the switch through; without it the game's taskbar button may
	// only flash.
	procKeybdEvent.Call(0x12, 0, 0, 0) // VK_MENU down
	procKeybdEvent.Call(0x12, 0, 2, 0) // VK_MENU up (KEYEVENTF_KEYUP)
	r, _, _ := procSetForegroundWindow.Call(focusWindow)
	return r != 0
}

const (
	jobObjectExtendedLimitInformationClass = 9
	jobObjectLimitBreakawayOK              = 0x00000800
	jobObjectLimitKillOnJobClose           = 0x00002000
	createNoWindow                         = 0x08000000
	createBreakawayFromJob                 = 0x01000000
	processTerminate                       = 0x0001
	processSetQuota                        = 0x0100
	processQueryLimitedInformation         = 0x1000
	errorInsufficientBuffer                = 122
	afInet                                 = 2
	tcpTableOwnerPIDListener               = 3
	udpTableOwnerPID                       = 1
)

type jobBasicLimits struct {
	PerProcessUserTimeLimit int64
	PerJobUserTimeLimit     int64
	LimitFlags              uint32
	MinimumWorkingSetSize   uintptr
	MaximumWorkingSetSize   uintptr
	ActiveProcessLimit      uint32
	Affinity                uintptr
	PriorityClass           uint32
	SchedulingClass         uint32
}

type ioCounters struct {
	ReadOperationCount, WriteOperationCount, OtherOperationCount uint64
	ReadTransferCount, WriteTransferCount, OtherTransferCount    uint64
}

type jobExtendedLimits struct {
	BasicLimitInformation jobBasicLimits
	IoInfo                ioCounters
	ProcessMemoryLimit    uintptr
	JobMemoryLimit        uintptr
	PeakProcessMemoryUsed uintptr
	PeakJobMemoryUsed     uintptr
}

var (
	jobOnce    sync.Once
	job        syscall.Handle
	jobSelf    bool // the launcher itself is in the job, so children join automatically
	jobInitErr error
)

// Init puts the launcher in a job object that kills every server program when
// the launcher exits, even if it crashes. Call it once at startup. The game is
// started outside the job (see Spec.Visible).
func Init() error {
	jobOnce.Do(func() {
		h, _, err := procCreateJobObjectW.Call(0, 0)
		if h == 0 {
			jobInitErr = err
			return
		}
		job = syscall.Handle(h)
		var info jobExtendedLimits
		info.BasicLimitInformation.LimitFlags = jobObjectLimitKillOnJobClose | jobObjectLimitBreakawayOK
		r, _, err := procSetInformationJobObject.Call(uintptr(job), jobObjectExtendedLimitInformationClass,
			uintptr(unsafe.Pointer(&info)), unsafe.Sizeof(info))
		if r == 0 {
			syscall.CloseHandle(job)
			job = 0
			jobInitErr = err
			return
		}
		self, _ := syscall.GetCurrentProcess()
		if r, _, _ := procAssignProcessToJobObject.Call(uintptr(job), uintptr(self)); r != 0 {
			jobSelf = true
		}
	})
	return jobInitErr
}

func sysProcAttr(s Spec) *syscall.SysProcAttr {
	if s.Visible {
		flags := uint32(0)
		if jobSelf {
			flags |= createBreakawayFromJob
		}
		return &syscall.SysProcAttr{CreationFlags: flags}
	}
	return &syscall.SysProcAttr{HideWindow: true, CreationFlags: createNoWindow}
}

// terminate ends a program at once: Windows has no gentler way for a program
// without a window.
func terminate(p *os.Process) error { return p.Kill() }

// alive reports whether a process still runs.
func alive(pid int) bool { return !WaitExit(pid, 0) }

func startCmd(cmd *exec.Cmd, visible bool) (*exec.Cmd, error) {
	err := cmd.Start()
	if err != nil && visible && cmd.SysProcAttr != nil && cmd.SysProcAttr.CreationFlags&createBreakawayFromJob != 0 {
		// An outer job may forbid breakaway; then the game simply stays in ours.
		retry := exec.Command(cmd.Path, cmd.Args[1:]...)
		retry.Dir, retry.Env = cmd.Dir, cmd.Env
		retry.SysProcAttr = &syscall.SysProcAttr{}
		if err2 := retry.Start(); err2 != nil {
			return nil, err
		}
		return retry, nil
	}
	if err != nil {
		return nil, err
	}
	if !visible && job != 0 && !jobSelf {
		if h, e := syscall.OpenProcess(processSetQuota|processTerminate, false, uint32(cmd.Process.Pid)); e == nil {
			procAssignProcessToJobObject.Call(uintptr(job), uintptr(h))
			syscall.CloseHandle(h)
		}
	}
	return cmd, nil
}

func imagePath(pid uint32) string {
	h, err := syscall.OpenProcess(processQueryLimitedInformation, false, pid)
	if err != nil {
		return ""
	}
	defer syscall.CloseHandle(h)
	buf := make([]uint16, 32768)
	n := uint32(len(buf))
	r, _, _ := procQueryFullProcessImageNameW.Call(uintptr(h), 0, uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&n)))
	if r == 0 {
		return ""
	}
	return syscall.UTF16ToString(buf[:n])
}

// List returns running processes whose file name is one of names (all
// processes when names is empty).
func List(names []string) ([]ProcessInfo, error) {
	want := map[string]bool{}
	for _, n := range names {
		want[strings.ToLower(n)] = true
	}
	snap, err := syscall.CreateToolhelp32Snapshot(syscall.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil, err
	}
	defer syscall.CloseHandle(snap)
	var e syscall.ProcessEntry32
	e.Size = uint32(unsafe.Sizeof(e))
	var out []ProcessInfo
	for err = syscall.Process32First(snap, &e); err == nil; err = syscall.Process32Next(snap, &e) {
		name := syscall.UTF16ToString(e.ExeFile[:])
		if len(want) > 0 && !want[strings.ToLower(name)] {
			continue
		}
		out = append(out, ProcessInfo{PID: int(e.ProcessID), Name: name, Path: imagePath(e.ProcessID)})
	}
	return out, nil
}

func under(path, dir string) bool {
	if path == "" || dir == "" {
		return false
	}
	p := strings.ToLower(filepath.Clean(path))
	d := strings.ToLower(filepath.Clean(dir)) + `\`
	return strings.HasPrefix(p, d)
}

// KillUnder ends every process named in names whose executable lives inside
// dir: programs left over from an earlier session. It never touches programs
// elsewhere on the computer, nor the processes listed in keep (the launcher's
// own running programs).
func KillUnder(dir string, names []string, keep ...int) ([]ProcessInfo, error) {
	procs, err := List(names)
	if err != nil {
		return nil, err
	}
	var killed []ProcessInfo
	var errs []error
	for _, p := range procs {
		if !under(p.Path, dir) || slices.Contains(keep, p.PID) {
			continue
		}
		h, err := syscall.OpenProcess(processTerminate|syscall.SYNCHRONIZE, false, uint32(p.PID))
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if err := syscall.TerminateProcess(h, 1); err != nil {
			errs = append(errs, err)
		} else {
			syscall.WaitForSingleObject(h, 10000)
			killed = append(killed, p)
		}
		syscall.CloseHandle(h)
	}
	return killed, errors.Join(errs...)
}

func table(proc *syscall.LazyProc, class uintptr) ([]byte, error) {
	if err := proc.Find(); err != nil {
		return nil, err
	}
	var size uint32
	for i := 0; i < 5; i++ {
		var buf []byte
		var r uintptr
		if size == 0 {
			r, _, _ = proc.Call(0, uintptr(unsafe.Pointer(&size)), 0, afInet, class, 0)
		} else {
			buf = make([]byte, size)
			r, _, _ = proc.Call(uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size)), 0, afInet, class, 0)
		}
		switch r {
		case 0:
			if buf == nil {
				continue
			}
			return buf, nil
		case errorInsufficientBuffer:
			size += 4096
			continue
		default:
			return nil, syscall.Errno(r)
		}
	}
	return nil, errors.New("could not read the port table")
}

func ntohs(v uint32) int { return int((v&0xff)<<8 | (v>>8)&0xff) }

// PortOwners returns which processes listen on the given IPv4 ports.
func PortOwners(tcp, udp []int) ([]PortUse, error) {
	wantT, wantU := map[int]bool{}, map[int]bool{}
	for _, p := range tcp {
		wantT[p] = true
	}
	for _, p := range udp {
		wantU[p] = true
	}
	var out []PortUse
	if len(tcp) > 0 {
		buf, err := table(procGetExtendedTcpTable, tcpTableOwnerPIDListener)
		if err != nil {
			return nil, err
		}
		n := *(*uint32)(unsafe.Pointer(&buf[0]))
		for i := uint32(0); i < n; i++ {
			off := 4 + int(i)*24
			if off+24 > len(buf) {
				break
			}
			row := (*[6]uint32)(unsafe.Pointer(&buf[off]))
			if port := ntohs(row[2]); wantT[port] {
				out = append(out, PortUse{Port: port, Proto: "tcp", PID: int(row[5])})
			}
		}
	}
	if len(udp) > 0 {
		buf, err := table(procGetExtendedUdpTable, udpTableOwnerPID)
		if err != nil {
			return nil, err
		}
		n := *(*uint32)(unsafe.Pointer(&buf[0]))
		for i := uint32(0); i < n; i++ {
			off := 4 + int(i)*12
			if off+12 > len(buf) {
				break
			}
			row := (*[3]uint32)(unsafe.Pointer(&buf[off]))
			if port := ntohs(row[1]); wantU[port] {
				out = append(out, PortUse{Port: port, Proto: "udp", PID: int(row[2])})
			}
		}
	}
	return out, nil
}

// FreeSpace returns the bytes available to the user on the drive holding path.
func FreeSpace(path string) (uint64, error) {
	p, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return 0, err
	}
	var avail, total, free uint64
	r, _, err := procGetDiskFreeSpaceExW.Call(uintptr(unsafe.Pointer(p)), uintptr(unsafe.Pointer(&avail)),
		uintptr(unsafe.Pointer(&total)), uintptr(unsafe.Pointer(&free)))
	if r == 0 {
		return 0, err
	}
	return avail, nil
}

// Drives lists the drive roots (C:\, D:\, …) without touching the drives, so
// an empty DVD drive does not stall the list.
func Drives() []string {
	mask, _, _ := procGetLogicalDrives.Call()
	var out []string
	for i := 0; i < 26; i++ {
		if mask&(1<<uint(i)) != 0 {
			out = append(out, string(rune('A'+i))+`:\`)
		}
	}
	return out
}

// StartDetached starts a program that keeps running when the launcher exits
// (the updated launcher taking over): outside the launcher's job, or, where
// an outer job forbids breaking away, inside it after the job stops killing
// its processes when the launcher exits. The server programs are stopped
// before an update, so nothing else depends on that.
func StartDetached(path string, args ...string) error {
	cmd := exec.Command(path, args...)
	cmd.SysProcAttr = sysProcAttr(Spec{Visible: true})
	err := cmd.Start()
	if err != nil && jobSelf {
		var info jobExtendedLimits
		info.BasicLimitInformation.LimitFlags = jobObjectLimitBreakawayOK
		procSetInformationJobObject.Call(uintptr(job), jobObjectExtendedLimitInformationClass,
			uintptr(unsafe.Pointer(&info)), unsafe.Sizeof(info))
		cmd = exec.Command(path, args...)
		cmd.SysProcAttr = &syscall.SysProcAttr{}
		err = cmd.Start()
	}
	if err != nil {
		return err
	}
	return cmd.Process.Release()
}

// WaitExit waits up to timeout for a process to end; true if it has.
func WaitExit(pid int, timeout time.Duration) bool {
	h, err := syscall.OpenProcess(syscall.SYNCHRONIZE, false, uint32(pid))
	if err != nil {
		return true // gone already (or never existed)
	}
	defer syscall.CloseHandle(h)
	ev, _ := syscall.WaitForSingleObject(h, uint32(timeout/time.Millisecond))
	return ev == syscall.WAIT_OBJECT_0
}
