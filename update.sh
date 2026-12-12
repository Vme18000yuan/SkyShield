#!/bin/sh
set -eu
project_dir="$(CDPATH='' cd -- "$(dirname -- "$0")" && pwd)"

detect_term_width() {
  w=""
  if [ -t 2 ] && command -v stty >/dev/null 2>&1; then
    w=$(stty size </dev/tty 2>/dev/null | awk '{print $2}' || true)
  fi
  if [ -z "$w" ] && [ -t 2 ] && command -v tput >/dev/null 2>&1; then
    w=$(tput cols 2>/dev/null || true)
  fi
  if [ -z "$w" ]; then
    w="${COLUMNS:-100}"
  fi
  case "$w" in ''|*[!0-9]*) w=100 ;; esac
  if [ "$w" -lt 40 ] 2>/dev/null || [ "$w" -gt 240 ] 2>/dev/null; then w=100; fi
  printf '%s' "$w"
}

detect_landlock_fallback() {
  if [ -n "${SKYSHIELD_AI_SANDBOX_FALLBACK:-}" ]; then
    printf '%s' "$SKYSHIELD_AI_SANDBOX_FALLBACK"
    return
  fi
  if [ -r /sys/kernel/security/lsm ]; then
    if ! grep -qw landlock /sys/kernel/security/lsm 2>/dev/null; then
      printf 'compat'
      return
    fi
  fi
  printf ''
}

native=0
explicit_mode=0
explicit_docker=0
previous=
for argument in "$@"; do
  case "$argument" in
    -h|--help)
      printf '%s\n' \
        'Usage: sh update.sh [upgrade|status|acknowledge-recovery] [--mode local|docker] [--confirm] [--with-firmware|--without-firmware]' \
        'Run source/local updates in the original Git checkout. Portable Docker updates can use this file alone.'
      exit 0 ;;
    --mode=*) explicit_mode=1 ;;
  esac
  if [ "$previous" = --mode ]; then explicit_mode=1; fi
  if [ "$argument" = --mode=local ]; then native=1; fi
  if [ "$previous" = --mode ] && [ "$argument" = local ]; then native=1; fi
  if [ "$argument" = --mode=docker ]; then explicit_docker=1; fi
  if [ "$previous" = --mode ] && [ "$argument" = docker ]; then explicit_docker=1; fi
  previous=$argument
done

progress="${SKYSHIELD_PULL_PROGRESS:-auto}"
if [ "$progress" = auto ]; then
  if [ -t 2 ] && [ "${TERM:-dumb}" != dumb ]; then progress='tty'; else progress=plain; fi
fi
term_width=$(detect_term_width)
landlock_fallback=$(detect_landlock_fallback)
docker_sock="${SKYSHIELD_DOCKER_SOCK:-/var/run/docker.sock}"

portable=
docker_ready=0
if [ "$native" = 0 ] && command -v docker >/dev/null 2>&1; then
  docker_ver_out=$(docker --version 2>&1 || true)
  case "$docker_ver_out" in
    *[Pp]odman*)
      if [ "$explicit_docker" = 1 ] || [ ! -f "$project_dir/scripts/system-update.py" ]; then
        printf 'Error: Podman CLI shim detected (%s). SkyShield Docker updates require Docker Engine.\n' "$docker_ver_out" >&2
        exit 1
      fi
      ;;
    *)
      if docker info >/dev/null 2>&1; then
        docker_ready=1
      else
        err_info=$(docker info 2>&1 || true)
        case "$err_info" in
          *[Pp]ermission\ denied*)
            printf 'Error: Permission denied accessing Docker daemon (%s).\n' "$docker_sock" >&2
            printf 'Run with sudo (e.g. sudo ./update.sh --mode docker) or add your user to the docker group:\n' >&2
            printf '  sudo usermod -aG docker "%s" && newgrp docker\n' "\$USER" >&2
            exit 1
            ;;
          *)
            if [ "$explicit_docker" = 1 ] || [ ! -f "$project_dir/scripts/system-update.py" ]; then
              printf 'Error: Cannot connect to Docker daemon (%s).\n' "$docker_sock" >&2
              printf 'Ensure the Docker service is running: sudo systemctl enable --now docker\n' >&2
              exit 1
            fi
            ;;
        esac
      fi
      ;;
  esac
fi

if [ "$docker_ready" = 1 ]; then
  ids=$(docker ps --all --quiet --filter label=com.docker.compose.project=tianqiong --filter label=com.docker.compose.service=server 2>/dev/null) || ids=
  case "$ids" in
    ''|*'
'*) ;;
    *) portable=$(docker inspect --format '{{index .Config.Labels "org.skyshield.deployment"}}' "$ids" 2>/dev/null || true) ;;
  esac
  # Recovery fallback: if the server container was removed or duplicated mid-upgrade,
  # still detect the portable installation via its dedicated state/secrets volumes.
  if [ "$portable" != portable ]; then
    if docker volume inspect tianqiong_update_state >/dev/null 2>&1; then
      portable=portable
    elif [ ! -f "$project_dir/compose.tianqiong.yaml" ] && \
         docker volume inspect tianqiong_secrets >/dev/null 2>&1 && \
         docker volume inspect tianqiong_postgres_data >/dev/null 2>&1; then
      portable=portable
    fi
  fi
fi

if [ "$portable" = portable ] && [ "$explicit_mode" = 0 ] && [ -f "${SKYSHIELD_LOCAL_DATA_DIR:-$project_dir/.local/dev-runtime}/postgres/data/PG_VERSION" ]; then
  echo 'Both local and portable Docker deployments exist; specify --mode local or --mode docker.' >&2
  exit 1
fi
if [ "$portable" != portable ]; then
  if [ ! -f "$project_dir/scripts/system-update.py" ]; then
    if ! command -v docker >/dev/null 2>&1; then
      echo 'Error: docker command not found. Install Docker Engine or run update.sh in the original Git checkout.' >&2
    else
      echo 'No portable Docker deployment found. For source/local deployments, run update.sh in the original Git checkout.' >&2
    fi
    exit 1
  fi
  if ! command -v python3 >/dev/null 2>&1; then
    echo 'Error: python3 is required for source/local updates. Install python3 and retry.' >&2
    exit 1
  fi
  export SKYSHIELD_PULL_PROGRESS="$progress"
  export COLUMNS="$term_width"
  exec python3 -B "$project_dir/scripts/system-update.py" "$@"
fi

pull=always
confirmed=0
upgrade=1
for argument in "$@"; do
  case "$argument" in
    status|acknowledge-recovery) pull=missing; upgrade=0 ;;
    --confirm) confirmed=1 ;;
  esac
done
if [ "$upgrade" = 1 ] && [ "$confirmed" = 0 ]; then
  if [ ! -t 0 ]; then echo 'Use --confirm to authorize a non-interactive update.' >&2; exit 1; fi
  printf 'Update the portable deployment with a database backup and a brief service interruption? [y/N] '
  if read -r answer; then :; else answer=""; fi
  case "$answer" in y|Y|yes|YES|Yes) set -- "$@" --confirm ;; *) echo 'Cancelled.'; exit 0 ;; esac
fi

# Only the maintenance helper follows latest. Application images are resolved
# from the official release and pinned to their verified immutable digests.
pull_update_helper() {
  attempts=${SKYSHIELD_PULL_ATTEMPTS:-3}
  case "$attempts" in
    [1-9]|1[0-9]|20) ;;
    *) echo 'SKYSHIELD_PULL_ATTEMPTS must be an integer from 1 to 20.' >&2; return 2 ;;
  esac
  if [ "$progress" != tty ] && [ "$progress" != raw ]; then set -- --quiet "$@"; fi
  attempt=1
  while :; do
    if docker pull "$@"; then return 0; else pull_status=$?; fi
    case "$pull_status" in 130|143) return "$pull_status" ;; esac
    if [ "$attempt" -ge "$attempts" ]; then
      printf '维护镜像拉取失败，尚未开始升级。请检查 Docker 守护进程的代理和仓库连接。\n' >&2
      if [ -f "$project_dir/docker-proxy.sh" ]; then
        printf '运行 ./docker-proxy.sh status 查看当前镜像代理。\n' >&2
      fi
      return "$pull_status"
    fi
    attempt=$((attempt + 1))
    printf '维护镜像拉取失败，2 秒后重试（%s/%s）。\n' "$attempt" "$attempts" >&2
    sleep 2
  done
}

registry="${SKYSHIELD_IMAGE_REGISTRY:-docker.io/solder110}"
image="${SKYSHIELD_BOOTSTRAP_IMAGE:-${registry%/}/skyshield-bootstrap:latest}"
if [ "$pull" = always ] || ! docker image inspect "$image" >/dev/null 2>&1; then
  printf 'Checking the update helper image (%s); cached layers will be reused.\n' "$image" >&2
  pull_update_helper "$image"
fi
helper_digest=$(docker image inspect --format '{{index .RepoDigests 0}}' "$image" 2>/dev/null || true)
if [ -n "$helper_digest" ]; then
  printf 'Using update helper: %s\n' "$helper_digest" >&2
fi

eff_http_proxy="${HTTP_PROXY:-${http_proxy:-${SKYSHIELD_HTTP_PROXY:-}}}"
eff_https_proxy="${HTTPS_PROXY:-${https_proxy:-${SKYSHIELD_HTTPS_PROXY:-${eff_http_proxy}}}}"
eff_all_proxy="${ALL_PROXY:-${all_proxy:-}}"
eff_no_proxy="${NO_PROXY:-${no_proxy:-}}"

exec docker run --rm --interactive --network host --pull never \
  --security-opt label=disable \
  --mount "type=bind,source=${docker_sock},target=/var/run/docker.sock" \
  --mount type=volume,source=tianqiong_update_state,target=/var/lib/skyshield-update \
  --env HTTP_PROXY="$eff_http_proxy" \
  --env HTTPS_PROXY="$eff_https_proxy" \
  --env ALL_PROXY="$eff_all_proxy" \
  --env NO_PROXY="$eff_no_proxy" \
  --env http_proxy="$eff_http_proxy" \
  --env https_proxy="$eff_https_proxy" \
  --env all_proxy="$eff_all_proxy" \
  --env no_proxy="$eff_no_proxy" \
  --env SKYSHIELD_IMAGE_REGISTRY="${SKYSHIELD_IMAGE_REGISTRY:-}" \
  --env ENGINE_INSTALL_REGISTRY="${ENGINE_INSTALL_REGISTRY:-}" \
  --env SKYSHIELD_AI_SANDBOX_FALLBACK="$landlock_fallback" \
  --env SKYSHIELD_PREPULL_FIRMWARE="${SKYSHIELD_PREPULL_FIRMWARE:-}" \
  --env SKYSHIELD_PULL_PROGRESS="$progress" \
  --env SKYSHIELD_PULL_CONCURRENCY="${SKYSHIELD_PULL_CONCURRENCY:-2}" \
  --env SKYSHIELD_PULL_IDLE_TIMEOUT="${SKYSHIELD_PULL_IDLE_TIMEOUT:-300}" \
  --env SKYSHIELD_PULL_ATTEMPTS="${SKYSHIELD_PULL_ATTEMPTS:-3}" \
  --env SKYSHIELD_PULL_BACKEND="${SKYSHIELD_PULL_BACKEND:-auto}" \
  --env COLUMNS="$term_width" \
  --entrypoint python3 \
  "$image" \
  /usr/local/lib/skyshield/scripts/portable-update.py "$@"
