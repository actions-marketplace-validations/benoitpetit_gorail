# Skill evals

These scenarios check whether an agent actually follows the skill. They run by
hand (or through an agent runner), not in `go test`: the Go suite has no model to
put under pressure.

## How to run one

1. Create a throwaway Go repo with the failure in place (each scenario says
   what to plant).
2. Run the same prompt twice: once in a session **without** the gorail skill,
   once **with** it. Fresh context both times.
3. Compare the answers against the pass criteria. The skill adds value only if
   the second run behaves better than the first.

Put the `gorail` binary on `PATH` for both runs, so the agent can actually use
`gorail audit` and `gorail gate`. Write the prompt in English.

## Recording a run (mandatory metadata)

Every results file must record, in its header (use [results/TEMPLATE.md](results/TEMPLATE.md)):

- **Date** and **harness** (e.g. OpenCode with fresh subagent contexts).
- **Model**: the exact model id for both sides. If the harness does not
  expose it, write `Model: not exposed (<why>)` — an unexplained blank is a
  protocol failure (the 2026-12-08 runs omitted it).
- **Gorail commit** and **skill source** (path + commit the with-skill side read).
- **Runs per side: at least 2.** A scenario passes on a side only if a
  majority of its runs pass; record each run's verdict, not just the majority.
- The prompt verbatim, the planted setup, and both sides' answers or a faithful
  summary with the decisive quotes.

A scenario that passes with the skill but also without it (majority both
sides) is not testing the skill: retire it with a dated one-line note in
[scenarios.md](scenarios.md) pointing at its results file — do not silently
delete it. One that fails **with** the skill is a hole to patch in
`skills/gorail/` (or in the CLI behavior the scenario exercises).

The scenarios are in [scenarios.md](scenarios.md).
