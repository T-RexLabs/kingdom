//go:build darwin || linux

package processguardian

import (
	"fmt"
	"os"
	"os/exec"

	"golang.org/x/sys/unix"
)

// The guardian inherits its IPC on descriptors 3 through 8, then the
// platform's reservation descriptors, then the command's extra files.
const guardianFirstReservationFD = 9

func configureGuardianIO(cmd *exec.Cmd, spec, control, status, stdout, stderr, stdin *os.File) {
	cmd.ExtraFiles = []*os.File{spec, control, status, stdout, stderr, stdin}
}

func guardianFiles() (*os.File, *os.File, *os.File, *os.File, *os.File, *os.File, error) {
	return os.NewFile(3, "guardian-spec"), os.NewFile(4, "guardian-control"), os.NewFile(5, "guardian-status"), os.NewFile(6, "guardian-stdout"), os.NewFile(7, "guardian-stderr"), os.NewFile(8, "guardian-stdin"), nil
}

// attachGuardianExtraFiles runs after the reservation is attached, so the
// guardian finds the extra files right after it.
func attachGuardianExtraFiles(cmd *exec.Cmd, files []*os.File) error {
	cmd.ExtraFiles = append(cmd.ExtraFiles, files...)
	return nil
}

// guardianExtraFiles opens the command's inherited extra files. They stay
// private to the guardian until a launcher hands them to the command.
func guardianExtraFiles(spec wireSpec) ([]*os.File, error) {
	first := guardianFirstReservationFD + guardianReservationDescriptors(spec)
	files := make([]*os.File, spec.ExtraFiles)
	for index := range files {
		fd := first + index
		if _, err := unix.FcntlInt(uintptr(fd), unix.F_SETFD, unix.FD_CLOEXEC); err != nil {
			closeFiles(files[:index]...)
			return nil, fmt.Errorf("open guardian command extra file %d: %w", index, err)
		}
		files[index] = os.NewFile(uintptr(fd), fmt.Sprintf("guardian-extra-file-%d", index))
	}
	return files, nil
}
