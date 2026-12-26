---
name: create-pr
description: Write and open a pull request that follows the Zentrix standard - problem, root cause, use cases, trade-offs and evidence (screenshots for UI, test case table for backend).
when_to_use: "Before running gh pr create or gh pr edit, or when the user asks to open, write or improve a pull request."
allowed-tools: Read, Bash, Grep, Glob, Write
version: 1.0.0
---

# Create a Pull Request

`gh pr create --body` ignores the GitHub template, so follow these steps instead.

## Rules

- **Only report what you ran.** Never describe a check, screenshot or result you did not produce in this branch. Put everything untested under "Rủi ro & chưa kiểm tra".
- **Language:** title and commits in English (`type(scope): summary`), description in Vietnamese.
- **Say why, not which files.** The diff already lists the files. Give `file:line` for a root cause.
- **No secrets or real customer data** in text, logs or screenshots.
- Push or open a PR only when the user asked for it. Never merge it yourself.

## Steps

1. Read the whole change: `git log origin/dev..HEAD` and `git diff origin/dev...HEAD`.
2. Check for an open PR: `gh pr list --head "$(git branch --show-current)"`. If there is one, do steps 3 to 5, push, then update it with `gh api -X PATCH repos/{owner}/{repo}/pulls/NUMBER -F body=@/tmp/pr-body.md` (`gh pr edit` fails on older `gh` versions).
3. Collect the evidence described below.
4. Copy `.github/pull_request_template.md` to a temporary file and fill it in.
   - `feat`, `fix`, `perf`: all seven sections.
   - `chore`, `ci`, `docs`, `build`, `test`, `style`, `refactor`, `revert`: "Vấn đề", "Giải pháp" and "Bằng chứng"; delete the sections you do not use.
5. Check it, and fix what it reports:

   ```bash
   git diff --name-only origin/dev...HEAD > /tmp/pr-files.txt
   python3 .github/scripts/check_pr_description.py --title "TITLE" --body-file /tmp/pr-body.md --files-from /tmp/pr-files.txt
   ```

6. Push, then `gh pr create --base dev --title "TITLE" --body-file /tmp/pr-body.md`.
7. Read the CI result with `gh pr checks` and report it with the PR link.

## What each section needs

| Section | Good | Not enough |
|---|---|---|
| Vấn đề | Who is affected, when, and the effect | "Cải thiện UX" |
| Nguyên nhân | The root cause with `file:line` | The symptom again |
| Giải pháp | Behavior before → after | A list of files |
| Use case | One row per situation, including the unhappy ones | Only the happy path |
| Đánh đổi | A real cost, and the option you rejected with the reason | "Không có" without a reason |
| Bằng chứng | Images or test cases a reviewer can check | "Đã test" |
| Rủi ro & chưa kiểm tra | Impact, rollback, what you did not test | Left empty |

## This repository

- **Base branch:** `dev`
- **Public repository:** never paste production logs, addresses or keys.
- **Risks to cover:** migrations and how to undo them, API compatibility, rounding, and safe retries (idempotency).
- **Checks:** `make test` and `make lint`. Migrations and SQL also need `make test-pg` with `PG_TEST_DSN`.

### Test cases

- One row per behavior: input, expected result, actual result and the test name. Include at least one boundary case and one failure case.
- **Money** (rebate, clawback, balances, withdrawals): add a worked example with numbers, and cover a boundary and a failure.
- **API change:** add a sample request and response, and say whether existing clients keep working.
- **Rounding:** amounts are floored to 6 decimals and the remainder goes to the parent; show that the parts add up to the total.
- Run the tests of the changed module and quote the result. Say so when a test needs a service you did not start.
