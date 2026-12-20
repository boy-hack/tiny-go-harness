# RSI

`rsi` is the outer loop for prompt-level self-improvement. A DAG run stays in `harness/dag`. This package scores the tape from that run, attributes one language gradient to a single prompt span, and keeps the patch only when a replay shows a lower loss.

`harness/dag` does not import this package. Pass the rendered prompts in through `dag.Config.RoleTexts`.

## Loop

One generation:

1. Run the development tasks with the current book. Each finished task appends a point to `series.jsonl` and rewrites `train.html`.
2. Compute the loss and walk the tape back to the executable node that could have acted differently. Correct fact nodes stay at zero.
3. Emit a gradient only when at least two tasks agree on the same span, error class, and residual.
4. Apply one patch, at most 240 runes, to that span.
5. Create `rsi/gNNN-<span>` from `rsi/elite` in a new worktree, replay the supporting tasks and the protected tasks, then commit `rsi/book.yaml`.
6. On accept, move `rsi/elite` to that branch. On reject, leave `rsi/elite` in place and freeze the span for the next generation. The rejected branch stays in the repository.

The orchestrator does not check out those branches in the current working tree. Call `Finish` or `Run` when the loop ends so `train.html` stops refreshing.

## Loss

For one tape:

```text
L = Ltask + 0.5 Lstruct + 0.3 Llocal + 0.2 Lcost
```

- `Ltask` is 0 when the judge accepts. Otherwise it is the fraction of `--- FAIL:` lines among `--- PASS:` and `--- FAIL:` lines, or 1 when the judge text has no such lines.
- `Lstruct` is the empty-decide ratio plus 1 when `prove_end` runs outside review.
- `Llocal` is the mean score of bootstrap and intent nodes. A falsifier hit, a failed execution, or a tool that ran outside `WorkDir` scores 1. A node marked done without a `yields` edge scores 0.5. Fact nodes score 0.
- `Lcost` is half the turn ratio plus half the failed-tool ratio.

The accepted generation must lower the support-task loss by at least `Delta` without raising the protected loss by more than `Eps`.

## Prompt book

| Span | Role text |
| --- | --- |
| `bootstrap.job` | Bootstrap system prompt |
| `bootstrap.conclude` | Bootstrap concluding beat |
| `execute.job` | Execute system prompt |
| `execute.conclude` | Execute concluding beat |
| `decide.job` | Decide system prompt |
| `review` | Review beat |
| `decide.converge` | Decide retry after an error |
| `continue.explore` | Prompt after context compaction |

`RuleProposer` only appends a sentence for `tool_outside_workdir`, `prove_outside_review`, `done_without_evidence`, and `empty_decide`. Other classes return no update.

## Training chart

`train.html` is a single file with the samples embedded. While a generation is running it refreshes every two seconds. The dev line is the mean development loss of the current book. The elite line is the accepted support loss and moves only when a generation is accepted. The protected line is drawn at each decision. Gradient bars are colored by accept, reject, or freeze.

## Example

```go
repo, err := rsi.OpenGit(repoRoot)
if err != nil {
    return err
}
loop := &rsi.Loop{
    Book:      rsi.DefaultBook(),
    Dev:       []rsi.Task{{ID: "dev-1"}, {ID: "dev-2"}},
    Protected: []rsi.Task{{ID: "hold-1"}},
    Delta:     0.05,
    Dir:       "rsi-run",
    Git:       repo,
    Forward: func(ctx context.Context, texts dag.RoleTexts, task rsi.Task) (rsi.Tape, error) {
        // Run harness/dag with Config.RoleTexts = texts and return the tape.
        return rsi.Tape{}, nil
    },
}
decisions, err := loop.Run(ctx, 4)
```

`Forward` receives the candidate prompts directly. The committed `rsi/book.yaml` on the generation branch stores the same book.

## Command

`cmd/rsi` runs every case in `eval.DAGSuite` for up to `-epochs` generations. The default is 3. A generation is kept only when the replay loss drops by at least 0.05.

```sh
go run ./cmd/rsi -model group/free -base-url http://127.0.0.1:3425 -epochs 3
```

The chart is written to `benchmark-results/rsi-<timestamp>/train.html`. Branch numbers continue after existing `rsi/gNNN-*` branches.

## Tests

```sh
go test ./rsi ./harness/dag
```

The git tests create a temporary repository. They do not move branches in the project checkout.
