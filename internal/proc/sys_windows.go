//go:build windows

package proc

import (
	"os"
	"os/exec"
	"strconv"
	"syscall"
)

const (
	createNewProcessGroup = 0x00000200
	createNoWindow        = 0x08000000
)

func isolate(cmd *exec.Cmd) {
	// CREATE_NO_WINDOW matches GitHub CLI: children inherit a hidden console
	// instead of flashing a new window. CREATE_NEW_PROCESS_GROUP keeps Ctrl+C
	// in the parent from being delivered to the child.
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: createNewProcessGroup | createNoWindow,
	}
}

func killTree(p *os.Process) error {
	kill := exec.Command("taskkill", "/T", "/F", "/PID", strconv.Itoa(p.Pid))
	kill.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: createNoWindow}
	if err := kill.Run(); err != nil {
		return p.Kill()
	}
	return nil
}
