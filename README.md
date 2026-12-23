# azdo-tui

[![CI](https://github.com/stuartjbrown/azdo-tui/actions/workflows/ci.yml/badge.svg)](https://github.com/stuartjbrown/azdo-tui/actions/workflows/ci.yml)

A terminal dashboard for your open Azure DevOps pull requests, with Claude embedded to fix them.

- See checks, comments, reviews and conflicts of your pull requests at a glance.
- Complete (now or automatically once all policies pass), abandon, draft and re-queue pull requests, and manage their reviewers.
- Browse and start pipelines, and read their logs.
- Hand a pull request with all its issues to Claude, in its own git worktree.

## Install

You need:

- [Go](https://go.dev/dl/) 1.27.5 or later (an older Go from 1.21 on downloads it by itself)
- `git`
- the [Azure CLI](https://learn.microsoft.com/cli/azure/install-azure-cli) (`az`)
- [Claude Code](https://claude.com/claude-code) (`claude`), only for resolving pull requests with Claude

Set up the Azure CLI once:

    az extension add --name azure-devops
    az login
    az devops configure --defaults organization=https://dev.azure.com/ORG project=PROJECT

Then install the latest version:

    go install github.com/stuartjbrown/azdo-tui/cmd/azdo-tui@latest

or build it from a clone:

    git clone https://github.com/stuartjbrown/azdo-tui.git
    cd azdo-tui
    make install

While this repository is private, both ways need a GitHub account with access to it, and `go install` also needs
`go env -w GOPRIVATE=github.com/stuartjbrown/azdo-tui`.

The program is installed to `~/go/bin` (or `$GOBIN`). If your shell does not find it, add that directory to your `PATH`:

    export PATH="$PATH:$(go env GOPATH)/bin"

To update, run the install command again (in a clone, `git pull` first). To uninstall, delete `~/go/bin/azdo-tui`. Clones and
worktrees stay in `~/.cache/azdo-tui`; check them for work you have not pushed before you delete that directory.

## Run

    azdo-tui

| Flag | Meaning | Default |
| --- | --- | --- |
| `-org` | organization URL | from `az devops configure` |
| `-project` | project | from `az devops configure` |
| `-refresh` | auto-refresh interval, `0` disables it | `1m` |
| `-repos-root` | comma-separated directories searched for existing clones, up to two levels deep | `~/src` |
| `-cache-dir` | where clones and worktrees are created | `~/.cache/azdo-tui` |
| `-claude` | Claude executable | `claude` |

## Authentication and tokens

azdo-tui uses your existing `az login`; it has no sign-in of its own.

- **Reading** (lists, checks, comments, builds, logs, pipelines, run previews, people search) goes directly to the Azure DevOps
  REST API, which is much faster than starting an `az` process per request. For that, azdo-tui asks
  `az account get-access-token` for a short-lived access token.
- **Changes** (completing a pull request, starting a run, editing reviewers, …) always go through `az`.

What happens to the token:

- It carries your own Azure DevOps permissions, but azdo-tui only uses it for reading.
- It is kept in memory. azdo-tui never writes it to disk, logs it, or passes it to Claude. (`az` keeps its own sign-in cache on
  disk, as it always does.)
- It is only sent over HTTPS to `dev.azure.com` or `*.visualstudio.com`, and redirects are not followed.

When there is no usable token, for example with a personal access token (`az devops login`) or an on-premises server, reading goes
through `az` too, which is slower. If Azure DevOps refuses the token, that lasts until you restart azdo-tui. Personal access tokens
are only used by `az`; azdo-tui does not read them.

**Claude:** pressing `c` gives Claude Code the pull request's details, including error messages, build log excerpts and review
comments, and access to a worktree of the code. Only use it where you may share these with Claude.

## Screens

### List

Three tabs: *Mine* (open pull requests you created), *Reviewing* (open ones you review) and *Completed* (yours that are done).

| Column | Meaning |
| --- | --- |
| Reviews | `✔` approved, `~` approved with suggestions, `!` waiting for the author, `✖` rejected, `○` no vote |
| Checks (*Mine* only) | policies and builds: `✔ pass`, `● run`, `✖ fail`, `–` none; `⚠` merge conflicts, `…` loading, `?` could not be loaded |
| Comments (*Mine* only) | active / total threads |
| Age | since creation; on *Completed* it is *Closed*, since completion |

At the start of a row, `◆` / `◇` mark a running / finished Claude session, and `»` a pull request with auto-complete on.

On *Reviewing* and *Completed*, checks and comments load when you open a pull request. *Completed* loads when first opened and is
read-only (no `c`, `m`, `a`, `d`, `X`, `R` or reviewer changes).

Pull requests load in pages (100 open, 50 completed) as you scroll. A `+` after a tab's count, as in `Completed (50+)`, means there
are more. Sorting and filtering cover the pull requests loaded so far; the default order is newest first.

### Detail

Description, reviewers and votes (`★` marks required reviewers), files that conflict with the target branch, policies with the failed
build steps and the end of their logs, and all comment threads.

### Pipelines

`p` lists every pipeline of the project with its latest run, newest first; pipelines that never ran come last. `enter` shows a
pipeline's runs, and `enter` on a run opens its step tree and logs. The project is the one from `-project`, else the `az` default, else
that of the loaded pull requests.

`n` starts a run:

1. Choose the branch: type to filter, `ctrl+n` / `ctrl+p` pick, `enter` accepts.
2. Set the parameters: `space` or `←→` for booleans and fixed choices, type for text and numbers. Objects are read-only.
3. Untick stages to skip them; at least one must run.
4. `ctrl+s`, then `y`, starts the run and opens it.

Parameters and stages come from a preview of the pipeline, which queues nothing. It is refreshed when you change the branch or a
parameter, or with `ctrl+r`.

### Claude

`c` creates a git worktree for the PR branch (reusing a local clone found under `-repos-root`, matching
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
| `tab` `shift+tab` `←→` | switch Mine / Reviewing / Completed |
| `enter` | PR detail |
| `c` | resolve with Claude (re-attaches if a session exists) |
| `ctrl+]` | leave the Claude pane; the agent keeps running (`◆` in the list, `◇` once finished) |
| `esc` / `q` | close a finished Claude pane |
| `b` | (detail) drill into the PR's build: step tree, issues; `enter` on a step shows its log |
| `m` | (detail) complete the PR after a confirmation; squash merge and delete source branch are **on by default**, `s` / `d` toggle them, `y` confirms |
| `a` | (detail) turn auto-complete on, so that the PR merges by itself once all policies pass (at once if they already have), or off if it is on. Turning it on offers the same `s` / `d` toggles as `m`; `y` confirms |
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

    make build    # builds bin/azdo-tui
    make lint     # gofmt and go vet
    make test     # go vet and the tests with the race detector
    make cover    # the tests with a coverage summary

GitHub Actions runs the linters, build and tests on Linux and macOS, and the build on Windows, for every pull request and every push
to `master`. The tests need no Azure DevOps access.

## Licence

Copyright © 2026 Stuart Brown

azdo-tui is free software: you can redistribute it and/or modify it under the terms of the GNU General Public License as published by
the Free Software Foundation, either version 3 of the License, or (at your option) any later version. It comes without any warranty.
See [LICENSE](LICENSE) for the full text (SPDX: `GPL-3.0-or-later`).
