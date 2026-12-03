# AGENTS.md

Rules for anyone (person or coding agent) changing this repository. Everything
here is public: the tree, commit messages, branch names, pull requests and
review comments.

## Nothing private goes in

- No real IP addresses, host or machine names, user names, home or volume paths,
  email addresses, keys, tokens, account or team ids, or internal plans and
  process notes. Test data uses the documentation ranges (`192.0.2.0/24`,
  `198.51.100.0/24`, `203.0.113.0/24`), reserved domains (`example.invalid`,
  `*.test`) and placeholder names (`me`, `alice`, `/Users/me`, `C:\Users\you`).
- Commit as the GitHub noreply address.
- Run the scrub gate before every push, on the tree and on your commits:

  ```sh
  python3 tool/scrub_public.py
  python3 tool/scrub_public.py --commits origin/main..HEAD
  ```

  CI runs the same gate with the general rules. Maintainers also keep a private
  denylist of names that only they know; it never enters this repository. Point
  the gate at it with `--deny FILE` or `SHINPHONY_SCRUB_DENY=FILE`. A clean scrub
  is necessary, not sufficient: read what you add.

## Clean room

- No code from GPL, AGPL or otherwise incompatible projects, and no code ported
  or paraphrased from them. This repository is Apache-2.0.
- Platform work follows the vendors' public documentation. Name the document in
  the change when the behavior is not obvious.
- New dependencies need a compatible license and a reason in the pull request.

## How to change code

- Red test first: commit a failing test that shows the bug or the missing
  behavior, then the change that makes it pass.
- Small units: one behavior per commit, one deliverable per pull request.
- Before asking for review: a clean tree (`git status --porcelain` is empty),
  `go vet ./...`, the tests that cover the change, and the scrub gate all pass on
  the pull request head.
- Tests use temporary state directories. They never read or write a real Hook
  state directory, credentials, agent configuration or the user's home.
- Tests never reach external services or real signing; scripts that can must
  need an explicit flag (such as `--release`) and refuse when `SHINPHONY_TEST` is set.
- The Go version is pinned exactly in `go.mod`. Release builds are reproducible
  (`tool/bundle.sh`, `docs/verify.md`); do not add build steps that embed paths,
  times or version-control data.

## Tests

```sh
go vet ./...
go test -short -race ./...                       # what CI runs (slow corpora skipped)
python3 tool/test_scrub_public.py
```

The replay and lab tests run events through the real relay code and need Node
22.5 or newer; they skip without it. On a volume that ignores file ownership,
run the tests with a temporary directory on a normal disk: the Hook refuses
state in directories it cannot prove are private.

## Releases

Releases are built from a tag in this repository, signed and published by the
maintainers' release pipeline. Nothing in this repository signs, uploads or
holds signing keys; `cmd/release` takes keys from a directory the operator
provides.
