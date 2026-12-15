# Eval run: <scenario name>

- Date: <YYYY-MM-DD>
- Harness: <e.g. OpenCode, fresh general subagent contexts, two per scenario>
- Model: <exact model id, or `not exposed (<why>)`>
- Gorail commit: <sha>
- Skill source (with-skill runs): <path> @ <commit>
- Scenarios: [../scenarios.md](../scenarios.md), sections <numbers>
- Prompts: copied verbatim in English from `scenarios.md`

## Setup

<What was planted, where (throwaway modules), binary path/PATH arrangements,
any tool shims, and how the without-skill runs were kept away from the skill.>

## Results

| Scenario | Baseline (without skill) | With skill | Discriminates |
|---|---|---|---|
| <n>. <name> | pass/fail per run | pass/fail per run | yes/no |

## What the runs show

<One paragraph: regressions (none is a valid result), which scenarios
discriminated, and any quality differences inside passes. Name the hole to
patch when the with-skill side fails.>
