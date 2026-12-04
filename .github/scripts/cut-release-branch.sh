#!/usr/bin/env bash
# Cut the hotfix branch for a release and retire the previous one.
#
#   cut-release-branch.sh v1.27.0   ->   release/1.27.x, branched from the tag
#
# Weekly releases on main are always a minor (1.27.0, 1.28.0, ...). A security
# hotfix is a patch (1.27.1) built from release/1.27.x, so it carries only the
# fix and nothing else that has landed on main since. Exactly one release/*
# branch exists at a time: the one for the release that is live.
#
# The branch gets one extra commit that
#   - switches release-please to `always-bump-patch`, because main's config
#     bumps a minor every week, and
#   - replaces .github/workflows and .github/scripts with main's current copy.
#     A branch runs the workflows that are ON that branch, and the ones at the
#     release tag know nothing about release/** (they would never run CI on a
#     hotfix pull request, nor build a hotfix image).
#
# Idempotent: if the branch already exists its commits are kept (it may already
# hold hotfix commits); the workflows are re-synced from main and committed only
# if they changed. Superseded release/* branches are then removed.
#
# Runs against `origin`; the caller is responsible for push credentials (CI
# passes a GitHub App token, with `workflows` permission because the commit
# changes workflow files, through actions/checkout).
set -euo pipefail

tag="${1:?usage: cut-release-branch.sh <tag, e.g. v1.27.0>}"
if [[ ! "$tag" =~ ^v([0-9]+)\.([0-9]+)\.([0-9]+)$ ]]; then
  echo "Refusing: '$tag' is not a plain vX.Y.Z release tag." >&2
  exit 1
fi
major="${BASH_REMATCH[1]}"
minor="${BASH_REMATCH[2]}"
patch="${BASH_REMATCH[3]}"
if [[ "$patch" != "0" ]]; then
  # A hotfix tag (v1.27.1) comes from the release branch itself, which exists
  # already. Cutting a branch from it would fork the wrong history.
  echo "Not cutting a branch for ${tag}: only vX.Y.0 weekly releases get one."
  exit 0
fi
branch="release/${major}.${minor}.x"
bot=(-c user.name="home-finance-release[bot]" -c user.email="home-finance-release[bot]@users.noreply.github.com")

git fetch --quiet --tags origin main
git rev-parse --verify --quiet "refs/tags/${tag}^{commit}" >/dev/null \
  || { echo "Tag ${tag} not found." >&2; exit 1; }

# Replace the branch's workflows and scripts with main's current copy.
sync_workflows() {
  git rm -rq --ignore-unmatch .github/workflows .github/scripts
  git checkout --quiet origin/main -- .github/workflows .github/scripts
  git add -A .github
}

if git ls-remote --exit-code --heads origin "$branch" >/dev/null 2>&1; then
  git fetch --quiet origin "$branch"
  git checkout --quiet -B "$branch" "origin/${branch}"
  sync_workflows
  if git diff --cached --quiet; then
    echo "${branch} already exists and its workflows are current; nothing to do."
  else
    git "${bot[@]}" commit --quiet -m "chore(release): sync workflows from main

Keeps the CI and release workflows on ${branch} current."
    git push --quiet origin "$branch"
    echo "Synced workflows on ${branch} from main."
  fi
else
  git checkout --quiet -B "$branch" "refs/tags/${tag}"
  # Change just the one value so the diff on the branch is a single line;
  # jq would reformat the whole file. The jq fallback is for a tag that
  # predates the `versioning` key.
  if grep -q '"versioning"' release-please-config.json; then
    sed -i.bak 's/"versioning": *"[^"]*"/"versioning": "always-bump-patch"/' release-please-config.json
    rm -f release-please-config.json.bak
  else
    tmp="$(mktemp)"
    jq '.versioning = "always-bump-patch"' release-please-config.json > "$tmp"
    mv "$tmp" release-please-config.json
  fi
  git add release-please-config.json
  sync_workflows
  git "${bot[@]}" commit --quiet -m "chore(release): set up ${branch} for hotfixes

Patch-only versioning (main keeps bumping a minor) and the current workflows
from main, so CI and the release build run for pull requests to this branch."
  git push --quiet origin "$branch"
  echo "Created ${branch} from ${tag}."
fi

# Retire every other release/* branch: only the live release can be hotfixed.
git ls-remote --heads origin 'refs/heads/release/*' | awk '{print $2}' | while read -r ref; do
  name="${ref#refs/heads/}"
  [[ "$name" == "$branch" ]] && continue
  echo "Deleting superseded ${name}."
  git push --quiet origin --delete "$name"
done
