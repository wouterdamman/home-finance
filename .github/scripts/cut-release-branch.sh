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
# The branch gets one extra commit that switches release-please to
# `always-bump-patch`, because main's config bumps a minor every week.
#
# Idempotent: if the branch already exists it is left alone (it may already hold
# hotfix commits), and only the retirement of other release/* branches runs.
#
# Runs against `origin`; the caller is responsible for push credentials
# (CI passes a GitHub App token through actions/checkout).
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

git fetch --quiet --tags origin
git rev-parse --verify --quiet "refs/tags/${tag}^{commit}" >/dev/null \
  || { echo "Tag ${tag} not found." >&2; exit 1; }

if git ls-remote --exit-code --heads origin "$branch" >/dev/null 2>&1; then
  echo "${branch} already exists; leaving it untouched."
else
  git checkout --quiet -B "$branch" "refs/tags/${tag}"
  tmp="$(mktemp)"
  jq '.versioning = "always-bump-patch"' release-please-config.json > "$tmp"
  mv "$tmp" release-please-config.json
  git add release-please-config.json
  git -c user.name="home-finance-release[bot]" \
      -c user.email="home-finance-release[bot]@users.noreply.github.com" \
      commit --quiet -m "chore(release): patch-only versioning for ${branch}

Hotfixes on this branch are patch releases; main keeps bumping a minor."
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
