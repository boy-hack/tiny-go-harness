package rsi

import "strings"

// Gradient is the language gradient for one span. Magnitude is the step weight.
// Residual is the shared direction; contradictory residuals cancel a batch.
type Gradient struct {
	Param     string
	SpanID    string
	Magnitude float64
	Class     string
	Residual  string
	Evidence  []string
}

// Credit attributes one tape to the executable node where a different action was available.
// Correct fact nodes stay at zero and do not receive the gradient.
func Credit(t Tape) (Gradient, bool) {
	score := Loss(t)
	best := NodeScore{}
	found := false
	for i, node := range t.Nodes {
		item := score.Nodes[i]
		if !executable(node.Kind) || item.Score <= 0 || item.Class == "" {
			continue
		}
		if !found || item.Score > best.Score {
			best = item
			found = true
		}
	}
	if !found && t.MaxEmpty > 0 && t.EmptyDecide >= t.MaxEmpty {
		return gradient("decide.job", "empty_decide", 1, t.Task), true
	}
	if !found && t.ProveOutsideReview {
		return gradient("review", "prove_outside_review", 1, t.Task), true
	}
	if !found {
		return Gradient{}, false
	}
	origin := ""
	for _, node := range t.Nodes {
		if node.ID == best.ID {
			origin = node.Origin
			break
		}
	}
	return gradient(spanFor(origin, best.Class), best.Class, best.Score, t.Task), true
}

// Aggregate keeps a gradient only when at least minSupport tapes name the same
// span, class, and residual. The magnitude is their mean.
func Aggregate(grads []Gradient, minSupport int) (Gradient, bool) {
	if minSupport <= 0 {
		minSupport = 2
	}
	type bucket struct {
		items []Gradient
	}
	groups := map[string]*bucket{}
	var keys []string
	for _, grad := range grads {
		key := grad.SpanID + "\x00" + grad.Class
		group := groups[key]
		if group == nil {
			group = &bucket{}
			groups[key] = group
			keys = append(keys, key)
		}
		group.items = append(group.items, grad)
	}
	best := Gradient{}
	found := false
	for _, key := range keys {
		items := groups[key].items
		if len(items) < minSupport {
			continue
		}
		text := items[0].Residual
		magnitude := 0.0
		var evidence []string
		agree := true
		for _, item := range items {
			if item.Residual != text {
				agree = false
				break
			}
			magnitude += item.Magnitude
			evidence = append(evidence, item.Evidence...)
		}
		if !agree {
			continue
		}
		candidate := items[0]
		candidate.Magnitude = magnitude / float64(len(items))
		candidate.Evidence = evidence
		if !found || candidate.Magnitude > best.Magnitude {
			best = candidate
			found = true
		}
	}
	return best, found
}

func gradient(span, class string, magnitude float64, task string) Gradient {
	grad := Gradient{
		Param:     paramFor(span),
		SpanID:    span,
		Magnitude: magnitude,
		Class:     class,
		Residual:  residual(class),
	}
	if task != "" {
		grad.Evidence = []string{task}
	}
	return grad
}

func spanFor(origin, class string) string {
	switch class {
	case "done_without_evidence":
		if origin == "execute" {
			return "execute.conclude"
		}
		return "bootstrap.conclude"
	case "prove_outside_review":
		return "review"
	case "empty_decide":
		return "decide.job"
	default:
		switch origin {
		case "execute":
			return "execute.job"
		case "decide":
			return "decide.job"
		default:
			return "bootstrap.job"
		}
	}
}

func paramFor(span string) string {
	role := span
	if i := strings.IndexByte(span, '.'); i >= 0 {
		role = span[:i]
	}
	return "roles." + role
}
