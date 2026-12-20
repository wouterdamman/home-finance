#!/usr/bin/env bash
# Turn a trivy JSON report of the live image into one GitHub issue.
#
# The release build fails on a fixable CRITICAL at build time, but a CVE
# published AFTER a release is built says nothing to anyone: the image is
# already out and no PR is opened for it (Renovate only reacts to advisories
# about dependencies, not to what is inside a base image). This scan runs daily
# against the image that is live and says so.
#
# Inputs (environment):
#   REPORT        path to trivy's JSON output (default trivy.json)
#   IMAGE_REF     what was scanned, for the issue text
#   DRY_RUN       "true" prints instead of changing anything
#   OWNER         who to assign the issue to
#   GH_TOKEN, GITHUB_REPOSITORY   as provided by Actions
#
# One open issue at most: updated while findings exist, closed once clean.
set -euo pipefail

report="${REPORT:-trivy.json}"
image="${IMAGE_REF:-the live image}"
dry_run="${DRY_RUN:-false}"
: "${OWNER:?OWNER is required}"

# One issue per image: the image name is part of the title (and so of the
# search), with the closing parenthesis keeping "home-finance" from matching
# "home-finance-web".
image_name="${image##*/}"
image_name="${image_name%%:*}"
marker="Image scan: fixable vulnerabilities in the live image (${image_name})"
count="$(jq '[.Results[]?.Vulnerabilities[]?] | length' "$report")"
existing="$(gh issue list --state open --search "\"${marker}\" in:title" \
  --json number,title -q "[.[] | select(.title | startswith(\"${marker}\"))][0].number // empty")"

if [[ "$count" == "0" ]]; then
  if [[ -n "$existing" ]]; then
    echo "Clean now: closing issue #${existing}."
    [[ "$dry_run" == "true" ]] || gh issue close "$existing" \
      --comment "The latest scan of ${image} found no fixable HIGH or CRITICAL vulnerabilities."
  else
    echo "Clean: no fixable HIGH or CRITICAL vulnerabilities in ${image}."
  fi
  exit 0
fi

# Worst first, then by package; cap the list so the issue stays readable.
rows="$(jq -r '
  [.Results[]? | (.Target // "") as $t | .Vulnerabilities[]? | {t:$t, id:.VulnerabilityID, pkg:.PkgName, inst:.InstalledVersion, fix:.FixedVersion, sev:.Severity}]
  | sort_by(if .sev == "CRITICAL" then 0 else 1 end, .pkg)
  | .[:25][]
  | "| \(.sev) | \(.id) | `\(.pkg)` | \(.inst) | \(.fix) |"' "$report")"

# Plain ifs, not `$([[ ... ]] && echo ...)` inside the string: under `set -e` a
# false test in a command substitution ends the script silently.
noun="vulnerabilities"
if [[ "$count" == "1" ]]; then noun="vulnerability"; fi
more=""
if [[ "$count" -gt 25 ]]; then more="(Showing the first 25 of ${count}.)"; fi

body="The daily scan of \`${image}\` found **${count}** fixable HIGH/CRITICAL ${noun} in what is running.

| Severity | CVE | Package | Installed | Fixed in |
|---|---|---|---|---|
${rows}

${more}

What to do:
- **Not urgent**: nothing. Renovate's digest bump for the base image lands on \`main\` and ships with the next weekly release.
- **Urgent**: this needs a hotfix from the \`release/*\` branch (patch release carrying only this change). Renovate does not open that PR for a base-image CVE, so ask for it to be prepared by hand.

This issue updates with every scan and closes itself when the findings are gone."

if [[ "$dry_run" == "true" ]]; then
  if [[ -n "$existing" ]]; then action="update issue #${existing}"; else action="open an issue assigned to ${OWNER}"; fi
  echo "DRY RUN (${count} findings). Would ${action}:"
  echo "Title: ${marker}"
  echo "----"
  echo "$body"
  exit 0
fi

if [[ -n "$existing" ]]; then
  gh issue edit "$existing" --body "$body"
  echo "Updated issue #${existing} (${count} findings)."
else
  gh issue create --assignee "$OWNER" --title "$marker" --body "$body"
fi
