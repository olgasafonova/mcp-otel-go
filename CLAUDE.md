# Project Instructions for AI Agents

This file provides instructions and context for AI coding agents working on this project.

<!-- BEGIN BEADS INTEGRATION v:1 profile:minimal hash:ca08a54f -->
## Beads Issue Tracker

This project uses **bd (beads)** for issue tracking. Run `bd prime` to see full workflow context and commands.

### Quick Reference

```bash
bd ready              # Find available work
bd show <id>          # View issue details
bd update <id> --claim  # Claim work
bd close <id>         # Complete work
```

### Rules

- Use `bd` for ALL task tracking — do NOT use TodoWrite, TaskCreate, or markdown TODO lists
- Run `bd prime` for detailed command reference and session close protocol
- Use `bd remember` for persistent knowledge — do NOT use MEMORY.md files

## Session close

- Do not commit or push without the maintainer's go-ahead.
- Never run `bd dolt push` or `bd sync`.
- After changing beads: `bd export > .beads/issues.jsonl`, check that its line count equals the total in `bd stats`, and commit the JSONL when the maintainer says to commit.
- Leave stashes and branches alone unless the maintainer asks.
<!-- END BEADS INTEGRATION -->


## Build & Test

```bash
make build          # go build ./...
make test           # go test -race -failfast ./...
make lint           # golangci-lint run ./... and go vet ./...
make check          # lint, then test
make bench          # benchmarks in ./mcpotel/
go mod tidy -diff   # CI fails if go mod tidy would change go.mod or go.sum
```

## Architecture Overview

_Add a brief overview of your project architecture_

## Conventions & Patterns

_Add your project-specific conventions here_
