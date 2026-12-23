# azdo-tui

A terminal dashboard for your open Azure DevOps pull requests, with Claude embedded to fix them.

It uses the `az` CLI (with the `azure-devops` extension) and your existing `az login`.

Everything that is only read (lists, checks, comments, builds, logs, pipelines) comes directly from the Azure DevOps REST API,
which avoids starting an `az` process per request. For that the tool gets a short-lived access token from
`az account get-access-token`. The token is held in memory only, is sent only over HTTPS to `dev.azure.com` or
`*.visualstudio.com`, and is never logged or written to disk. Where that is not possible (for example with a PAT-only login or an
on-premises server) reads go through `az` too. Changes (completing a PR, starting a run, editing reviewers, …) always use `az`.

## Run

    make install          # installs to ~/go/bin
    azdo-tui            # org/project come from `az devops configure`

Flags: `-org`, `-project`, `-repos-root a,b` (where existing clones are searched, default `~/src`),
`-cache-dir` (clones/worktrees, default `~/.cache/azdo-tui`), `-claude` (executable), `-refresh` (default 1m, `0` disables).

## Screens

**List** – tabs *Mine* (open PRs you created), *Reviewing* and *Completed* (PRs you created that are done). Columns: reviews
(`✔` approved, `~` with suggestions, `!` waiting, `✖` rejected, `○` no vote), checks (policies/builds, `⚠` = merge conflicts),
comments (active/total), age (*Closed* on the Completed tab).
Check and comment details load in the background (Mine first; Reviewing when first opened), so `…` means "still loading".
The Completed tab loads when first opened, shows `–` for checks and comments until you open a PR, and its PRs are read-only
(no `c`, `m`, `d`, `X` or `R`).

PRs load in pages (100 open, 50 completed). A `+` after a tab's count (`Completed (50+)`) means more exist; the next page
loads automatically as you scroll near the end of the list. `s` cycles the sort key (date, id, repo, title, author) and `S`
reverses it; the default is date, newest first (closed date on the Completed tab). Sorting orders the PRs loaded so far.

**Pipelines** – `p` on the list opens every pipeline of the project with its latest run, newest run first (`s` cycles last run / name /
folder, `S` reverses, `/` filters by name or folder; pipelines that never ran are always last). All pipelines load in one request
when the view is first opened, `r` reloads. `enter` shows a pipeline's runs (paged as you scroll), and `enter` on a run opens the
same step tree and logs as the PR build screen. `n` starts a run: choose the branch (type to filter the repository's branches,
`ctrl+n`/`ctrl+p` pick, `enter` accepts), set the pipeline's runtime parameters (`space`/`←→` for booleans and fixed choices,
type for text and numbers; objects are shown read-only) and untick stages to skip them (at least one stage must run). The
parameters and stages come from a dry-run preview of the pipeline (nothing is queued), which is refreshed when you change the
branch or a parameter. `ctrl+s` asks for confirmation (`y` starts the run and opens it). The project comes from `-project`, or from the
loaded PRs when none is configured.

**Detail** – description, reviewers and votes (`★` marks required reviewers), the files that conflict with the target branch, policies with failed build step and log tail, all comment threads.

**Claude** – `c` creates a git worktree for the PR branch (reusing a local clone found under `-repos-root`, matching
HTTPS or SSH remotes, otherwise cloning into the cache) and runs the interactive `claude` CLI inside the TUI,
pre-loaded with every issue of the PR: merge conflicts (files) or merge failure, failing checks (each failed build step
with its error messages and log tail), reviewers who rejected or are waiting for the author, and active review comments.
Claude is told not to push or reply to threads without asking. The worktree uses local branch `ado-pr/<id>`; push with
`git push origin HEAD:<branch>`.

If the PR's issues change while a session is running (a new failed build, new comments, a conflict), pressing `c` again
asks whether to send the current list to Claude: `y` pastes it into Claude's input (you press enter to submit it),
`n` just opens the session, `esc` cancels.

## Keys

| Key | Action |
| --- | --- |
| `↑↓` `j k` `pgup/pgdn` `g G` | move / scroll |
| `tab` `shift+tab` | switch Mine / Reviewing / Completed |
| `enter` | PR detail |
| `c` | resolve with Claude (re-attaches if a session exists) |
| `ctrl+]` | leave the Claude pane; the agent keeps running (`◆` in the list, `◇` once finished) |
| `esc` / `q` | close a finished Claude pane |
| `b` | (detail) drill into the PR's build: step tree, issues; `enter` on a step shows its log |
| `m` | (detail) complete the PR after a confirmation; squash merge and delete source branch are **on by default**, `s` / `d` toggle them, `y` confirms |
| `v` | (detail) manage reviewers of an active PR: `a` adds an optional and `A` a required reviewer, `x` removes, `t` switches required/optional, `r` reloads. In the add prompt just start typing a name or email: people from your PRs match instantly and the whole organization (users and groups) is searched after a short pause; `↑↓` choose, `enter` picks, `esc` cancels. Every change needs a `y` confirmation (reviewers are notified) |
| `d` | (detail) mark an active PR as a draft, or publish it if it is a draft, after a `y` confirmation (publishing notifies reviewers) |
| `X` | (detail) abandon an active PR (close without merging) after a `y` confirmation; it then disappears from the lists |
| `p` | open / close the pipelines view (`enter` runs, `n` new run, `o` browser, `s` `S` sort, `/` filter, `r` reload) |
| `R` | (detail/build) re-queue the failed build(s), or all builds if none failed, after a confirmation |
| `o` | open PR (or build, on the build screen) in browser |
| `s` `S` | cycle the sort key / reverse the order |
| `r` | refresh (also reloads the Completed tab) |
| `/` | filter |
| `?` | more help |
| `q` | quit (asks again if agents are running) |

## Develop

    make test     # vet + race tests
    make cover
