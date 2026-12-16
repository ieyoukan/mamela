#!/usr/bin/env bash
# Exercise the updater against two local repositories. Git cannot use the network.
set -euo pipefail
cd "$(dirname "$0")/.."
tmp="$(mktemp -d)"
trap 'find "$tmp" -delete' EXIT
export GIT_CONFIG_GLOBAL="$tmp/gitconfig" GIT_CONFIG_SYSTEM=/dev/null GIT_ALLOW_PROTOCOL=file
export GIT_AUTHOR_NAME=test GIT_AUTHOR_EMAIL=test@example.invalid
export GIT_COMMITTER_NAME=test GIT_COMMITTER_EMAIL=test@example.invalid
mkdir -p "$tmp/site"/{.github,scripts,.agents/skills,.claude/skills}
cp scripts/emela-skills.mjs "$tmp/site/scripts"
cp .github/emela-skills.lock.json "$tmp/site/.github"
for name in emela-spec emela-implement emela-proposal; do
  cp -R ".agents/skills/$name" "$tmp/site/.agents/skills"
  cp -P ".claude/skills/$name" "$tmp/site/.claude/skills"
  repo=emela
  if [[ "$name" == emela-proposal ]]; then repo=spec; fi
  mkdir -p "$tmp/$repo/.agents/skills"
  cp -R ".agents/skills/$name" "$tmp/$repo/.agents/skills"
done
cd "$tmp"
git config --global "url.file://$PWD/.insteadOf" https://github.com/emela-lang/
for repo in emela spec; do
  git init -qb main "$repo.git"
  mv "$repo/.agents" "$repo.git/"
  git -C "$repo.git" add .agents
  git -C "$repo.git" commit -qm initial
done

sync_skills() { node site/scripts/emela-skills.mjs "$@"; }
refuse() {
  if sync_skills --update >log 2>&1; then
    echo "unexpectedly accepted: $1" >&2
    exit 1
  fi
  grep -Fq "$1" log || { cat log >&2; exit 1; }
}
lock=site/.github/emela-skills.lock.json
file=.agents/skills/emela-spec/SKILL.md
proposal=.agents/skills/emela-proposal/SKILL.md
cp "$lock" original
sync_skills --update
cmp original "$lock"

# Even if the first repository changed, a link in the second must prevent all updates.
echo 'New instructions' >> "emela.git/$file"
git -C emela.git commit -qam change
mv "spec.git/$proposal" saved
ln -s /dev/null "spec.git/$proposal"
git -C spec.git commit -qam link
refuse 'expected only a regular SKILL.md'
cmp original "$lock"
sync_skills --check
mv -f saved "spec.git/$proposal"
echo 'New process' >> "spec.git/$proposal"
git -C spec.git commit -qam fix
sync_skills --update
cmp "emela.git/$file" "site/$file"
cmp "spec.git/$proposal" "site/$proposal"
cp "$lock" updated
sync_skills --update
cmp updated "$lock"
echo 'Local change' >> "site/$file"
refuse 'differs from'
grep -q 'Local change' "site/$file"
