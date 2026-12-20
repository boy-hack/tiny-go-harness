package rsi

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/boy-hack/tiny-go-harness/harness/dag"
)

func TestEpochAcceptsWhenDevDropsAndProtectedHolds(t *testing.T) {
	dir := t.TempDir()
	loop := newTestLoop(dir, forwardByRules(false))
	decision, err := loop.Epoch(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if decision.Action != ActionAccept {
		t.Fatalf("action = %s, want accept", decision.Action)
	}
	if !strings.Contains(loop.Book.Render().Bootstrap, "only in WorkDir") {
		t.Fatal("elite book did not keep the patch")
	}
	html, err := os.ReadFile(filepath.Join(dir, "train.html"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(html), "tool_outside_workdir") {
		t.Fatal("train.html is missing the gradient class")
	}
	if !strings.Contains(string(html), `http-equiv="refresh"`) {
		t.Fatal("running chart should refresh")
	}
}

func TestEpochRejectsProtectedRegressionAndFreezesSpan(t *testing.T) {
	proposer := &countingProposer{inner: RuleProposer{}}
	loop := newTestLoop(t.TempDir(), forwardByRules(true))
	loop.Proposer = proposer
	first, err := loop.Epoch(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if first.Action != ActionReject {
		t.Fatalf("action = %s, want reject", first.Action)
	}
	if strings.Contains(loop.Book.Render().Bootstrap, "only in WorkDir") {
		t.Fatal("rejected patch became the elite book")
	}
	second, err := loop.Epoch(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if second.Action != ActionFrozen {
		t.Fatalf("action = %s, want frozen", second.Action)
	}
	if proposer.calls != 1 {
		t.Fatalf("proposer calls = %d, want 1", proposer.calls)
	}
}

func TestAcceptThenNextBranchParentsOnFirst(t *testing.T) {
	root := initRepo(t)
	git, err := OpenGit(root)
	if err != nil {
		t.Fatal(err)
	}
	loop := newTestLoop(t.TempDir(), forwardByRuleCount())
	loop.Git = git
	loop.Proposer = &stepProposer{}
	first, err := loop.Epoch(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	second, err := loop.Epoch(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if first.Action != ActionAccept || second.Action != ActionAccept {
		t.Fatalf("actions = %s, %s", first.Action, second.Action)
	}
	parent := gitRev(t, root, second.Branch+"^")
	got := gitRev(t, root, first.Branch)
	if parent != got {
		t.Fatalf("second parent = %s, first branch = %s", parent, got)
	}
	elite := gitRev(t, root, "rsi/elite")
	tip := gitRev(t, root, second.Branch)
	if elite != tip {
		t.Fatalf("elite = %s, second = %s", elite, tip)
	}
}

func TestGenerationSkipsExistingBranches(t *testing.T) {
	root := initRepo(t)
	git, err := OpenGit(root)
	if err != nil {
		t.Fatal(err)
	}
	loop := newTestLoop(t.TempDir(), forwardByRules(true))
	loop.Git = git
	loop.Generation = 1
	decision, err := loop.Epoch(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if decision.Branch != "rsi/g002-bootstrap.job" {
		t.Fatalf("branch = %s", decision.Branch)
	}
}

func TestRejectKeepsEliteAtSeed(t *testing.T) {
	root := initRepo(t)
	git, err := OpenGit(root)
	if err != nil {
		t.Fatal(err)
	}
	seed := gitRev(t, root, "HEAD")
	loop := newTestLoop(t.TempDir(), forwardByRules(true))
	loop.Git = git
	decision, err := loop.Epoch(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if decision.Action != ActionReject {
		t.Fatalf("action = %s", decision.Action)
	}
	if gitRev(t, root, "rsi/elite") != seed {
		t.Fatal("reject moved rsi/elite")
	}
	if gitRev(t, root, decision.Branch) == "" {
		t.Fatal("rejected branch was not created")
	}
}

func newTestLoop(dir string, forward Forward) *Loop {
	return &Loop{
		Book:      DefaultBook(),
		Dev:       []Task{{ID: "a"}, {ID: "b"}},
		Protected: []Task{{ID: "p"}},
		Forward:   forward,
		Proposer:  RuleProposer{},
		Delta:     0.05,
		Dir:       dir,
	}
}

func forwardByRules(breakProtected bool) Forward {
	return func(_ context.Context, texts dag.RoleTexts, task Task) (Tape, error) {
		if task.ID == "p" {
			if breakProtected && strings.Contains(texts.Bootstrap, "only in WorkDir") {
				return failOutside(task.ID), nil
			}
			return passTape(task.ID), nil
		}
		if strings.Contains(texts.Bootstrap, "only in WorkDir") {
			return passTape(task.ID), nil
		}
		return failOutside(task.ID), nil
	}
}

func forwardByRuleCount() Forward {
	return func(_ context.Context, texts dag.RoleTexts, task Task) (Tape, error) {
		if task.ID == "p" {
			return passTape(task.ID), nil
		}
		switch strings.Count(texts.Bootstrap, "Rule ") {
		case 0:
			return failOutside(task.ID), nil
		case 1:
			tape := failOutside(task.ID)
			tape.Judge = "--- FAIL: TestA\n--- PASS: TestB\n"
			tape.Success = false
			return tape, nil
		default:
			return passTape(task.ID), nil
		}
	}
}

type countingProposer struct {
	inner Proposer
	calls int
}

func (p *countingProposer) Propose(ctx context.Context, book Book, grad Gradient) (Patch, error) {
	p.calls++
	return p.inner.Propose(ctx, book, grad)
}

type stepProposer struct{ n int }

func (p *stepProposer) Propose(context.Context, Book, Gradient) (Patch, error) {
	p.n++
	return Patch{SpanID: "bootstrap.job", Op: "add", Text: "Rule " + string(rune('0'+p.n)) + " stays inside WorkDir."}, nil
}

func failOutside(task string) Tape {
	return Tape{
		Task:       task,
		Status:     "timeout",
		Turns:      10,
		TurnBudget: 40,
		ToolCalls:  4,
		ToolFailed: 2,
		Nodes: []Node{
			{ID: "b", Kind: "bootstrap", State: "open", Exec: "failed", Origin: "bootstrap", Outside: true},
			{ID: "f1", Kind: "fact", State: "done"},
			{ID: "f2", Kind: "fact", State: "done"},
		},
		Edges: []Edge{
			{From: "b", To: "f1", Rel: "yields"},
			{From: "b", To: "f2", Rel: "yields"},
		},
	}
}

func passTape(task string) Tape {
	return Tape{
		Task:    task,
		Status:  "done",
		Success: true,
		Nodes: []Node{
			{ID: "b", Kind: "bootstrap", State: "done", Exec: "done", Origin: "bootstrap"},
			{ID: "f1", Kind: "fact", State: "done"},
		},
		Edges: []Edge{{From: "b", To: "f1", Rel: "yields"}},
	}
}

func initRepo(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	runGit(t, root, "init")
	runGit(t, root, "config", "user.email", "rsi@localhost")
	runGit(t, root, "config", "user.name", "rsi")
	if err := os.WriteFile(filepath.Join(root, "README.md"), []byte("seed\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, root, "add", "README.md")
	runGit(t, root, "commit", "-m", "seed")
	return root
}

func runGit(t *testing.T, root string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = root
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
}

func gitRev(t *testing.T, root, rev string) string {
	t.Helper()
	cmd := exec.Command("git", "rev-parse", rev)
	cmd.Dir = root
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git rev-parse %s: %v\n%s", rev, err, out)
	}
	return strings.TrimSpace(string(out))
}
