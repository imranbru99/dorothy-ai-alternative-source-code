package hold

import (
	"bytes"
	"os"
	"strconv"

	"golang.org/x/sys/unix"
)

func openPair() (*os.File, *os.File, error) {
	fd, err := unix.Open("/dev/ptmx", unix.O_RDWR|unix.O_NOCTTY|unix.O_CLOEXEC|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, nil, err
	}
	ptm := os.NewFile(uintptr(fd), "/dev/ptmx")
	name := make([]byte, 128)
	for _, step := range []func() error{
		func() error { return unix.IoctlSetInt(fd, unix.TIOCPTYGRANT, 0) },
		func() error { return unix.IoctlSetInt(fd, unix.TIOCPTYUNLK, 0) },
		func() error { return ptyName(fd, name) },
	} {
		if err := step(); err != nil {
			ptm.Close()
			return nil, nil, err
		}
	}
	pts, err := os.OpenFile(string(name[:bytes.IndexByte(name, 0)]), os.O_RDWR|unix.O_NOCTTY, 0)
	if err != nil {
		ptm.Close()
		return nil, nil, err
	}
	return ptm, pts, nil
}

func adopt() {}

func began(pid int) string {
	k, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if err != nil {
		return ""
	}
	return strconv.FormatInt(k.Proc.P_starttime.Sec, 10) + "." + strconv.Itoa(int(k.Proc.P_starttime.Usec))
}

// kin finds the group of the program and its descendants. macOS does not hand orphans to the keeper, so a program that
// leaves its group and its parent is not found here.
func kin(pid int) []int {
	ks, err := unix.SysctlKinfoProcSlice("kern.proc.all")
	if err != nil {
		return nil
	}
	ours := map[int]bool{pid: true}
	for grew := true; grew; {
		grew = false
		for _, k := range ks {
			p := int(k.Proc.P_pid)
			if !ours[p] && (ours[int(k.Eproc.Ppid)] || int(k.Eproc.Pgid) == pid) {
				ours[p], grew = true, true
			}
		}
	}
	out := []int{}
	for _, k := range ks {
		if p := int(k.Proc.P_pid); ours[p] && k.Proc.P_stat != 5 && p != os.Getpid() {
			out = append(out, p)
		}
	}
	return out
}
