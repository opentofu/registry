package git

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"strings"
)

type Runner struct {
	dir string
	ctx context.Context
}

func NewRunner(ctx context.Context, rootDir string) Runner {
	return Runner{ctx: ctx, dir: rootDir}
}

func (g Runner) run(ctx context.Context, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	if g.dir != "" {
		cmd.Dir = g.dir
	}

	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = strings.TrimSpace(stdout.String())
		}
		return "", fmt.Errorf("git %s failed: %w (%s)", strings.Join(args, " "), err, msg)
	}

	return strings.TrimSpace(stdout.String()), nil
}

func (g Runner) CheckoutNewBranch(branch string) error {
	if branch == "" {
		return fmt.Errorf("branch name is required")
	}
	_, err := g.run(g.ctx, "checkout", "-b", branch)
	return err
}

func (g Runner) Add(pathSpecs ...string) error {
	if len(pathSpecs) == 0 {
		pathSpecs = []string{"."}
	}
	args := append([]string{"add"}, pathSpecs...)
	_, err := g.run(g.ctx, args...)
	return err
}

func (g Runner) Setup(username, useremail string) error {
	if useremail == "" || username == "" {
		return fmt.Errorf("username and useremail are required")

	}
	if _, err := g.run(g.ctx, "config", "--global", "user.email", useremail); err != nil {
		return err
	}
	if _, err := g.run(g.ctx, "config", "--global", "user.name", username); err != nil {
		return err
	}
	return nil
}

func (g Runner) Commit(message string, signOff bool) error {
	if message == "" {
		return fmt.Errorf("commit message is required")
	}
	args := []string{"commit"}
	if signOff {
		args = append(args, "-s")
	}
	args = append(args, "-m", message)
	_, err := g.run(g.ctx, args...)
	return err
}

func (g Runner) Push(remote, branch string, setUpstream bool) error {
	if remote == "" {
		remote = "origin"
	}
	if branch == "" {
		return fmt.Errorf("branch is required")
	}
	args := []string{"push"}
	if setUpstream {
		args = append(args, "-u")
	}
	args = append(args, remote, branch)
	_, err := g.run(g.ctx, args...)
	return err
}
