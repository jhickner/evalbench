//go:build windows

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	pythonOnce = sync.OnceValues(func() ([]string, error) {
		if p := os.Getenv("EVALBENCH_PYTHON"); p != "" {
			return []string{p}, nil
		}
		var alias []string
		for _, c := range [][]string{{"python3"}, {"python"}, {"py", "-3"}} {
			p, err := exec.LookPath(c[0])
			if err != nil {
				continue
			}
			argv := append([]string{p}, c[1:]...)
			if strings.Contains(strings.ToLower(p), `\windowsapps\`) {
				if alias == nil {
					alias = argv
				}
				continue
			}
			return argv, nil
		}
		if alias != nil {
			return alias, nil
		}
		return nil, errors.New("python not found: install Python 3 (python.org) or set EVALBENCH_PYTHON to python.exe")
	})
	findBash = sync.OnceValues(func() (string, error) {
		var cands []string
		for _, k := range []string{"EVALBENCH_BASH", "CLAUDE_CODE_GIT_BASH_PATH"} {
			if v := os.Getenv(k); v != "" {
				cands = append(cands, v)
			}
		}
		for _, n := range []string{"bash", "sh"} {
			if p, err := exec.LookPath(n); err == nil {
				low := strings.ToLower(p)
				if !strings.Contains(low, `\system32\`) && !strings.Contains(low, `\windowsapps\`) {
					cands = append(cands, p)
				}
			}
		}
		if p, err := exec.LookPath("git"); err == nil {
			d := filepath.Dir(p)
			cands = append(cands, filepath.Join(d, `..\bin\bash.exe`), filepath.Join(d, `..\..\bin\bash.exe`), filepath.Join(d, `..\usr\bin\bash.exe`))
		}
		for _, k := range []string{"ProgramW6432", "ProgramFiles", "ProgramFiles(x86)"} {
			if v := os.Getenv(k); v != "" {
				cands = append(cands, filepath.Join(v, `Git\bin\bash.exe`))
			}
		}
		if v := os.Getenv("LOCALAPPDATA"); v != "" {
			cands = append(cands, filepath.Join(v, `Programs\Git\bin\bash.exe`))
		}
		for _, c := range cands {
			if info, err := os.Stat(c); err == nil && info.Mode().IsRegular() {
				return c, nil
			}
		}
		return "", errors.New("bash not found: install Git for Windows or set EVALBENCH_BASH to bash.exe")
	})
	npmShim     = regexp.MustCompile(`"%~?dp0%?\\([^"]+)"\s+%\*`)
	resumeProc  = windows.NewLazySystemDLL("ntdll.dll").NewProc("NtResumeProcess")
	windowsBase = []string{"SYSTEMROOT", "WINDIR", "SYSTEMDRIVE", "COMSPEC", "PATHEXT", "PROGRAMDATA", "PROGRAMFILES", "PROGRAMFILES(X86)", "PROGRAMW6432",
		"COMMONPROGRAMFILES", "APPDATA", "LOCALAPPDATA", "NUMBER_OF_PROCESSORS", "PROCESSOR_ARCHITECTURE", "OS",
		"CLAUDE_CODE_GIT_BASH_PATH", "EVALBENCH_BASH", "EVALBENCH_PYTHON"}
)

func findPython() ([]string, error) {
	p, err := pythonOnce()
	return slices.Clone(p), err
}

func interpreter(name string) ([]string, bool, error) {
	name = strings.TrimSuffix(strings.ToLower(name), ".exe")
	switch {
	case name == "python" || strings.HasPrefix(name, "python3"):
		p, err := findPython()
		return p, true, err
	case name == "sh" || name == "bash" || name == "dash":
		p, err := findBash()
		if err != nil {
			return nil, true, err
		}
		return []string{p}, true, nil
	}
	return nil, false, nil
}

func powershell() []string {
	ps := "powershell"
	if _, err := exec.LookPath("pwsh"); err == nil {
		ps = "pwsh"
	}
	return []string{ps, "-NoProfile", "-ExecutionPolicy", "Bypass", "-File"}
}

func scriptArgv(p string) ([]string, error) {
	switch strings.ToLower(filepath.Ext(p)) {
	case ".ps1":
		return append(powershell(), p), nil
	case ".py":
		pre, err := findPython()
		if err != nil {
			return nil, err
		}
		return append(pre, p), nil
	case ".sh", ".bash":
		b, err := findBash()
		if err != nil {
			return nil, err
		}
		return []string{b, filepath.ToSlash(p)}, nil
	case ".js", ".mjs", ".cjs":
		return []string{"node", p}, nil
	case ".cmd", ".bat":
		return unshim(p), nil
	case ".exe", ".com":
		return []string{p}, nil
	}
	sb := shebang(p)
	if len(sb) == 0 {
		return []string{p}, nil
	}
	if strings.EqualFold(filepath.Base(sb[0]), "env") {
		sb = sb[1:]
		if len(sb) > 0 && sb[0] == "-S" {
			sb = sb[1:]
		}
		if len(sb) == 0 {
			return []string{p}, nil
		}
	}
	name := sb[0][strings.LastIndexAny(sb[0], `/\`)+1:]
	pre, ok, err := interpreter(name)
	if err != nil {
		return nil, err
	}
	if !ok {
		pre = []string{name}
	}
	arg := p
	if strings.EqualFold(filepath.Base(pre[0]), "bash.exe") {
		arg = filepath.ToSlash(p)
	}
	return append(append(pre, sb[1:]...), arg), nil
}

func unshim(p string) []string {
	b, err := os.ReadFile(p)
	if err != nil {
		return []string{p}
	}
	m := npmShim.FindSubmatch(b)
	if m == nil {
		return []string{p}
	}
	dir := filepath.Dir(p)
	target := filepath.Join(dir, string(m[1]))
	if _, err := os.Stat(target); err != nil {
		return []string{p}
	}
	switch strings.ToLower(filepath.Ext(target)) {
	case ".js", ".mjs", ".cjs":
		node := filepath.Join(dir, "node.exe")
		if _, err := os.Stat(node); err != nil {
			node = "node"
		}
		return []string{node, target}
	case ".exe":
		return []string{target}
	}
	return []string{p}
}

func platformArgv(args []string) ([]string, error) {
	a0 := args[0]
	var pre []string
	var err error
	switch {
	case !strings.ContainsAny(a0, `/\:`):
		if p, ok, e := interpreter(a0); ok {
			pre, err = p, e
		} else if lp, e := exec.LookPath(a0); e == nil {
			pre = []string{a0}
			if ext := strings.ToLower(filepath.Ext(lp)); ext == ".cmd" || ext == ".bat" {
				if u := unshim(lp); u[0] != lp {
					pre = u
				}
			}
		} else {
			pre = []string{a0}
		}
	default:
		pre, err = scriptArgv(a0)
	}
	if len(pre) == 0 {
		pre = []string{a0}
	}
	return append(pre, args[1:]...), err
}

func platformEnv(m map[string]string) {
	for _, k := range windowsBase {
		if _, ok := m[k]; !ok {
			if v, ok := os.LookupEnv(k); ok {
				m[k] = v
			}
		}
	}
	if h, ok := m["HOME"]; ok {
		m["USERPROFILE"] = h
	}
	if t, ok := m["TMPDIR"]; ok {
		m["TEMP"], m["TMP"] = t, t
	}
}

func readNoFollow(p string, max int64) ([]byte, error) {
	info, err := os.Lstat(p)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s: not a regular file", p)
	}
	f, err := os.Open(p)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(io.LimitReader(f, max+1))
}

func startDetached(exe string, args []string, log *os.File) (*exec.Cmd, error) {
	var err error
	for _, flags := range []uint32{windows.CREATE_BREAKAWAY_FROM_JOB, 0} {
		cmd := exec.Command(exe, args...)
		cmd.Stdout, cmd.Stderr = log, log
		cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: flags | windows.CREATE_NEW_PROCESS_GROUP | windows.CREATE_NO_WINDOW}
		if err = cmd.Start(); err == nil {
			return cmd, nil
		}
	}
	return nil, err
}

func newJob() (windows.Handle, error) {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return 0, err
	}
	info := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{BasicLimitInformation: windows.JOBOBJECT_BASIC_LIMIT_INFORMATION{LimitFlags: windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE}}
	if _, err := windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info))); err != nil {
		windows.CloseHandle(job)
		return 0, err
	}
	return job, nil
}

func attach(job windows.Handle, pid int) (inJob bool, err error) {
	h, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE|windows.PROCESS_SUSPEND_RESUME, false, uint32(pid))
	if err != nil {
		return false, err
	}
	defer windows.CloseHandle(h)
	inJob = windows.AssignProcessToJobObject(job, h) == nil
	if r, _, e := resumeProc.Call(uintptr(h)); r != 0 {
		return inJob, fmt.Errorf("resume process: %v", e)
	}
	return inJob, nil
}

func killTree(pid int) {
	exec.Command("taskkill", "/T", "/F", "/PID", fmt.Sprint(pid)).Run()
}

func runGroup(ctx context.Context, cmd *exec.Cmd, limit time.Duration) (timedOut bool, err error) {
	job, jerr := newJob()
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	if jerr == nil {
		cmd.SysProcAttr.CreationFlags |= windows.CREATE_SUSPENDED
		defer windows.CloseHandle(job)
	}
	cmd.WaitDelay = killGrace
	if err := cmd.Start(); err != nil {
		return false, err
	}
	pid := cmd.Process.Pid
	inJob := false
	if jerr == nil {
		var aerr error
		if inJob, aerr = attach(job, pid); aerr != nil {
			cmd.Process.Kill()
			cmd.Wait()
			return false, aerr
		}
	}
	kill := func() {
		if inJob {
			windows.TerminateJobObject(job, 1)
		} else {
			killTree(pid)
		}
	}
	defer kill()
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
	kill()
	select {
	case err = <-done:
	case <-time.After(killGrace):
		cmd.Process.Kill()
		err = <-done
	}
	return timedOut, err
}
