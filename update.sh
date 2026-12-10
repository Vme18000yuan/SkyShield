#!/bin/sh
set -eu
project_dir="$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)"
native=0
explicit_mode=0
previous=
for argument in "$@"; do
  case "$argument" in
    -h|--help)
      printf '%s\n' 'Usage: sh update.sh [upgrade|status|acknowledge-recovery] [--mode local|docker] [--confirm]' \
        'Run source/local updates in the original Git checkout. Portable Docker updates can use this file alone.'
      exit 0 ;;
    --mode=*) explicit_mode=1 ;;
  esac
  if [ "$previous" = --mode ]; then explicit_mode=1; fi
  if [ "$argument" = --mode=local ]; then native=1; fi
  if [ "$previous" = --mode ] && [ "$argument" = local ]; then native=1; fi
  previous=$argument
done
portable=
if [ "$native" = 0 ] && command -v docker >/dev/null 2>&1; then
  ids=$(docker ps --all --quiet --filter label=com.docker.compose.project=tianqiong --filter label=com.docker.compose.service=server 2>/dev/null) || ids=
  case "$ids" in
    ''|*'
'*) ;;
    *) portable=$(docker inspect --format '{{index .Config.Labels "org.skyshield.deployment"}}' "$ids") ;;
  esac
fi
if [ "$portable" = portable ] && [ "$explicit_mode" = 0 ] && [ -f "${SKYSHIELD_LOCAL_DATA_DIR:-$project_dir/.local/dev-runtime}/postgres/data/PG_VERSION" ]; then
  echo 'Both local and portable Docker deployments exist; specify --mode local or --mode docker.' >&2
  exit 1
fi
if [ "$portable" != portable ]; then
  if [ ! -f "$project_dir/scripts/system-update.py" ]; then
    echo 'No portable Docker deployment found. For source/local deployments, run update.sh in the original Git checkout.' >&2
    exit 1
  fi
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
  read -r answer
  case "$answer" in y|Y|yes|YES) set -- "$@" --confirm ;; *) echo 'Cancelled.'; exit 0 ;; esac
fi
# Only the maintenance helper follows latest. Application images are resolved
# from the official release and pinned to their verified immutable digests.
image="${SKYSHIELD_BOOTSTRAP_IMAGE:-docker.io/solder110/skyshield-bootstrap:latest}"
if [ "$pull" = always ] || ! docker image inspect "$image" >/dev/null 2>&1; then
  printf 'Checking the update helper image; cached layers will be reused.\n' >&2
  docker pull --quiet "$image"
fi
exec docker run --rm --interactive --network host --pull never \
  --mount type=bind,source=/var/run/docker.sock,target=/var/run/docker.sock \
  --mount type=volume,source=tianqiong_update_state,target=/var/lib/skyshield-update \
  --env HTTP_PROXY --env HTTPS_PROXY --env ALL_PROXY --env NO_PROXY \
  --entrypoint python3 \
  "$image" \
  /usr/local/lib/skyshield/scripts/portable-update.py "$@"
