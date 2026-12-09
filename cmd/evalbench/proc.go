package main

import (
	"bufio"
	"context"
	"os"
	"os/exec"
	"strings"
)

func command(args ...string) *exec.Cmd {
	return commandContext(context.Background(), args...)
}

func commandContext(ctx context.Context, args ...string) *exec.Cmd {
	argv, err := platformArgv(append([]string{resolveCmd(args[0])}, args[1:]...))
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	if err != nil {
		cmd.Err = err
	}
	return cmd
}

func shebang(p string) []string {
	f, err := os.Open(p)
	if err != nil {
		return nil
	}
	defer f.Close()
	line, _ := bufio.NewReader(f).ReadString('\n')
	rest, ok := strings.CutPrefix(strings.TrimRight(line, "\r\n"), "#!")
	if !ok {
		return nil
	}
	return strings.Fields(rest)
}
