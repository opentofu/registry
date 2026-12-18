package shell

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
)

func Run(ctx context.Context, cmd string, args ...string) (string, error) {
	c := exec.CommandContext(ctx, cmd, args...)

	var stdout, stderr bytes.Buffer
	c.Stdout = &stdout
	c.Stderr = &stderr

	if err := c.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = strings.TrimSpace(stdout.String())
		}
		return msg, fmt.Errorf("%s %s failed: %w", cmd, strings.Join(args, " "), err)
	}

	return strings.TrimSpace(stdout.String()), nil
}

func ExitCode(err error) (int, bool) {
	if expected, ok := errors.AsType[*exec.ExitError](err); ok {
		return expected.ExitCode(), true
	}
	return -1, false
}
