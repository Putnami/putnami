package machineproc

import (
	"errors"
	"fmt"
	"os"

	"golang.org/x/sys/unix"
)

const (
	ioctlGetTermios = unix.TIOCGETA
	ioctlSetTermios = unix.TIOCSETA
)

// openPTY opens a pseudo-terminal: its master and its slave, both
// close-on-exec. The slave of the master of minor n is /dev/ttys<n>, n on at
// least three digits; the slave opened must carry that minor.
func openPTY() (master, slave *os.File, err error) {
	mfd, err := unix.Open("/dev/ptmx", unix.O_RDWR|unix.O_NOCTTY|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, nil, err
	}
	master = os.NewFile(uintptr(mfd), "pty-master")
	sfd, err := openPTYSlave(mfd)
	if err != nil {
		_ = master.Close()
		return nil, nil, err
	}
	return master, os.NewFile(uintptr(sfd), "pty-slave"), nil
}

// openPTYSlave grants and unlocks the slave of the master mfd, and opens it.
func openPTYSlave(mfd int) (int, error) {
	if err := unix.IoctlSetInt(mfd, unix.TIOCPTYGRANT, 0); err != nil {
		return -1, err
	}
	if err := unix.IoctlSetInt(mfd, unix.TIOCPTYUNLK, 0); err != nil {
		return -1, err
	}
	var st unix.Stat_t
	if err := unix.Fstat(mfd, &st); err != nil {
		return -1, err
	}
	minor := unix.Minor(uint64(st.Rdev))
	sfd, err := unix.Open(fmt.Sprintf("/dev/ttys%03d", minor), unix.O_RDWR|unix.O_NOCTTY|unix.O_CLOEXEC, 0)
	if err != nil {
		return -1, err
	}
	if err := unix.Fstat(sfd, &st); err != nil || unix.Minor(uint64(st.Rdev)) != minor {
		_ = unix.Close(sfd)
		return -1, errors.Join(errors.New("pty: the slave opened is not the master's"), err)
	}
	return sfd, nil
}
