#!/usr/bin/env bash
set -euo pipefail

# Thin git hook: decides WHETHER to deploy, then hands off to update.sh
# which decides HOW to deploy. Lives in the work tree (version-controlled)
# and is symlinked from the bare repo's hooks/post-receive.

TARGET_REF="${TARGET_REF:-refs/heads/main}"
REPO_DIR="${REPO_DIR:-/srv/git/stream-services.git}"
WORK_TREE="${WORK_TREE:-/srv/docker-stacks/stream-services}"
DEPLOY_SCRIPT="${DEPLOY_SCRIPT:-$WORK_TREE/deploy/update.sh}"

log() {
  printf '[%s] %s\n' "$(date '+%Y-%m-%d %H:%M:%S')" "$*"
}

branch_updated=0

while read -r oldrev newrev refname; do
  if [ "$refname" != "$TARGET_REF" ]; then
    continue
  fi

  if [ "$newrev" = "0000000000000000000000000000000000000000" ]; then
    log "Skipping deploy for deleted ref $refname"
    exit 0
  fi

  branch_updated=1
done

if [ "$branch_updated" -ne 1 ]; then
  log "No updates for $TARGET_REF; skipping deploy"
  exit 0
fi

[ -x "$DEPLOY_SCRIPT" ] || {
  log "Deploy script not found or not executable: $DEPLOY_SCRIPT"
  exit 1
}

log "Running deployment for ${TARGET_REF#refs/heads/}"
REPO_DIR="$REPO_DIR" WORK_TREE="$WORK_TREE" DEPLOY_BRANCH="${TARGET_REF#refs/heads/}" "$DEPLOY_SCRIPT"
