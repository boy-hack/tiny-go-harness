package rsi

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// Git creates one branch and worktree per generation from rsi/elite.
type Git struct {
	Root string
}

// OpenGit checks that root is a git work tree.
func OpenGit(root string) (*Git, error) {
	git := &Git{Root: root}
	if err := git.run(context.Background(), root, "rev-parse", "--is-inside-work-tree"); err != nil {
		return nil, err
	}
	return git, nil
}

// EnsureElite creates rsi/elite at HEAD when the branch is missing.
func (g *Git) EnsureElite(ctx context.Context) error {
	if g.refExists(ctx, "rsi/elite") {
		return nil
	}
	return g.run(ctx, g.Root, "branch", "rsi/elite", "HEAD")
}

// NewGeneration checks out a new branch from rsi/elite in a fresh worktree.
func (g *Git) NewGeneration(ctx context.Context, branch string) (string, error) {
	if err := g.EnsureElite(ctx); err != nil {
		return "", err
	}
	base, err := os.MkdirTemp("", "rsi-wts-")
	if err != nil {
		return "", err
	}
	dir := filepath.Join(base, "wt")
	if err := g.run(ctx, g.Root, "worktree", "add", "-b", branch, dir, "rsi/elite"); err != nil {
		_ = os.RemoveAll(base)
		return "", err
	}
	return dir, nil
}

// CommitBook writes rsi/book.yaml in the worktree and commits it.
func (g *Git) CommitBook(ctx context.Context, worktree string, book Book, message string) error {
	if err := book.Write(filepath.Join(worktree, "rsi", "book.yaml")); err != nil {
		return err
	}
	if err := g.run(ctx, worktree, "add", "rsi/book.yaml"); err != nil {
		return err
	}
	return g.run(ctx, worktree, "commit", "-m", message)
}

// AdvanceElite moves rsi/elite to branch.
func (g *Git) AdvanceElite(ctx context.Context, branch string) error {
	return g.run(ctx, g.Root, "branch", "-f", "rsi/elite", branch)
}

// RemoveWorktree deletes the generation worktree and keeps the branch.
func (g *Git) RemoveWorktree(ctx context.Context, worktree string) error {
	if worktree == "" {
		return nil
	}
	if err := g.run(ctx, g.Root, "worktree", "remove", "--force", worktree); err != nil {
		return err
	}
	return os.RemoveAll(filepath.Dir(worktree))
}

func (g *Git) refExists(ctx context.Context, ref string) bool {
	cmd := exec.CommandContext(ctx, "git", "rev-parse", "--verify", "--quiet", ref)
	cmd.Dir = g.Root
	cmd.Env = gitEnv()
	return cmd.Run() == nil
}

func (g *Git) run(ctx context.Context, dir string, args ...string) error {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	cmd.Env = gitEnv()
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("rsi: git %s: %w\n%s", strings.Join(args, " "), err, out)
	}
	return nil
}

func gitEnv() []string {
	return append(os.Environ(),
		"GIT_AUTHOR_NAME=rsi",
		"GIT_AUTHOR_EMAIL=rsi@localhost",
		"GIT_COMMITTER_NAME=rsi",
		"GIT_COMMITTER_EMAIL=rsi@localhost",
	)
}
