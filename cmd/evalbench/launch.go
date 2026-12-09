package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

func runArgs(path string, opts RunOpts) []string {
	args := []string{"run"}
	if opts.Limit > 0 {
		args = append(args, "-n", strconv.Itoa(opts.Limit))
	}
	if opts.Sample > 0 {
		args = append(args, "-sample", strconv.Itoa(opts.Sample))
	}
	if len(opts.Tags) > 0 {
		args = append(args, "-tag", strings.Join(opts.Tags, ","))
	}
	if len(opts.Variants) > 0 {
		args = append(args, "-v", strings.Join(opts.Variants, ","))
	}
	if len(opts.Cases) > 0 {
		args = append(args, "-cases", strings.Join(opts.Cases, ","))
	}
	if opts.Failures {
		args = append(args, "-failures")
	}
	if opts.Fresh {
		args = append(args, "-fresh")
	}
	if opts.Retry > 0 {
		args = append(args, "-retry", strconv.FormatInt(opts.Retry, 10))
	}
	return append(args, path)
}

func launchRun(path string, e *Experiment, opts RunOpts) (int64, error) {
	exe, err := os.Executable()
	if err != nil {
		return 0, err
	}
	if path, err = filepath.Abs(path); err != nil {
		return 0, err
	}
	st, err := openStore(e.DB)
	if err != nil {
		return 0, err
	}
	defer st.db.Close()
	newest := func() (id int64) {
		if opts.Retry > 0 {
			st.db.QueryRow(`SELECT coalesce(max(id), 0) FROM runs WHERE id=? AND experiment=? AND status='running'`, opts.Retry, e.Key).Scan(&id)
			return id
		}
		st.db.QueryRow(`SELECT coalesce(max(id), 0) FROM runs WHERE experiment=?`, e.Key).Scan(&id)
		return id
	}
	before := newest()
	if opts.Retry > 0 && before > 0 {
		return 0, fmt.Errorf("run #%d is already running", opts.Retry)
	}
	logf, err := os.CreateTemp("", "evalbench-run-*.log")
	if err != nil {
		return 0, err
	}
	defer os.Remove(logf.Name())
	cmd, err := startDetached(exe, runArgs(path, opts), logf)
	logf.Close()
	if err != nil {
		return 0, err
	}
	exited := make(chan struct{})
	go func() {
		cmd.Wait()
		close(exited)
	}()
	deadline := time.After(15 * time.Second)
	for {
		if id := newest(); id > before {
			return id, nil
		}
		select {
		case <-exited:
			if id := newest(); id > before {
				return id, nil
			}
			b, _ := os.ReadFile(logf.Name())
			return 0, errors.New(lastError(string(b)))
		case <-deadline:
			return 0, nil
		case <-time.After(50 * time.Millisecond):
		}
	}
}

func lastError(log string) string {
	lines := strings.Split(strings.TrimSpace(log), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if msg, ok := strings.CutPrefix(lines[i], "error: "); ok {
			return msg
		}
	}
	if s := strings.TrimSpace(lines[len(lines)-1]); s != "" {
		return s
	}
	return "run exited before it started"
}
