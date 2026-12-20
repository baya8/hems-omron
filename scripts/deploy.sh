#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "${SCRIPT_DIR}/.." && pwd)"
ENV_FILE="${REPO_ROOT}/.env.deploy"

PRUNE=false
DRY_RUN=false

usage() {
  cat <<'EOF'
Usage: scripts/deploy.sh [OPTIONS]

Options:
  --prune     デプロイ後に docker image prune -f を実行する
  --dry-run   ファイル転送やコンテナ再起動を行わず、設定確認とSSH疎通確認のみ実行する
  -h, --help  このヘルプを表示する
EOF
}

while [[ $# -gt 0 ]]; do
  case "$1" in
    --prune)
      PRUNE=true
      shift
      ;;
    --dry-run)
      DRY_RUN=true
      shift
      ;;
    -h|--help)
      usage
      exit 0
      ;;
    *)
      echo "Error: Unknown option: $1" >&2
      usage >&2
      exit 1
      ;;
  esac
done

if [[ ! -f "${ENV_FILE}" ]]; then
  echo "Error: ${ENV_FILE} が見つかりません。.env.deploy.example をコピーして作成してください。" >&2
  exit 1
fi

set -a
# shellcheck disable=SC1090
source "${ENV_FILE}"
set +a

required_vars=(
  DEPLOY_HOST
  DEPLOY_USER
  DEPLOY_PORT
  DEPLOY_SSH_KEY
  DEPLOY_REMOTE_DIR
)

for var in "${required_vars[@]}"; do
  if [[ -z "${!var:-}" ]]; then
    echo "Error: 必須変数 ${var} が .env.deploy に設定されていません。" >&2
    exit 1
  fi
done

SSH_KEY_PATH="${DEPLOY_SSH_KEY/#\~/$HOME}"
if [[ ! -f "${SSH_KEY_PATH}" ]]; then
  echo "Error: SSH秘密鍵が見つかりません: ${SSH_KEY_PATH}" >&2
  exit 1
fi

COMPOSE_FILE_LOCAL="${COMPOSE_FILE_LOCAL:-docker/compose.yml}"
COMPOSE_FILE_REMOTE="${COMPOSE_FILE_REMOTE:-compose.yml}"
LOCAL_COMPOSE_PATH="${REPO_ROOT}/${COMPOSE_FILE_LOCAL}"

if [[ ! -f "${LOCAL_COMPOSE_PATH}" ]]; then
  echo "Error: 転送対象の Compose ファイルが見つかりません: ${LOCAL_COMPOSE_PATH}" >&2
  exit 1
fi

SSH_OPTS=(
  -p "${DEPLOY_PORT}"
  -i "${SSH_KEY_PATH}"
  -o BatchMode=yes
  -o ConnectTimeout=10
)

SCP_OPTS=(
  -O
  -P "${DEPLOY_PORT}"
  -i "${SSH_KEY_PATH}"
  -o BatchMode=yes
  -o ConnectTimeout=10
)

REMOTE_TARGET="${DEPLOY_USER}@${DEPLOY_HOST}"
REMOTE_COMPOSE_PATH="${DEPLOY_REMOTE_DIR}/${COMPOSE_FILE_REMOTE}"

REMOTE_CMDS=(
  "export PATH=\"\$PATH:/usr/local/bin\""
  "cd \"${DEPLOY_REMOTE_DIR}\""
  "docker compose pull"
  "docker compose up -d"
  "docker compose ps"
)

if [[ "${PRUNE}" == "true" ]]; then
  REMOTE_CMDS+=("docker image prune -f")
fi

REMOTE_SCRIPT=""
for cmd in "${REMOTE_CMDS[@]}"; do
  if [[ -z "${REMOTE_SCRIPT}" ]]; then
    REMOTE_SCRIPT="${cmd}"
  else
    REMOTE_SCRIPT="${REMOTE_SCRIPT} && ${cmd}"
  fi
done

if [[ "${DRY_RUN}" == "true" ]]; then
  echo "[DRY-RUN] 設定検証に成功しました。"
  echo "[DRY-RUN] 転送予定: ${COMPOSE_FILE_LOCAL} -> ${REMOTE_TARGET}:${REMOTE_COMPOSE_PATH}"
  echo "[DRY-RUN] 実行予定コマンド:"
  for cmd in "${REMOTE_CMDS[@]}"; do
    echo "  - ${cmd}"
  done
  echo "[DRY-RUN] SSH接続テストを実行します（コンテナ操作は行いません）..."
  ssh "${SSH_OPTS[@]}" "${REMOTE_TARGET}" \
    "export PATH=\"\$PATH:/usr/local/bin\" && test -d \"${DEPLOY_REMOTE_DIR}\" && echo \"[OK] SSH接続・ディレクトリ確認成功: ${DEPLOY_REMOTE_DIR}\""
  exit 0
fi

echo "==> Syncing ${COMPOSE_FILE_LOCAL} to ${REMOTE_TARGET}:${REMOTE_COMPOSE_PATH}"
scp "${SCP_OPTS[@]}" "${LOCAL_COMPOSE_PATH}" "${REMOTE_TARGET}:${REMOTE_COMPOSE_PATH}"

echo "==> Deploying on ${REMOTE_TARGET} (${DEPLOY_REMOTE_DIR})"
ssh "${SSH_OPTS[@]}" "${REMOTE_TARGET}" "${REMOTE_SCRIPT}"

echo "==> Deploy completed."
