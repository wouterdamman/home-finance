#!/usr/bin/env bash
# Tell the owner that a hotfix release PR is waiting, by opening a GitHub issue
# assigned to them (GitHub then emails / pushes the assignee), and close that
# issue again when the PR is merged or closed.
#
# Inputs (environment):
#   PR_NUMBER      the release-please pull request on a release/* branch
#   EVENT_ACTION   the pull_request action ("closed" closes the issue; anything
#                  else, including empty for a manual run, opens it)
#   DRY_RUN        "true" prints what would happen and changes nothing
#   OWNER          who to assign the issue to
#   GH_TOKEN, GITHUB_REPOSITORY   as provided by Actions
#
# One open issue per PR, found by its title, so a re-opened PR or a second run
# never produces a duplicate.
set -euo pipefail

: "${PR_NUMBER:?PR_NUMBER is required}"
: "${OWNER:?OWNER is required}"
action="${EVENT_ACTION:-}"
dry_run="${DRY_RUN:-false}"

pr="$(gh api "repos/${GITHUB_REPOSITORY}/pulls/${PR_NUMBER}")"
url="$(jq -r '.html_url' <<<"$pr")"
base="$(jq -r '.base.ref' <<<"$pr")"
pr_title="$(jq -r '.title' <<<"$pr")"

marker="Hotfix release PR #${PR_NUMBER}"
existing="$(gh issue list --state open --search "\"${marker}\" in:title" \
  --json number,title -q "[.[] | select(.title | startswith(\"${marker}\"))][0].number // empty")"

if [[ "$action" == "closed" ]]; then
  if [[ -n "$existing" ]]; then
    echo "PR #${PR_NUMBER} closed: closing issue #${existing}."
    [[ "$dry_run" == "true" ]] || gh issue close "$existing" \
      --comment "The release PR was merged or closed, so this notice is done."
  else
    echo "PR #${PR_NUMBER} closed: no open issue to close."
  fi
  exit 0
fi

if [[ -n "$existing" ]]; then
  echo "Issue #${existing} already announces PR #${PR_NUMBER}; nothing to do."
  exit 0
fi

body="A security hotfix release PR is open on \`${base}\`:

${url}

> ${pr_title}

What to do:
1. Check the changelog in the PR contains only the security fix.
2. Wait for CI to pass.
3. Merge it. The Release workflow then builds and publishes the patch image (a few minutes).
4. Your homelab Renovate picks the new image up on its own schedule.

The same fix is also open on \`main\` and goes out with the next weekly release.
This issue closes itself when the PR is merged or closed."

if [[ "$dry_run" == "true" ]]; then
  echo "DRY RUN: would open an issue assigned to ${OWNER}:"
  echo "Title: ${marker}: ready to merge (${base})"
  echo "----"
  echo "$body"
  exit 0
fi

gh issue create --assignee "$OWNER" \
  --title "${marker}: ready to merge (${base})" --body "$body"
