package hold

import (
	"os"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

func openPair() (*os.File, *os.File, error) {
	fd, err := unix.Open("/dev/ptmx", unix.O_RDWR|unix.O_NOCTTY|unix.O_CLOEXEC|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, nil, err
	}
	ptm := os.NewFile(uintptr(fd), "/dev/ptmx")
	if err := unix.IoctlSetPointerInt(fd, unix.TIOCSPTLCK, 0); err != nil {
		ptm.Close()
		return nil, nil, err
	}
	n, err := unix.IoctlGetInt(fd, unix.TIOCGPTN)
	if err != nil {
		ptm.Close()
		return nil, nil, err
	}
	pts, err := os.OpenFile("/dev/pts/"+strconv.Itoa(n), os.O_RDWR|unix.O_NOCTTY, 0)
	if err != nil {
		ptm.Close()
		return nil, nil, err
	}
	return ptm, pts, nil
}

// keeping is true in a keeper, whose children all come from its program, and false in a runner that sweeps.
var keeping bool

// adopt makes programs that lose their parent children of the keeper, so none can slip away.
func adopt() {
	keeping = true
	_ = unix.Prctl(unix.PR_SET_CHILD_SUBREAPER, 1, 0, 0, 0)
}

type proc struct{ pid, up, session int }

func look(pid string) (p proc, state, start string) {
	b, err := os.ReadFile("/proc/" + pid + "/stat")
	if err != nil {
		return
	}
	s := string(b)
	f := strings.Fields(s[strings.LastIndexByte(s, ')')+1:]) // a name may hold spaces and brackets
	if len(f) < 20 {
		return
	}
	p.pid, _ = strconv.Atoi(pid)
	p.up, _ = strconv.Atoi(f[1])
	p.session, _ = strconv.Atoi(f[3])
	return p, f[0], f[19]
}

func began(pid int) string { _, _, start := look(strconv.Itoa(pid)); return start }

// kin finds everything that came from the program: its session, and all who descend from the program or were left to
// the keeper.
func kin(pid int) []int {
	es, err := os.ReadDir("/proc")
	if err != nil {
		return nil
	}
	all, dead := []proc{}, map[int]bool{}
	for _, e := range es {
		if n := e.Name(); n[0] >= '0' && n[0] <= '9' {
			if p, state, _ := look(n); p.pid > 0 {
				all = append(all, p)
				dead[p.pid] = state == "Z" || state == "X"
			}
		}
	}
	me := os.Getpid()
	ours := map[int]bool{pid: true}
	if keeping {
		ours[me] = true
	}
	for grew := true; grew; {
		grew = false
		for _, p := range all {
			if !ours[p.pid] && (ours[p.up] || p.session == pid) {
				ours[p.pid], grew = true, true
			}
		}
	}
	out := []int{}
	for p := range ours {
		if _, there := dead[p]; there && !dead[p] && p != me {
			out = append(out, p)
		}
	}
	return out
}
