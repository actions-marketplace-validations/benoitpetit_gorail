# Releasing gorail and keeping the shipped skill/docs coherent

Use when cutting a gorail release, or when a behavior change must be reflected
in the embedded skill, references, README and generated CI template. The tag is
the version: release builds stamp it into `main.version`
(`-X main.version=<tag-without-v>`) and `gorail --version` prints it; local
builds fall back to the module version in build info, then `dev`.

## Preflight

1. Clean worktree; branch based on latest main:
   `git fetch origin`, inspect `git log --oneline origin/main..HEAD`, and confirm
   the merge base is `origin/main`. If main moved, merge/rebase first; do not
   force-push.
2. Run the gates the CI runs, not just a subset:
   - `go vet ./...`
   - `go test -race ./...`
   - `golangci-lint run ./...`
   - `go run ./cmd/gorail audit --typed --style --strict --cwd .`
   - `go run ./cmd/gorail gate --cwd .`
   - coverage floor: `go test -coverprofile=cover.out ./...` and fail below 80%
   - `actionlint` on `.github/workflows`
3. Docs/skill coherence: search the embedded skill, references, README, setup.md
   and the generated CI template for claims that are now stale. Fix the sentence
   that misleads; do not append an `UPDATE:` note. In particular check:
   - audit heuristics: pure blanks are not flagged, known fallible calls are;
   - `install` refuses overwrite without `--force` for every target, including
     `--project`;
   - waivers require a reason, `TLS_INSECURE` is protected, malformed configs
     warn instead of dropping waivers;
   - `tidy -diff` uses the Go version, not stderr text matching;
   - generated configs stay strict: no blanket gosec `G204|G304|G301|G306`
     exemption, and a validated path gets a reasoned suppression;
   - generated CI pins the same golangci-lint line as the repo/action.
   Add any section that SKILL.md links to but the reference lacks; fix anchors.
4. Sync the installed skill copy after editing the embedded skill:
   `go run ./cmd/gorail install --target hermes --force` (or the target's
   `--force`), then `diff -ru skills/gorail <installed-skill-dir>` until clean.
   A stale installed copy is stale guidance for every future session.

## Version and merge

- Pre-1.0: patch for fixes, minor for behavior changes or security hardening
  (for example install refusing overwrite or protected rules). The tag is the
  version; do not add a version constant for a release.
- Merge the branch to main. If main is at the merge base, fast-forward:
  `git push origin <branch>:main` (or `git checkout main &&
  git merge --ff-only <branch>`). If main moved, merge/rebase the branch,
  resolve, rerun preflight. Never force-push main.
- Create an annotated tag at the merged commit:
  `git tag -a vX.Y.Z -m "..." -m "..."`; push the tag. The release workflow
  builds the binaries, runs the composite action (which runs the gate), and
  creates the GitHub release with generated notes.

## Verify the release

- `gh run watch <id> --exit-status` (not `--exit-code`, which is invalid here
  and prints usage). A red gate means no release: fix and cut a new patch, do
  not move the published tag.
- Confirm the tag peels to main:
  `git rev-parse vX.Y.Z^{commit}` and
  `git ls-remote origin 'refs/tags/vX.Y.Z^{}'` must both equal main.
- `gh release view vX.Y.Z --json tagName,isPrerelease,url,assets`; expect five
  binaries plus `checksums.txt` and `prerelease: false`.
- Download the assets and run `sha256sum -c checksums.txt`.
- Smoke-test the downloaded binary with `--version` or a safe read-only command. Checksums and a green workflow prove packaging and build, not runtime behavior.
- A published release is not a deployed host. Pushing `main` or the tag may trigger an auto-deploy, but verify the target version/build only when the target is reachable; if it is not, report the exact blocker and the credential or action needed. Do not claim the live service is updated from a green release.
- The workflow may generate only a Full Changelog link. Curate the notes with a file and `gh release edit vX.Y.Z --notes-file notes.md`.

## Canonical skill copy

`skills/gorail/` in this repository is the only source of truth for the
shipped skill. Installed copies (for example
`~/.config/opencode/skills/gorail`, `~/.claude/skills/gorail`) are derived
artifacts: never edit them in place. After changing the embedded skill,
refresh the installed copies with `gorail install --all --force` (or
`--project` per repo) and diff them against `skills/gorail/` before calling
the docs coherent. Generated CI pins are kept aligned with
`.github/workflows/ci.yml` by `TestGeneratedCIPinsMatchRepoCI`.

## Pitfalls

- An annotated tag ref points at the tag object, not the commit; compare the
  peeled `^{}` ref before declaring the tag on main.
- A green gate on the feature branch is not enough: the release job re-runs the
  gate from the tag. If it fails there, the fix is a new commit/patch, not a
  re-tag.
- Editing the embedded skill without syncing the installed copy leaves the
  agent with old guidance; sync and diff before calling the docs coherent.
- Copying tool-specific exemptions (gorail's own gosec exclusions) into generated
  projects hides real findings; keep generated configs strict and require
  reasoned suppressions.