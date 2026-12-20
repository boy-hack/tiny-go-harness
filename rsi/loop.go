package rsi

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"

	"github.com/boy-hack/tiny-go-harness/harness/dag"
)

const (
	ActionAccept = "accept"
	ActionReject = "reject"
	ActionFrozen = "frozen"
	ActionStop   = "stop"
	ActionNone   = "none"
)

// Forward runs one task under a candidate set of role texts and returns its tape.
type Forward func(ctx context.Context, texts dag.RoleTexts, task Task) (Tape, error)

// Loop is one outer-loop optimizer. It scores development tasks, attributes a
// gradient, patches one span, and keeps the patch when the replay loss drops.
type Loop struct {
	Book       Book
	Dev        []Task
	Protected  []Task
	Forward    Forward
	Proposer   Proposer
	Delta      float64
	Eps        float64
	MinSupport int
	Git        *Git
	Dir        string
	// Generation is how many rsi/gNNN branches already exist. The next branch
	// uses the following number.
	Generation int

	series    *Series
	frozen    map[string]int
	eliteDev  float64
	hasElite  bool
	gen       int
	genSeeded bool
	step      int
}

// Decision is the outcome of one generation.
type Decision struct {
	Action   string
	Loss     float64
	Branch   string
	Gradient Gradient
}

// Epoch runs one generation. The training chart refreshes while the loop is open.
func (l *Loop) Epoch(ctx context.Context) (d Decision, err error) {
	if err = l.ensure(); err != nil {
		return Decision{}, err
	}
	if len(l.Dev) == 0 || l.Forward == nil {
		return l.finish(Decision{Action: ActionStop}, 0, Gradient{})
	}
	texts := l.Book.Render()
	tapes := make([]Tape, 0, len(l.Dev))
	sum := 0.0
	for _, task := range l.Dev {
		if ctx.Err() != nil {
			return Decision{}, ctx.Err()
		}
		tape, runErr := l.Forward(ctx, texts, task)
		if runErr != nil {
			return Decision{}, runErr
		}
		if tape.Task == "" {
			tape.Task = task.ID
		}
		tapes = append(tapes, tape)
		sum += Loss(tape).Total
		l.step++
		mean := sum / float64(len(tapes))
		if err = l.point(Point{Step: l.step, Kind: "task", Task: tape.Task, Dev: mean, Elite: l.eliteDev, HasElite: l.hasElite}); err != nil {
			return Decision{}, err
		}
	}
	devMean := sum / float64(len(tapes))
	if !l.hasElite {
		l.eliteDev = devMean
		l.hasElite = true
	}

	var credits []Gradient
	for _, tape := range tapes {
		if grad, ok := Credit(tape); ok {
			credits = append(credits, grad)
		}
	}
	support := l.MinSupport
	if support == 0 {
		support = 2
	}
	grad, ok := Aggregate(credits, support)
	if !ok || grad.Magnitude < l.Delta {
		return l.finish(Decision{Action: ActionStop, Loss: devMean}, devMean, Gradient{})
	}
	if l.frozen[grad.SpanID] > 0 {
		l.frozen[grad.SpanID]--
		return l.finish(Decision{Action: ActionFrozen, Loss: devMean, Gradient: grad}, devMean, grad)
	}
	l.step++
	if err = l.point(Point{
		Step: l.step, Kind: "grad", Dev: devMean, Elite: l.eliteDev, HasElite: true,
		Grad: grad.Magnitude, Span: grad.SpanID, Class: grad.Class, Residual: grad.Residual,
	}); err != nil {
		return Decision{}, err
	}

	proposer := l.Proposer
	if proposer == nil {
		proposer = RuleProposer{}
	}
	patch, proposeErr := proposer.Propose(ctx, l.Book, grad)
	if errors.Is(proposeErr, ErrNoUpdate) {
		return l.finish(Decision{Action: ActionNone, Loss: devMean, Gradient: grad}, devMean, grad)
	}
	if proposeErr != nil {
		return Decision{}, proposeErr
	}
	if patch.SpanID == "" {
		patch.SpanID = grad.SpanID
	}
	child, applyErr := l.Book.Apply(patch)
	if errors.Is(applyErr, ErrNoUpdate) {
		return l.finish(Decision{Action: ActionNone, Loss: devMean, Gradient: grad}, devMean, grad)
	}
	if applyErr != nil {
		l.freeze(grad.SpanID)
		return l.finish(Decision{Action: ActionReject, Loss: devMean, Gradient: grad}, devMean, grad)
	}

	ids := supportIDs(tapes, grad)
	parentSupport := meanStored(tapes, ids)
	parentProtected, err := l.meanForward(ctx, texts, l.Protected)
	if err != nil {
		return Decision{}, err
	}

	l.gen++
	branch := fmt.Sprintf("rsi/g%03d-%s", l.gen, sanitize(grad.SpanID))
	worktree := ""
	if l.Git != nil {
		worktree, err = l.Git.NewGeneration(ctx, branch)
		if err != nil {
			return Decision{}, err
		}
		defer func() {
			if rmErr := l.Git.RemoveWorktree(context.Background(), worktree); rmErr != nil && err == nil {
				err = rmErr
			}
		}()
		if err = child.Write(filepath.Join(worktree, "rsi", "book.yaml")); err != nil {
			return Decision{}, err
		}
	}

	childTexts := child.Render()
	childSupport, err := l.meanIDs(ctx, childTexts, ids)
	if err != nil {
		return Decision{}, err
	}
	childProtected, err := l.meanForward(ctx, childTexts, l.Protected)
	if err != nil {
		return Decision{}, err
	}

	action := ActionReject
	loss := parentSupport
	if childSupport+l.Delta <= parentSupport && childProtected <= parentProtected+l.Eps {
		action = ActionAccept
		l.Book = child
		l.eliteDev = childSupport
		loss = childSupport
	} else {
		l.freeze(grad.SpanID)
	}
	d = Decision{Action: action, Loss: loss, Gradient: grad}
	if l.Git != nil {
		d.Branch = branch
		message := fmt.Sprintf("rsi: %s %s\n\nclass: %s\nspan: %s\nsupport: %.4f -> %.4f\nprotected: %.4f -> %.4f\n",
			action, branch, grad.Class, grad.SpanID, parentSupport, childSupport, parentProtected, childProtected)
		if err = l.Git.CommitBook(ctx, worktree, child, message); err != nil {
			return Decision{}, err
		}
		if action == ActionAccept {
			if err = l.Git.AdvanceElite(ctx, branch); err != nil {
				return Decision{}, err
			}
		}
	}
	if err = l.point(Point{
		Step: l.step, Kind: "decision", Dev: devMean, Elite: l.eliteDev, HasElite: true,
		Protected: childProtected, Grad: grad.Magnitude, Span: grad.SpanID, Class: grad.Class,
		Action: action, Branch: d.Branch, Residual: grad.Residual,
	}); err != nil {
		return Decision{}, err
	}
	return d, nil
}

// Run repeats Epoch until the loop stops, a proposer declines, or epochs is reached.
// It then writes the final chart without a refresh.
func (l *Loop) Run(ctx context.Context, epochs int) ([]Decision, error) {
	var out []Decision
	for i := 0; i < epochs; i++ {
		decision, err := l.Epoch(ctx)
		if err != nil {
			l.Finish()
			return out, err
		}
		out = append(out, decision)
		if decision.Action == ActionStop || decision.Action == ActionNone {
			break
		}
	}
	l.Finish()
	return out, nil
}

// Finish rewrites train.html as a settled snapshot.
func (l *Loop) Finish() {
	if l.series != nil {
		_ = l.series.Render(false)
	}
}

func (l *Loop) finish(d Decision, dev float64, grad Gradient) (Decision, error) {
	point := Point{
		Step: l.step, Kind: "decision", Dev: dev, Elite: l.eliteDev, HasElite: l.hasElite,
		Action: d.Action, Span: grad.SpanID, Class: grad.Class, Grad: grad.Magnitude, Residual: grad.Residual,
	}
	if err := l.point(point); err != nil {
		return Decision{}, err
	}
	return d, nil
}

func (l *Loop) ensure() error {
	if l.frozen == nil {
		l.frozen = map[string]int{}
	}
	if !l.genSeeded {
		l.gen = l.Generation
		l.genSeeded = true
	}
	if l.Dir == "" || l.series != nil {
		return nil
	}
	series, err := OpenSeries(l.Dir)
	if err != nil {
		return err
	}
	l.series = series
	return nil
}

func (l *Loop) point(point Point) error {
	if l.series == nil {
		return nil
	}
	return l.series.Append(point, true)
}

func (l *Loop) freeze(span string) {
	if l.frozen == nil {
		l.frozen = map[string]int{}
	}
	l.frozen[span] = 1
}

func (l *Loop) meanForward(ctx context.Context, texts dag.RoleTexts, tasks []Task) (float64, error) {
	if len(tasks) == 0 {
		return 0, nil
	}
	sum := 0.0
	for _, task := range tasks {
		tape, err := l.Forward(ctx, texts, task)
		if err != nil {
			return 0, err
		}
		sum += Loss(tape).Total
	}
	return sum / float64(len(tasks)), nil
}

func (l *Loop) meanIDs(ctx context.Context, texts dag.RoleTexts, ids []string) (float64, error) {
	if len(ids) == 0 {
		return 0, nil
	}
	sum := 0.0
	for _, id := range ids {
		tape, err := l.Forward(ctx, texts, Task{ID: id})
		if err != nil {
			return 0, err
		}
		sum += Loss(tape).Total
	}
	return sum / float64(len(ids)), nil
}

func supportIDs(tapes []Tape, grad Gradient) []string {
	var ids []string
	for _, tape := range tapes {
		item, ok := Credit(tape)
		if ok && item.SpanID == grad.SpanID && item.Class == grad.Class && item.Residual == grad.Residual {
			ids = append(ids, tape.Task)
		}
	}
	return ids
}

func meanStored(tapes []Tape, ids []string) float64 {
	if len(ids) == 0 {
		return 0
	}
	want := map[string]bool{}
	for _, id := range ids {
		want[id] = true
	}
	sum := 0.0
	count := 0
	for _, tape := range tapes {
		if !want[tape.Task] {
			continue
		}
		sum += Loss(tape).Total
		count++
	}
	if count == 0 {
		return 0
	}
	return sum / float64(count)
}

func sanitize(span string) string {
	out := make([]rune, 0, len(span))
	for _, r := range span {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '.', r == '-', r == '_':
			out = append(out, r)
		default:
			out = append(out, '-')
		}
	}
	if len(out) == 0 {
		return "span"
	}
	return string(out)
}
