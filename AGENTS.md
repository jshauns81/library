# Agent guide

Read before changing anything:

- [GLOSSARY.md](GLOSSARY.md): the project's language. Use these terms in code, UI text, docs and PRs; avoid the
  listed alternatives.
- [docs/adr/](docs/adr/): decisions that are hard to reverse. Don't "fix" something an ADR explains; propose a new ADR
  that supersedes it instead.
- [docs/design.md](docs/design.md): the current product design and shipping order.
- [docs/architecture.md](docs/architecture.md) and [docs/operations.md](docs/operations.md): how the stack is wired
  and operated.

## Planning with grill-with-docs

Design sessions use the `grill-with-docs` skill (grilling plus domain modelling). Resolve terms into `GLOSSARY.md` as
they settle, and record an ADR only when a decision is hard to reverse, surprising without context and the result of a
real trade-off (see the existing ADRs for the expected size: one paragraph). Update `docs/design.md` when the design
changes.

## Rules for this public repository

- No real hostnames, domains, network addresses, usernames, personal names, host paths or secrets anywhere: code,
  tests, commits, PR text or images. Use `example.org`, `nas.lan`, `seedbox-provider.example.net` and synthetic,
  public-domain test data. Strip image metadata.
- Commit as `library maintainers` with a `users.noreply.github.com` address (check `git config` first).
- Before pushing, run what CI runs: from `hub/`, `gofmt -l .`, `go vet ./...`,
  `go run honnef.co/go/tools/cmd/staticcheck@v0.8.2 ./...` and `go test -race ./...`; from the root,
  `docker compose --env-file .env.example -f stack/compose.yaml config -q` (with placeholder secrets), the same for
  `-f relay/compose.yaml`, `docker build hub/` and `bash scripts/leak-scan.sh`.
- CI does not run the browser checks in `scripts/` (`*-click-test.js`, `shell-check.js`) or the test stack in `e2e/`.
  Run the ones that cover what you changed; [e2e/README.md](e2e/README.md) explains the test stack.
- New settings go in `.env.example` (placeholders, secrets empty) and `stack/compose.yaml`.
- Open pull requests; merge by rebasing and fast-forwarding `main` ([ADR 0011](docs/adr/0011-fast-forward-merges.md)).
  Release with an annotated `vX.Y.Z` tag in UTC; the image publishes to GHCR.
- Never attach a self-hosted CI runner ([ADR 0002](docs/adr/0002-hosted-ci-only.md)).

## Agent skills

### Issue tracker

Issues live in this repository's GitHub Issues. See `docs/agents/issue-tracker.md`.

### Triage labels

The five default triage labels, unchanged. See `docs/agents/triage-labels.md`.

### Domain docs

Single-context: `GLOSSARY.md` and `docs/adr/` at the root. See `docs/agents/domain.md`.
