//go:build !windows

package main

import (
	"context"
	"io"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"
)

func platformArgv(args []string) ([]string, error) {
	if !strings.ContainsRune(args[0], '/') {
		return args, nil
	}
	if info, err := os.Stat(args[0]); err == nil && info.Mode().IsRegular() && info.Mode()&0o111 == 0 {
		if sb := shebang(args[0]); len(sb) > 0 {
			return append(append(sb, args[0]), args[1:]...), nil
		}
	}
	return args, nil
}

func platformEnv(map[string]string) {}

func readNoFollow(p string, max int64) ([]byte, error) {
	f, err := os.OpenFile(p, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(io.LimitReader(f, max+1))
}

func startDetached(exe string, args []string, log *os.File) (*exec.Cmd, error) {
	cmd := exec.Command(exe, args...)
	cmd.Stdout, cmd.Stderr = log, log
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	return cmd, cmd.Start()
}

func runGroup(ctx context.Context, cmd *exec.Cmd, limit time.Duration) (timedOut bool, err error) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.WaitDelay = killGrace
	if err := cmd.Start(); err != nil {
		return false, err
	}
	pid := cmd.Process.Pid
	defer syscall.Kill(-pid, syscall.SIGKILL)
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	var expire <-chan time.Time
	if limit > 0 {
		t := time.NewTimer(limit)
		defer t.Stop()
		expire = t.C
	}
	select {
	case err := <-done:
		return false, err
	case <-expire:
		timedOut = true
	case <-ctx.Done():
	}
	syscall.Kill(-pid, syscall.SIGTERM)
	select {
	case err = <-done:
	case <-time.After(killGrace):
		syscall.Kill(-pid, syscall.SIGKILL)
		err = <-done
	}
	return timedOut, err
}
