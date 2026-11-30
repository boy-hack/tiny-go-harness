//go:build windows

package tools

import (
	"context"
	"os/exec"
	"strconv"
	"syscall"
)

func startProcessTree(ctx context.Context, cmd *exec.Cmd) (func(), error) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: syscall.CREATE_NEW_PROCESS_GROUP,
	}
	killTree := func() error {
		if cmd.Process == nil {
			return nil
		}
		pid := cmd.Process.Pid
		_ = exec.Command("taskkill", "/T", "/F", "/PID", strconv.Itoa(pid)).Run()
		return cmd.Process.Kill()
	}
	cmd.Cancel = killTree
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return func() {
		if ctx.Err() != nil {
			_ = killTree()
		}
	}, nil
}
