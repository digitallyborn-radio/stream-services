#!/usr/bin/env bash
set -euo pipefail

# Does the actual deployment work: checkout the new revision into the work
# tree, then bring up the Docker Compose stack. Called by post-receive.sh,
# but safe to run by hand too (e.g. `deploy/update.sh` after a manual `git pull`).

REPO_DIR="${REPO_DIR:-/srv/git/stream-services.git}"
WORK_TREE="${WORK_TREE:-/srv/docker-stacks/stream-services}"
DEPLOY_BRANCH="${DEPLOY_BRANCH:-main}"
COMPOSE_PROJECT_NAME="${COMPOSE_PROJECT_NAME:-stream-services}"
PULL_IMAGES="${PULL_IMAGES:-1}"

log() {
  printf '[%s] %s\n' "$(date '+%Y-%m-%d %H:%M:%S')" "$*"
}

fail() {
  log "ERROR: $*"
  exit 1
}

require_command() {
  command -v "$1" >/dev/null 2>&1 || fail "Missing required command: $1"
}

resolve_compose_file() {
  if [ -n "${COMPOSE_FILE:-}" ]; then
    printf '%s\n' "$COMPOSE_FILE"
    return 0
  fi

  if [ -f "$WORK_TREE/compose.yaml" ]; then
    printf '%s\n' "$WORK_TREE/compose.yaml"
    return 0
  fi

  if [ -f "$WORK_TREE/docker-compose.yml" ]; then
    printf '%s\n' "$WORK_TREE/docker-compose.yml"
    return 0
  fi

  return 1
}

require_command git
require_command docker

[ -d "$REPO_DIR" ] || fail "Bare repository not found: $REPO_DIR"
mkdir -p "$WORK_TREE"

log "Checking out branch $DEPLOY_BRANCH into $WORK_TREE"
git --git-dir="$REPO_DIR" rev-parse --verify "$DEPLOY_BRANCH^{commit}" >/dev/null
git --git-dir="$REPO_DIR" --work-tree="$WORK_TREE" checkout -f "$DEPLOY_BRANCH"

if git --git-dir="$REPO_DIR" config --get-regexp '^submodule\.' >/dev/null 2>&1; then
  log "Updating submodules"
  git --git-dir="$REPO_DIR" --work-tree="$WORK_TREE" submodule update --init --recursive
fi

if ! COMPOSE_FILE="$(resolve_compose_file)"; then
  log "No compose file found in $WORK_TREE; checkout done, skipping stack deploy"
  exit 0
fi

log "Validating Docker Compose configuration"
(
  cd "$WORK_TREE"
  docker compose -f "$COMPOSE_FILE" --project-name "$COMPOSE_PROJECT_NAME" config >/dev/null

  if [ "$PULL_IMAGES" = "1" ]; then
    log "Pulling updated images"
    docker compose -f "$COMPOSE_FILE" --project-name "$COMPOSE_PROJECT_NAME" pull --ignore-buildable
  fi

  log "Starting updated stack"
  docker compose -f "$COMPOSE_FILE" --project-name "$COMPOSE_PROJECT_NAME" up -d --build --remove-orphans
)

log "Deployment completed successfully"
