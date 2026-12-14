# Issue tracker: Local Markdown

Issues and specs for this repo live as markdown files in `.scratch/`.

## Conventions

- One feature per directory: `.scratch/<feature-slug>/`（本项目当前唯一的 feature 是 `k8s-platform`）
- The spec is `.scratch/<feature-slug>/spec.md`
- 首个规范之后，每个里程碑一份 `.scratch/<feature-slug>/spec-NN-<slug>.md`，与 `spec.md` 并列；工单正文写明所属规范
- Implementation issues are one file per ticket at `.scratch/<feature-slug>/issues/<NN>-<slug>.md`, numbered from `01`, never a single combined tickets file
- Triage state is recorded as a `Status:` line near the top of each issue file. Role strings: `needs-triage`, `needs-info`, `ready-for-agent`, `ready-for-human`, `wontfix`（`triage` 技能未安装，这五个字符串就是全部词表）
- Claiming: a working agent appends `## Comments` with a `claimed by <agent> at <time>` line before starting; resolve by appending the outcome under `## Comments` and setting `Status: done`
- Comments and conversation history append to the bottom of the file under a `## Comments` heading
- `.scratch/` is committed (it is the tracker), but never contains secrets

## When a skill says "publish to the issue tracker"

Create a new file under `.scratch/<feature-slug>/` (creating the directory if needed).

## When a skill says "fetch the relevant ticket"

Read the file at the referenced path. The user will normally pass the path or the issue number directly.

## Frontier

Scan `.scratch/<feature-slug>/issues/` for files whose `Status:` is `ready-for-agent` and whose `Blocked by:` tickets all have `Status: done`; first by number wins.

## Wayfinding operations

Used by `/wayfinder`. The **map** is a file with one **child** file per ticket.

- **Map**: `.scratch/<effort>/map.md` (the Notes / Decisions-so-far / Fog body).
- **Child ticket**: `.scratch/<effort>/issues/NN-<slug>.md`, numbered from `01`, with the question in the body. A `Type:` line records the ticket type (`research`/`prototype`/`grilling`/`task`); a `Status:` line records `claimed`/`resolved`.
- **Blocking**: a `Blocked by: NN, NN` line near the top. A ticket is unblocked when every file it lists is `resolved`.
- **Frontier**: scan `.scratch/<effort>/issues/` for files that are open, unblocked, and unclaimed; first by number wins.
- **Claim**: set `Status: claimed` and save before any work.
- **Resolve**: append the answer under an `## Answer` heading, set `Status: resolved`, then append a context pointer (gist + link) to the map's Decisions-so-far in `map.md`.

## Switching to GitHub Issues later

When the repo is pushed to GitHub (ticket 08), re-run `/setup-matt-pocock-skills` to switch this file to the GitHub template, then publish the local tickets with `gh issue create --blocked-by ...` in dependency order. Until then, do not create GitHub issues.
