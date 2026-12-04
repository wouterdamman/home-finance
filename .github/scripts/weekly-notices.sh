#!/usr/bin/env bash
# The two weekly nudges of the release process, as GitHub issues assigned to the
# owner (GitHub then emails / pushes the assignee).
#
#   weekly-notices.sh friday   open major-update PRs, to review Friday evening or
#                              Saturday (they are created Friday morning and
#                              never auto-merge)
#   weekly-notices.sh sunday   the weekly release PR, if it is still open, in time
#                              to merge it before the image build has to be done
#
# Inputs (environment): DRY_RUN ("true" prints instead of changing anything),
# OWNER, and GH_TOKEN / GITHUB_REPOSITORY as provided by Actions.
#
# Both modes are idempotent (one open issue per subject, found by title) and
# tidy up after themselves: an issue whose subject is gone gets closed.
set -euo pipefail

mode="${1:?usage: weekly-notices.sh <friday|sunday>}"
dry_run="${DRY_RUN:-false}"
: "${OWNER:?OWNER is required}"

# open_issue_number <title prefix>: number of the open issue whose title starts
# with the prefix, or nothing.
open_issue_number() {
  gh issue list --state open --search "\"$1\" in:title" --json number,title \
    -q "[.[] | select(.title | startswith(\"$1\"))][0].number // empty"
}

close_issue() { # <number> <comment>
  echo "Closing issue #$1."
  [[ "$dry_run" == "true" ]] || gh issue close "$1" --comment "$2"
}

create_issue() { # <title> <body>
  if [[ "$dry_run" == "true" ]]; then
    echo "DRY RUN: would open an issue assigned to ${OWNER}:"
    echo "Title: $1"
    echo "----"
    echo "$2"
  else
    gh issue create --assignee "$OWNER" --title "$1" --body "$2"
  fi
}

# A short CI summary for a PR's statusCheckRollup, read from stdin as JSON.
checks_summary() {
  jq -r '
    [.[]? | select(.name != null)] as $c
    | if ($c | length) == 0 then "no checks reported yet"
      else
        ([$c[] | select(.status != "COMPLETED")] | length) as $pending
        | ([$c[] | select(.status == "COMPLETED" and (.conclusion == "FAILURE" or .conclusion == "CANCELLED" or .conclusion == "TIMED_OUT"))] | length) as $failed
        | ([$c[] | select(.status == "COMPLETED" and (.conclusion == "SUCCESS" or .conclusion == "SKIPPED" or .conclusion == "NEUTRAL"))] | length) as $ok
        | if $failed > 0 then "\($failed) check(s) FAILED"
          elif $pending > 0 then "\($pending) check(s) still running"
          else "all \($ok) checks passed" end
      end'
}

case "$mode" in
  friday)
    marker="Major updates waiting for review"
    prs="$(gh pr list --state open --label major \
      --json number,title,url,statusCheckRollup)"
    count="$(jq 'length' <<<"$prs")"
    existing="$(open_issue_number "$marker")"

    if [[ "$count" == "0" ]]; then
      if [[ -n "$existing" ]]; then
        close_issue "$existing" "No major update PRs are open any more."
      else
        echo "No open major update PRs; nothing to announce."
      fi
      exit 0
    fi

    rows=""
    while read -r pr; do
      n="$(jq -r '.number' <<<"$pr")"
      t="$(jq -r '.title' <<<"$pr")"
      u="$(jq -r '.url' <<<"$pr")"
      s="$(jq -c '.statusCheckRollup' <<<"$pr" | checks_summary)"
      rows+="- [#${n}](${u}) ${t} (${s})"$'\n'
    done < <(jq -c '.[]' <<<"$prs")

    body="${count} major dependency update(s) are open. Majors are created on Friday mornings and never merge by themselves, so there is Friday evening or Saturday to review them. Anything you merge before Sunday ships in the weekly release; the rest waits for next week.

${rows}
Read the dependency's release notes before merging; CI passing only shows it still builds and the app's pages still load.

This issue updates every Friday and closes itself when no major PRs are open."

    if [[ -n "$existing" ]]; then
      echo "Updating issue #${existing} (${count} PR(s))."
      [[ "$dry_run" == "true" ]] && { echo "$body"; exit 0; }
      gh issue edit "$existing" --body "$body"
    else
      create_issue "$marker" "$body"
    fi
    ;;

  sunday)
    prefix="Weekly release PR #"

    # Tidy up first: an issue for a release PR that is no longer open is done.
    while read -r num title; do
      [[ -n "$num" ]] || continue
      pr_num="$(sed -E 's/^Weekly release PR #([0-9]+).*/\1/' <<<"$title")"
      state="$(gh pr view "$pr_num" --json state -q .state 2>/dev/null || echo UNKNOWN)"
      if [[ "$state" != "OPEN" ]]; then
        close_issue "$num" "Release PR #${pr_num} is ${state}."
      fi
    done < <(gh issue list --state open --search "\"${prefix}\" in:title" --json number,title \
      -q ".[] | select(.title | startswith(\"${prefix}\")) | \"\(.number) \(.title)\"")

    pr="$(gh pr list --state open --base main --head release-please--branches--main \
      --json number,title,url,statusCheckRollup -q '.[0] // empty')"
    if [[ -z "$pr" ]]; then
      echo "No weekly release PR is open; nothing to remind about."
      exit 0
    fi
    n="$(jq -r '.number' <<<"$pr")"
    t="$(jq -r '.title' <<<"$pr")"
    u="$(jq -r '.url' <<<"$pr")"
    s="$(jq -c '.statusCheckRollup' <<<"$pr" | checks_summary)"

    if [[ -n "$(open_issue_number "${prefix}${n} ")" ]]; then
      echo "Issue for PR #${n} already open; nothing to do."
      exit 0
    fi

    body="The weekly release PR is still open:

[#${n}](${u}) ${t}
CI: ${s}

To get it live for Monday morning, merge it before 18:00. The image build takes a few minutes, and your homelab Renovate picks the new image up Monday morning.

Before merging: skim the changelog, check CI is green, and look at whether any major PRs from Friday should go in first.

This issue closes itself once the PR is merged or closed."

    create_issue "${prefix}${n} is waiting for you" "$body"
    ;;

  *)
    echo "Unknown mode '${mode}': use friday or sunday." >&2
    exit 1
    ;;
esac
