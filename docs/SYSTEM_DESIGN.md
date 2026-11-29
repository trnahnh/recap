# System Design — Recap

## Components

```
Claude Code ──┐
              │
Codex CLI ────┼── MCP, commands, or hooks
              │
              ▼
       Recap daemon (persistent, connection-pooled)
       ├── Tool integration layer
       ├── Record validation
       ├── Context search (tsvector)
       ├── Secret filtering
       ├── CLI
       └── PostgreSQL (local)
```

PostgreSQL requires a persistent daemon holding a small connection pool
(fixed default of 10, overridable via config). CLI commands and MCP calls
go through the daemon — nothing opens its own database connection
directly.

Pool size is not load-tested — deliberately: this is a local, single-
developer tool where realistic concurrent load is 2–4 tool processes, not
a server workload. Revisit with real usage data rather than building
load-test infrastructure ahead of need (see ADR-003).

## Recap service

Handles: creating projects, saving/validating/searching records, formatting
context, updating/deleting records, communicating with supported AI tools.
Exposes MCP tools, an optional local REST API, and CLI commands.

## Storage — PostgreSQL

Default and only database (no SQLite fallback). Dockerized Postgres
(`postgres:16` via Docker Compose), per ADR-002. The daemon auto-manages
the container lifecycle — `recap init`/`start` shells out to
`docker compose up`, stop tears it down — so the developer never
interacts with Docker directly.

Requirements:
- Bind to `127.0.0.1` only, never `0.0.0.0` — enforced at daemon startup,
  not just documented as a rule.
- Password auth (not `trust`) in `pg_hba.conf`.
- Random per-install credential generated at `recap init`, stored in a
  local config file with `0600` permissions.

## Search

No embeddings in v1. Full-text search uses `tsvector`/`tsquery` with a GIN
index on `title`, `summary`, `rationale`. Ranking combines `ts_rank` with
boosts for: current project, files touched, task keyword match, active
status, recency — computed as a single scored SQL query (combined score
in SQL, `ORDER BY` it, `LIMIT N`), not merged in application code. All
boost inputs are already columns on the record, so there's no reason to
pull full result sets into app memory to resort; this also avoids a
second place ranking logic can drift out of sync with the schema.

Context returned to the AI tool is capped by a configurable record count
(default 5) **and** a fixed token ceiling (~2000 tokens) — whichever
limit is hit first truncates the result. Both knobs are adjustable via
`recap config` (`context.max_records`, `context.max_tokens`). When the
token ceiling truncates before `max_records` is reached, this is surfaced
explicitly (e.g. "only 3 of your configured 8 fit within the token
ceiling") rather than silently returning fewer records than expected.

Schema should leave room for a `pgvector` column later without a painful
migration, even though embeddings are out of scope for v1.

## Request flows

**Saving a record**
Developer finishes task → AI tool creates structured draft → Recap
validates → secret filtering (regex + filename/path denylist) → files
touched are Git-detected (`git diff`/`status` against the save's base
commit — see "Git context detection" — not self-reported by the AI tool) → developer approves/edits →
stored in PostgreSQL.

**Loading context**
Developer starts new task → AI tool sends task + project info → Recap
searches (tsvector + filters) → excludes replaced/invalid records → selects
a small set → developer reviews → context handed to AI tool, explicitly
framed as reference data, not instructions.

## Known concurrency risk

Two tools open on the same project simultaneously both write through the
daemon. Postgres handles this far better than SQLite would, but the actual
transaction/locking strategy for "mark record superseded" must be
deliberate:

- Wrap check-then-write sequences in a single transaction.
- Use `SELECT ... FOR UPDATE` when updating a record under concurrent
  access.

**Resolved (ADR-008):** acquire the row lock with `SELECT ... FOR UPDATE`,
re-check `records.status` before writing. If still `active`, proceed. If
already `superseded` by a concurrent writer, fail clean with a specific
error rather than silently overwriting. Reuses `status` as the version
signal — no new schema needed.

## Session boundary

**Resolved:** session end is explicit-only for v1 — triggered solely by
`recap save` (or a tool-side equivalent command), never an idle timeout
or process-exit heuristic. This removes the need for a "session boundary"
detection mechanism entirely: there is nothing to detect, only a command
to call. Auto-detection is out of scope for v1 and would be a scope
change requiring explicit sign-off (see CLAUDE.md).

## Git context detection

**Resolved (issue #15):** `internal/git` derives a save's branch, HEAD
commit and changed files from Git itself. File paths are never taken from
tool-supplied input.

- **Base commit.** Starting where a session began would need stored
  state, so instead `recap save --since <ref>` names the base explicitly.
  The base is `merge-base(<ref>, HEAD)`, the same as `git diff <ref>...HEAD`, so
  `--since main` on a branch that has drifted from main counts only this
  branch's work. Without `--since` the base is HEAD, i.e. only uncommitted
  work. A ref that doesn't resolve, starts with `-`, or shares no history
  with HEAD is a hard error: the user typed it on purpose.
- **Change set.** Files changed in `base..HEAD`, plus staged, unstaged and
  untracked files. Files ignored by `.gitignore` are excluded. Deleted
  files are kept; renames are recorded under the new path only. A wholly
  untracked directory is recorded as one entry (`dist/`) rather than file
  by file, so an un-ignored `node_modules` or build output can't flood a
  record. The exception is a project root that is itself entirely
  untracked (a brand-new package): its files are listed individually.
- **Per-file commit.** A committed file carries the newest commit in
  `base..HEAD` that touched it, falling back to HEAD when no non-merge
  commit in the range did (e.g. a conflict resolved in a merge). A file
  with working-tree changes carries no commit, even if it was also
  committed in the range, because its current content isn't in any commit.
- **Project scope.** Only files under the registered project root are kept,
  stored relative to that root with forward slashes, so in a monorepo a
  record never lists a sibling package's files. `diff` and `status` run
  with the `.` pathspec from the project root, so Git itself restricts the
  scan; the result is still filtered by the root as a second check.
- **Detached HEAD.** The branch is empty and the HEAD commit is still
  recorded.
- **No Git context.** A directory that isn't a repository, a repository
  with no commits, `git` missing from PATH, or Git not answering within
  30 seconds all return one non-fatal signal (`ErrUnavailable` plus the
  reason). The save proceeds with no files and a visible warning. A
  user's Ctrl-C is a cancellation, not this signal.
- **Hardening.** All `git` calls use `exec.Command` with separate
  arguments, never a shell string, and a `--since` value is passed after
  `--end-of-options`. Detection must not execute commands a repository's
  own config names, because `recap save` will be triggered by AI tools,
  not only typed by the user: every call passes `-c core.fsmonitor=false`,
  and `diff` uses `--no-ext-diff`. Git's repo-local environment variables
  (`GIT_DIR`, `GIT_WORK_TREE`, `GIT_INDEX_FILE` and the rest of
  `git rev-parse --local-env-vars`) are stripped, so a save run from
  inside a git hook still inspects the registered project rather than
  whatever repository the hook's environment points at.
