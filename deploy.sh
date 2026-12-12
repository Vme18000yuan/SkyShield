#!/bin/sh
set -eu

# SkyShield standalone portable Docker deployer.
# Works across Ubuntu, Debian, Kali, CentOS, RHEL, Rocky, AlmaLinux, Fedora, etc.
# Sends itself into the bootstrap image so updates and progress improvements
# work immediately without requiring host Python, Compose plugin, or OpenSSL.

detect_distro_family() {
  if [ -r /etc/os-release ]; then
    # shellcheck disable=SC1091
    . /etc/os-release 2>/dev/null || true
    case "${ID:-} ${ID_LIKE:-}" in
      *centos*|*rhel*|*rocky*|*almalinux*|*fedora*|*ol*) echo rhel; return ;;
      *kali*|*debian*|*ubuntu*) echo debian; return ;;
      *suse*|*opensuse*) echo suse; return ;;
    esac
  fi
  echo linux
}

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

desktop_proxy_url() {
  proxy_host=$(gsettings get "org.gnome.system.proxy.$1" host 2>/dev/null | tr -d "'" || true)
  proxy_port=$(gsettings get "org.gnome.system.proxy.$1" port 2>/dev/null || true)
  case "$proxy_host" in ''|*[!A-Za-z0-9.:-]*) return ;; esac
  case "$proxy_port" in ''|*[!0-9]*) return ;; esac
  if ! [ "$proxy_port" -ge 1 ] 2>/dev/null || ! [ "$proxy_port" -le 65535 ] 2>/dev/null; then return; fi
  case "$proxy_host" in *:*) proxy_host="[$proxy_host]" ;; esac
  printf 'http://%s:%s' "$proxy_host" "$proxy_port"
}

resolve_deployment_proxy() {
  deployment_http_proxy=${SKYSHIELD_HTTP_PROXY-${HTTP_PROXY-${http_proxy-}}}
  deployment_https_proxy=${SKYSHIELD_HTTPS_PROXY-${HTTPS_PROXY-${https_proxy-}}}
  deployment_proxy_configured=0
  proxy_autodetect=0
  case "${1:-up}" in up|--with-firmware|config) proxy_autodetect=1 ;; esac
  if [ -n "${SKYSHIELD_HTTP_PROXY+x}${SKYSHIELD_HTTPS_PROXY+x}${HTTP_PROXY+x}${HTTPS_PROXY+x}${http_proxy+x}${https_proxy+x}" ]; then
    deployment_proxy_configured=1
  elif [ "$proxy_autodetect" = 1 ] && [ "${SKYSHIELD_AUTO_PROXY:-1}" != 0 ] && command -v gsettings >/dev/null 2>&1 &&
       [ "$(gsettings get org.gnome.system.proxy mode 2>/dev/null || true)" = "'manual'" ] &&
       [ "$(gsettings get org.gnome.system.proxy.http use-authentication 2>/dev/null || true)" = false ]; then
    deployment_http_proxy=$(desktop_proxy_url http)
    deployment_https_proxy=$(desktop_proxy_url https)
    if [ -n "$deployment_http_proxy$deployment_https_proxy" ]; then
      deployment_proxy_configured=1
      printf 'Notice: Using the desktop proxy for deployment initialization.\n' >&2
    fi
  fi
}

if [ "${SKYSHIELD_RELEASE_RUNTIME:-0}" != 1 ]; then
  registry="${SKYSHIELD_IMAGE_REGISTRY:-docker.io/solder110}"
  tag="${SKYSHIELD_IMAGE_TAG:-v0.1.4}"
  image="${SKYSHIELD_BOOTSTRAP_IMAGE:-${registry}/skyshield-bootstrap:${tag}}"
  docker_sock="${SKYSHIELD_DOCKER_SOCK:-/var/run/docker.sock}"
  distro=$(detect_distro_family)

  if ! command -v docker >/dev/null 2>&1; then
    printf 'Error: docker command not found.\n' >&2
    case "$distro" in
      rhel)
        printf 'Install Docker Engine on CentOS/RHEL/Rocky/AlmaLinux:\n' >&2
        printf '  sudo dnf install -y dnf-plugins-core\n' >&2
        printf '  sudo dnf config-manager --add-repo https://download.docker.com/linux/centos/docker-ce.repo\n' >&2
        printf '  sudo dnf install -y docker-ce docker-ce-cli containerd.io && sudo systemctl enable --now docker\n' >&2
        ;;
      *)
        printf 'Install Docker Engine (Ubuntu/Debian/Kali):\n' >&2
        printf '  curl -fsSL https://get.docker.com | sudo sh && sudo systemctl enable --now docker\n' >&2
        ;;
    esac
    exit 1
  fi

  docker_ver_out=$(docker --version 2>&1 || true)
  case "$docker_ver_out" in
    *[Pp]odman*)
      printf 'Error: Podman CLI shim detected (%s). SkyShield requires Docker Engine.\n' "$docker_ver_out" >&2
      exit 1
      ;;
  esac

  if ! docker info >/dev/null 2>&1; then
    err_info=$(docker info 2>&1 || true)
    case "$err_info" in
      *[Pp]ermission\ denied*)
        printf 'Error: Permission denied accessing Docker daemon (%s).\n' "$docker_sock" >&2
        printf 'Run with sudo (e.g. sudo PUBLIC_HOST=... ./deploy.sh) or add your user to the docker group:\n' >&2
        printf '  sudo usermod -aG docker "$USER" && newgrp docker\n' >&2
        ;;
      *)
        printf 'Error: Cannot connect to Docker daemon (%s).\n' "$docker_sock" >&2
        printf 'Ensure the Docker service is running: sudo systemctl enable --now docker\n' >&2
        ;;
    esac
    exit 1
  fi

  progress="${SKYSHIELD_PULL_PROGRESS:-auto}"
  if [ "$progress" = auto ]; then
    if [ -t 2 ] && [ "${TERM:-dumb}" != dumb ]; then progress=tty; else progress=plain; fi
  fi
  term_width=$(detect_term_width)
  landlock_fallback=$(detect_landlock_fallback)
  if [ "$landlock_fallback" = compat ]; then
    printf 'Notice: Host kernel does not expose Landlock LSM (common on CentOS/RHEL/Rocky 8/9); enabling AI sandbox compat mode.\n' >&2
  fi

  if [ "$#" -eq 0 ]; then set -- up; fi
  resolve_deployment_proxy "$1"
  has_update_state=0
  if docker volume inspect tianqiong_update_state >/dev/null 2>&1; then
    has_update_state=1
  fi
  fw_image="${registry}/skyshield-firmware-worker:${tag}"
  if [ "$has_update_state" = 1 ]; then
    existing_srv=$(docker ps --all --quiet --filter label=com.docker.compose.project=tianqiong --filter label=com.docker.compose.service=server 2>/dev/null | head -n 1 || true)
    if [ -n "$existing_srv" ]; then
      existing_fw=$(docker inspect --format '{{range .Config.Env}}{{println .}}{{end}}' "$existing_srv" 2>/dev/null | sed -n 's/^SKYSHIELD_FIRMWARE_WORKER_IMAGE=//p' | head -n 1 || true)
      if [ -n "$existing_fw" ]; then fw_image="$existing_fw"; fi
    fi
  fi
  prepull_firmware=""
  if [ -n "${SKYSHIELD_PREPULL_FIRMWARE+x}" ] && [ -n "${SKYSHIELD_PREPULL_FIRMWARE}" ]; then
    prepull_firmware="$SKYSHIELD_PREPULL_FIRMWARE"
  fi
  for arg in "$@"; do
    case "$arg" in
      --with-firmware) prepull_firmware=1 ;;
      --without-firmware) prepull_firmware=0 ;;
    esac
  done
  if [ -z "$prepull_firmware" ]; then
    prepull_firmware=0
    case "${1:-}" in
      up|pull)
        if [ "$has_update_state" = 0 ] && [ "${SKYSHIELD_NONINTERACTIVE:-0}" != 1 ] && [ -z "${CI:-}" ] && \
           { { [ -t 0 ] && [ -t 2 ]; } || [ "${SKYSHIELD_FORCE_PROMPT:-0}" = 1 ]; }; then
          if ! docker image inspect "$fw_image" >/dev/null 2>&1; then
            host_major=$(docker version --format '{{.Server.Version}}' 2>/dev/null || true)
            host_major=${host_major%%.*}
            case "$host_major" in
              ''|*[!0-9]*) host_major=26 ;;
            esac
            if [ "$host_major" -ge 26 ]; then
              printf '是否同时预下载固件安全分析镜像（体积较大，跳过可显著加快首次部署）？[y/N]: ' >&2
              if read -r fw_reply; then :; else fw_reply=""; fi
              case "$fw_reply" in
                y|Y|yes|YES|Yes)
                  prepull_firmware=1
                  printf '已选择：本次一并下载固件安全分析镜像。\n' >&2
                  ;;
                *)
                  prepull_firmware=0
                  printf '已选择：跳过固件安全分析镜像（后续随时可运行 ./deploy.sh pull-firmware 按需下载）。\n' >&2
                  ;;
              esac
            fi
          fi
        fi
        ;;
    esac
  fi

  if ! docker image inspect "$image" >/dev/null 2>&1; then
    printf '[1/3] Downloading deployment helper (%s); cached layers will be reused.\n' "$image" >&2
    if [ "$progress" = tty ] || [ "$progress" = raw ]; then
      docker pull "$image"
    else
      docker pull --quiet "$image"
    fi
  fi

  docker_run_bootstrap() {
    if [ "$has_update_state" = 1 ]; then
      exec docker run --rm --interactive \
        --security-opt label=disable \
        --mount "type=bind,source=${docker_sock},target=/var/run/docker.sock" \
        --mount type=volume,source=tianqiong_deploy_logs,target=/var/lib/skyshield-deploy \
        --mount type=volume,source=tianqiong_update_state,target=/var/lib/skyshield-update,readonly \
        "$@" < "$0"
    else
      exec docker run --rm --interactive \
        --security-opt label=disable \
        --mount "type=bind,source=${docker_sock},target=/var/run/docker.sock" \
        --mount type=volume,source=tianqiong_deploy_logs,target=/var/lib/skyshield-deploy \
        "$@" < "$0"
    fi
  }

  docker_run_bootstrap \
    --env SKYSHIELD_RELEASE_RUNTIME=1 \
    --env PUBLIC_HOST="${PUBLIC_HOST:-localhost}" \
    --env PUBLIC_PORT="${PUBLIC_PORT:-8443}" \
    --env SKYSHIELD_HTTP_PROXY="$deployment_http_proxy" \
    --env SKYSHIELD_HTTPS_PROXY="$deployment_https_proxy" \
    --env SKYSHIELD_PROXY_CONFIGURED="$deployment_proxy_configured" \
    --env OAST_PUBLIC_URL="${OAST_PUBLIC_URL:-}" \
    --env SKYSHIELD_IMAGE_REGISTRY="$registry" \
    --env SKYSHIELD_IMAGE_TAG="$tag" \
    --env ENGINE_INSTALL_REGISTRY="${ENGINE_INSTALL_REGISTRY:-docker.io}" \
    --env SKYSHIELD_AI_SANDBOX_FALLBACK="$landlock_fallback" \
    --env SKYSHIELD_HOST_DISTRO="$distro" \
    --env SKYSHIELD_PREPULL_FIRMWARE="$prepull_firmware" \
    --env SKYSHIELD_PULL_CONCURRENCY="${SKYSHIELD_PULL_CONCURRENCY:-2}" \
    --env SKYSHIELD_PULL_IDLE_TIMEOUT="${SKYSHIELD_PULL_IDLE_TIMEOUT:-300}" \
    --env SKYSHIELD_PULL_ATTEMPTS="${SKYSHIELD_PULL_ATTEMPTS:-3}" \
    --env SKYSHIELD_PULL_PROGRESS="$progress" \
    --env SKYSHIELD_PULL_BACKEND="${SKYSHIELD_PULL_BACKEND:-auto}" \
    --env SKYSHIELD_IGNORE_UPDATER_STATE="${SKYSHIELD_IGNORE_UPDATER_STATE:-0}" \
    --env COLUMNS="$term_width" \
    --entrypoint /bin/sh "$image" -s -- "$@"
fi

compose_file=/usr/local/share/skyshield/compose.release.yaml
runtime_proxy_overlay=
bootstrap_network_file=
update_state_dir="${SKYSHIELD_UPDATE_STATE_DIR:-/var/lib/skyshield-update}"
updater_runtime_compose="$update_state_dir/source/.local/updater/compose.runtime.json"
updater_installed_json="$update_state_dir/source/.local/updater/installed.json"
managed_by_updater=0

prepare_compose_file() {
  if [ "${SKYSHIELD_IGNORE_UPDATER_STATE:-0}" != 1 ] && [ -f "$updater_runtime_compose" ] && [ ! -L "$updater_runtime_compose" ]; then
    compose_file="$updater_runtime_compose"
    managed_by_updater=1
    return
  fi
  if [ -n "${SKYSHIELD_IMAGE_REGISTRY:-}" ] && [ "${SKYSHIELD_IMAGE_REGISTRY}" != "docker.io/solder110" ]; then
    case "$SKYSHIELD_IMAGE_REGISTRY" in
      *[!A-Za-z0-9._:/-]*)
        echo 'SKYSHIELD_IMAGE_REGISTRY contains unsupported characters.' >&2
        exit 2
        ;;
    esac
    if [ -f "$compose_file" ]; then
      patched="/tmp/skyshield-compose-release.yaml"
      sed "s|docker.io/solder110/|${SKYSHIELD_IMAGE_REGISTRY%/}/|g" "$compose_file" > "$patched"
      compose_file="$patched"
    fi
  fi
}

read_installed_version() {
  if [ "$managed_by_updater" = 1 ] && [ -f "$updater_installed_json" ] && command -v python3 >/dev/null 2>&1; then
    ver=$(python3 -c 'import json,sys; d=json.load(open(sys.argv[1])); v=d.get("version",""); print(("v"+v) if v and not v.startswith("v") else v)' "$updater_installed_json" 2>/dev/null || true)
    if [ -n "$ver" ]; then
      printf '%s' "$ver"
      return
    fi
  fi
  printf '%s' "${SKYSHIELD_IMAGE_TAG:-v0.1.4}"
}

read_runtime_endpoint() {
  if [ "$managed_by_updater" = 1 ] && [ -f "$updater_runtime_compose" ] && command -v python3 >/dev/null 2>&1; then
    ep=$(python3 -c 'import json,sys; env=json.load(open(sys.argv[1])).get("services",{}).get("server",{}).get("environment",{}); print((env.get("PUBLIC_HOST") or "localhost") + ":" + str(env.get("PUBLIC_PORT") or "8443"))' "$updater_runtime_compose" 2>/dev/null || true)
    if [ -n "$ep" ]; then
      printf '%s' "$ep"
      return
    fi
  fi
  printf '%s:%s' "${PUBLIC_HOST:-localhost}" "${PUBLIC_PORT:-8443}"
}

compose() {
  if [ -n "$runtime_proxy_overlay" ]; then
    set -- -f "$runtime_proxy_overlay" "$@"
  fi
  docker compose --project-name tianqiong -f "$compose_file" "$@" </dev/null
}

prepare_runtime_proxy_policy() {
  # The launcher also fixes Compose files shipped in cached bootstrap images
  # and saved by older updaters. Only bootstrap needs the deployment proxy.
  runtime_services=$(compose --profile '*' config --services)
  [ -n "$runtime_services" ] || { echo 'Could not resolve deployment services.' >&2; return 1; }
  umask 077
  runtime_proxy_overlay=$(mktemp /tmp/skyshield-runtime-direct.XXXXXX)
  {
    printf 'services:\n'
    for runtime_service in $runtime_services; do
      [ "$runtime_service" = bootstrap ] && continue
      printf '  "%s":\n    environment:\n' "$runtime_service"
      for proxy_key in HTTP_PROXY HTTPS_PROXY ALL_PROXY NO_PROXY http_proxy https_proxy all_proxy no_proxy; do
        printf '      %s: ""\n' "$proxy_key"
      done
    done
    if [ "${SKYSHIELD_PROXY_CONFIGURED:-0}" = 1 ]; then
      # Compose interpolates values, so proxy credentials are never shell code.
      cat <<'SKYSHIELD_INIT_PROXY_YAML'
  bootstrap:
    environment:
      HTTP_PROXY: ${SKYSHIELD_HTTP_PROXY:-}
      HTTPS_PROXY: ${SKYSHIELD_HTTPS_PROXY:-${SKYSHIELD_HTTP_PROXY:-}}
SKYSHIELD_INIT_PROXY_YAML
    fi
  } > "$runtime_proxy_overlay"
}

prepare_bootstrap_network() {
  bootstrap_network_file=$(mktemp /tmp/skyshield-bootstrap-network.XXXXXX) || return
  compose --profile '*' config --format json > "$bootstrap_network_file" || return
  bootstrap_local_proxy=$(python3 - "$bootstrap_network_file" <<'SKYSHIELD_PROXY_NETWORK_PY'
import ipaddress, json, sys, urllib.parse
env = json.load(open(sys.argv[1]))['services']['bootstrap'].get('environment', {})
local = False
for key in ('HTTP_PROXY', 'HTTPS_PROXY', 'ALL_PROXY', 'http_proxy', 'https_proxy', 'all_proxy'):
    value = env.get(key) or ''
    if not value:
        continue
    try:
        host = urllib.parse.urlsplit(value).hostname or ''
    except ValueError:
        raise SystemExit('Invalid initialization proxy URL.')
    if host.lower().rstrip('.') == 'localhost':
        local = True
    try:
        local |= ipaddress.ip_address(host).is_loopback
    except ValueError:
        pass
print('1' if local else '0')
SKYSHIELD_PROXY_NETWORK_PY
  ) || return
  [ "$bootstrap_local_proxy" = 1 ] || return 0

  printf 'Initializing through the host-local proxy; only the one-shot bootstrap uses host networking.\n' >&2
  bootstrap_db_host=$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1]))["services"]["bootstrap"].get("environment",{}).get("DB_HOST", ""))' "$bootstrap_network_file") || return
  bootstrap_db_ip=
  if [ "$bootstrap_db_host" = postgres ]; then
    # Host networking cannot resolve Compose service names. Start the private
    # database first, then use its current bridge address without publishing it.
    compose up -d --no-build --wait --wait-timeout 900 postgres || return
    bootstrap_db_id=$(compose ps --quiet postgres) || return
    [ -n "$bootstrap_db_id" ] || { echo 'Could not find the initialized PostgreSQL container.' >&2; return 1; }
    bootstrap_db_ip=$(docker inspect --format '{{with index .NetworkSettings.Networks "tianqiong_default"}}{{.IPAddress}}{{end}}' "$bootstrap_db_id") || return
    [ -n "$bootstrap_db_ip" ] || { echo 'PostgreSQL has no address on the deployment network.' >&2; return 1; }
  fi
  # Keep interpolation expressions intact when the temporary Compose file is
  # read again, including literal dollar signs in commands or proxy passwords.
  compose --profile '*' config --format json --no-interpolate > "$bootstrap_network_file" || return
  python3 - "$bootstrap_network_file" "$bootstrap_db_ip" <<'SKYSHIELD_BOOTSTRAP_HOST_PY' || return
import ipaddress, json, sys
path, database_ip = sys.argv[1:]
with open(path) as source:
    spec = json.load(source)
service = spec['services']['bootstrap']
service.pop('networks', None)
service['network_mode'] = 'host'
if database_ip:
    ipaddress.ip_address(database_ip)
    environment = service.get('environment') or {}
    if isinstance(environment, list):
        environment = {item.partition('=')[0]: item.partition('=')[2] if '=' in item else None
                       for item in environment}
    environment['DB_HOST'] = database_ip
    service['environment'] = environment
with open(path, 'w') as output:
    json.dump(spec, output)
SKYSHIELD_BOOTSTRAP_HOST_PY
  compose_file="$bootstrap_network_file"
}

report_startup_failure() {
  printf '\nService startup failed (exit %s). Container status:\n' "$1" >&2
  compose ps --all >&2 || true
  printf '\nRecent service logs (last 80 lines per service):\n' >&2
  compose logs --no-color --tail 80 >&2 || true
  printf '\nInspect initialization with: ./deploy.sh logs bootstrap\n' >&2
  printf 'For other services, use: ./deploy.sh logs SERVICE\n' >&2
  printf '\nHints (not additional errors; see service logs above):\n' >&2
  printf 'If bootstrap cannot fetch Engine Packages or Sigstore trust metadata, check its DNS and outbound HTTPS connection.\n' >&2
  printf 'SKYSHIELD_HTTP_PROXY / SKYSHIELD_HTTPS_PROXY apply only to initialization; resident services run without deployment proxy variables.\n' >&2
  printf 'Localhost initialization proxies use host networking for bootstrap; Docker daemon proxy settings remain separate.\n' >&2
  printf '\nLatest bootstrap log:\n' >&2
  compose logs --no-color --tail 1 bootstrap >&2 || true
}

pull_pid=
tee_pid=
pull_dir=
pull_rendered=0
cleanup_pull() {
  if [ "$pull_rendered" = 1 ]; then printf '\r\033[2K' >&2; pull_rendered=0; fi
  if [ -n "$pull_pid" ]; then
    kill -TERM "-$pull_pid" 2>/dev/null || true
    kill -KILL "-$pull_pid" 2>/dev/null || true
    wait "$pull_pid" 2>/dev/null || true
    pull_pid=
  fi
  if [ -n "$tee_pid" ]; then
    kill "$tee_pid" 2>/dev/null || true
    wait "$tee_pid" 2>/dev/null || true
    tee_pid=
  fi
  if [ -n "$pull_dir" ]; then
    rm -f "$pull_dir/output"
    pull_dir=
  fi
}
cleanup_deployment() {
  cleanup_pull
  if [ -n "$runtime_proxy_overlay" ]; then rm -f "$runtime_proxy_overlay"; fi
  if [ -n "$bootstrap_network_file" ]; then rm -f "$bootstrap_network_file"; fi
}
trap cleanup_deployment 0
trap 'exit 130' INT
trap 'exit 143' TERM

pull_summary() {
  pull_last=$(tail -n 1 "$pull_dir/progress" | LC_ALL=C tr -d '\000-\010\013-\037\177')
  [ -n "$pull_last" ] || pull_last='Waiting for registry response'
  if [ "$pull_progress" = tty ]; then
    printf '\r\033[2K%.*s' "$pull_width" "$pull_label | ${pull_elapsed}s | $pull_last" >&2
    pull_rendered=1
  else
    printf '%s | %ss | %s\n' "$pull_label" "$pull_elapsed" "$pull_last" >&2
  fi
}

# Fallback supervisor for non-socket test environments or older helpers without python3.
pull_with_compose_fallback() {
  pull_label=$1
  shift
  if [ -n "$runtime_proxy_overlay" ]; then set -- -f "$runtime_proxy_overlay" "$@"; fi
  set -- -f "$compose_file" "$@"
  pull_attempt=1
  while [ "$pull_attempt" -le "$pull_attempts" ]; do
    printf 'Pulling %s (attempt %s/%s; idle timeout %ss).\n' \
      "$pull_label" "$pull_attempt" "$pull_attempts" "$pull_idle_timeout" >&2
    pull_dir=$(mktemp -d "$pull_log_root/pull.XXXXXX")
    : > "$pull_dir/progress"
    mkfifo "$pull_dir/output"
    if [ "$pull_progress" = raw ]; then
      tee "$pull_dir/progress" < "$pull_dir/output" &
    else
      tee "$pull_dir/progress" < "$pull_dir/output" >/dev/null &
    fi
    tee_pid=$!
    setsid docker compose --ansi never --progress plain --project-name tianqiong \
      "$@" </dev/null > "$pull_dir/output" 2>&1 &
    pull_pid=$!

    pull_idle=0
    pull_size=0
    pull_elapsed=0
    while kill -0 "$pull_pid" 2>/dev/null; do
      sleep 1
      pull_elapsed=$((pull_elapsed + 1))
      if ! kill -0 "$pull_pid" 2>/dev/null; then break; fi
      pull_new_size=$(wc -c < "$pull_dir/progress")
      if [ "$pull_new_size" -ne "$pull_size" ]; then
        pull_size=$pull_new_size
        pull_idle=0
      else
        pull_idle=$((pull_idle + 1))
      fi
      if [ "$pull_progress" = tty ] || { [ "$pull_progress" = plain ] && [ $((pull_elapsed % 15)) -eq 0 ]; }; then
        pull_summary
      fi
      if [ "$pull_idle_timeout" -gt 0 ] && [ "$pull_idle" -ge "$pull_idle_timeout" ]; then
        printf '\nNo pull output for %s seconds; stopping this attempt.\n' "$pull_idle_timeout" >&2
        kill -TERM "-$pull_pid" 2>/dev/null || true
        sleep 1
        kill -KILL "-$pull_pid" 2>/dev/null || true
        break
      fi
    done
    if wait "$pull_pid"; then pull_status=0; else pull_status=$?; fi
    pull_pid=
    if wait "$tee_pid"; then :; else
      printf 'Could not display or record pull progress.\n' >&2
      cleanup_pull
      return 1
    fi
    tee_pid=
    if [ "$pull_progress" != raw ]; then pull_summary; fi
    if [ "$pull_rendered" = 1 ]; then printf '\n' >&2; pull_rendered=0; fi
    printf 'Pull log: %s/progress\n' "$pull_dir" >&2
    if [ "$pull_status" -ne 0 ] && [ "$pull_progress" != raw ]; then
      tail -n 20 "$pull_dir/progress" | LC_ALL=C tr -d '\000-\010\013-\037\177' >&2
    fi
    cleanup_pull
    if [ "$pull_status" -eq 0 ]; then return 0; fi
    if [ "$pull_attempt" -lt "$pull_attempts" ]; then
      printf 'Pull of %s failed (exit %s); retrying in 5 seconds.\n' "$pull_label" "$pull_status" >&2
      sleep 5
    fi
    pull_attempt=$((pull_attempt + 1))
  done
  printf 'Pull of %s failed after %s attempts. Check the Docker daemon proxy and registry connection.\n' \
    "$pull_label" "$pull_attempts" >&2
  return "$pull_status"
}

# Real-time puller using Docker Engine API over /var/run/docker.sock.
# Displays real downloaded/total MB, percentage, MB/s speed, ETA, and layer
# counts; performs byte-delta stall detection and per-image retries.
pull_with_socket_api() {
  pull_label=$1
  shift
  pull_dir=$(mktemp -d "$pull_log_root/pull.XXXXXX")
  pull_log="$pull_dir/progress"
  images_file="$pull_dir/images"
  : > "$pull_log"

  # Resolve deduplicated images via compose config (respecting profiles/services).
  images_list=""
  if [ "${1:-}" = "--profile" ]; then
    profile_name=$2
    shift 2
    if [ "${1:-}" = "pull" ]; then shift; fi
    images_list=$(compose --profile "$profile_name" config --images "$@" 2>/dev/null || true)
  else
    if [ "${1:-}" = "pull" ]; then shift; fi
    images_list=$(compose config --images "$@" 2>/dev/null || true)
  fi

  if [ -z "$images_list" ]; then
    rm -rf "$pull_dir"
    pull_dir=
    return 125
  fi

  # Deduplicate while preserving order.
  printf '%s\n' "$images_list" | awk 'NF && !seen[$0]++' > "$images_file"
  # The launcher travels over stdin. Use its puller even when a cached bootstrap
  # image contains an older copy that cannot resume a quiet progress stream.
  python3 - \
    "${SKYSHIELD_DOCKER_SOCK_INTERNAL:-/var/run/docker.sock}" \
    "$images_file" \
    "$pull_label" "$pull_progress" "$pull_width" \
    "$pull_concurrency" "$pull_attempts" "$pull_idle_timeout" "$pull_log" <<'SKYSHIELD_INLINE_PULL_PY'
import base64, collections, concurrent.futures, http.client, json, os, signal, socket, sys, threading, time, urllib.parse

sock_path, images_file, label, mode, width, concurrency, attempts, idle_timeout, log_path = (
    sys.argv[1], sys.argv[2], sys.argv[3], sys.argv[4], int(sys.argv[5]),
    int(sys.argv[6]), int(sys.argv[7]), int(sys.argv[8]), sys.argv[9],
)
with open(images_file, encoding="utf-8") as _fp:
    images = [line.strip() for line in _fp if line.strip()]
stop_event = threading.Event()
lock = threading.RLock()

def on_sig(_signum, _frame):
    stop_event.set()
signal.signal(signal.SIGINT, on_sig)
signal.signal(signal.SIGTERM, on_sig)

class PullSocket(socket.socket):
    """Keep short polls below socket.makefile(), which cannot recover from a timeout."""

    def __init__(self, poll_timeout):
        super().__init__(socket.AF_UNIX, socket.SOCK_STREAM)
        self.poll_timeout = poll_timeout

    def recv_into(self, *args, **kwargs):
        while True:
            self.settimeout(self.poll_timeout())
            try:
                return super().recv_into(*args, **kwargs)
            except TimeoutError:
                continue


class UnixConn(http.client.HTTPConnection):
    def __init__(self, path, timeout=30.0, *, poll_timeout=None):
        super().__init__("localhost", timeout=timeout)
        self._path = path
        self._poll_timeout = poll_timeout
    def connect(self):
        if self._poll_timeout is None:
            s = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
        else:
            s = PullSocket(self._poll_timeout)
        s.settimeout(self.timeout)
        s.connect(self._path)
        self.sock = s

def short_name(ref):
    ref = ref.removeprefix("docker.io/library/").removeprefix("docker.io/")
    if "@sha256:" in ref:
        name, dig = ref.split("@sha256:", 1)
        return f"{name.rsplit('/', 1)[-1]}@{dig[:10]}"
    return ref.rsplit("/", 1)[-1]

def split_ref(ref):
    if "@" in ref:
        return ref, ""
    slash = ref.rfind("/")
    colon = ref.rfind(":")
    if colon > slash:
        return ref[:colon], ref[colon + 1:]
    return ref, "latest"

def fmt_bytes(n):
    if n < 1024: return f"{int(n)}B"
    if n < 1024**2: return f"{n/1024:.0f}KB"
    if n < 1024**3: return f"{n/1024**2:.1f}MB"
    return f"{n/1024**3:.2f}GB"

def fmt_eta(sec):
    if sec is None or sec < 0 or sec > 86400: return "--"
    sec = int(sec)
    if sec < 60: return f"{sec}s"
    return f"{sec//60}m{sec%60:02d}s"

def load_auth(ref):
    cfg = os.path.join(os.environ.get("DOCKER_CONFIG", os.path.expanduser("~/.docker")), "config.json")
    try:
        auths = json.load(open(cfg, encoding="utf-8")).get("auths") or {}
    except Exception:
        return None
    first = ref.split("/", 1)[0] if "/" in ref else ""
    host = first if ("." in first or ":" in first or first == "localhost") else "https://index.docker.io/v1/"
    candidates = [host, f"https://{host}", f"https://{host}/v1/"]
    if host in ("docker.io", "registry-1.docker.io", "index.docker.io"):
        candidates.append("https://index.docker.io/v1/")
    for key in candidates:
        entry = auths.get(key)
        if isinstance(entry, dict) and entry.get("auth"):
            try:
                user, _, pwd = base64.b64decode(entry["auth"]).decode("utf-8").partition(":")
                return base64.b64encode(json.dumps({"username": user, "password": pwd, "serveraddress": key}).encode()).decode()
            except Exception:
                pass
    return None

def image_cached(ref):
    conn = UnixConn(sock_path, timeout=10.0)
    try:
        conn.request("GET", f"/images/{urllib.parse.quote(ref, safe='')}/json")
        resp = conn.getresponse()
        resp.read()
        return resp.status == 200
    except Exception:
        return False
    finally:
        conn.close()

log_fp = open(log_path, "a", encoding="utf-8")
def log_line(msg):
    ts = time.strftime("%H:%M:%S")
    with lock:
        log_fp.write(f"[{ts}] {msg}\n")
        log_fp.flush()

states = {ref: {"idx": i + 1, "name": short_name(ref), "phase": "pending", "layers": {}, "samples": collections.deque(maxlen=20), "started": 0.0, "attempt": 0, "error": ""} for i, ref in enumerate(images)}
completed = 0
started_all = time.monotonic()
rendered_lines = 0

def calc_stats(st):
    dl_cur = dl_tot = ex_cur = ex_tot = done_l = active_dl = active_ex = 0
    for l in st["layers"].values():
        s = l["status"]
        dl_tot += l["dl_tot"]
        if s in ("Download complete", "Extracting", "Pull complete", "Already exists"):
            dl_cur += max(l["dl_cur"], l["dl_tot"])
        else:
            dl_cur += l["dl_cur"]
        if s == "Downloading":
            active_dl += 1
        elif s == "Extracting":
            active_ex += 1
            ex_cur += l["ex_cur"]; ex_tot += l["ex_tot"]
        elif s in ("Pull complete", "Already exists"):
            done_l += 1
    speed = 0.0
    samples = st["samples"]
    if len(samples) >= 2:
        dt = samples[-1][0] - samples[0][0]
        if dt > 0.15:
            speed = max(0.0, (samples[-1][1] - samples[0][1]) / dt)
    eta = (dl_tot - dl_cur) / speed if speed > 1024 and dl_tot > dl_cur else None
    return dl_cur, dl_tot, ex_cur, ex_tot, done_l, len(st["layers"]), active_dl, active_ex, speed, eta

def clear_tty():
    global rendered_lines
    if mode == "tty" and rendered_lines > 0:
        sys.stderr.write(f"\r\033[{rendered_lines - 1}A" if rendered_lines > 1 else "\r")
        for i in range(rendered_lines):
            sys.stderr.write("\033[2K" + ("\n" if i < rendered_lines - 1 else ""))
        if rendered_lines > 1:
            sys.stderr.write(f"\033[{rendered_lines - 1}A\r")
        rendered_lines = 0

def emit_permanent(line):
    with lock:
        clear_tty()
        sys.stderr.write(line + "\n")
        sys.stderr.flush()

def render_tty():
    global rendered_lines
    if mode != "tty":
        return
    with lock:
        active = [st for st in states.values() if st["phase"] in ("pulling", "retrying")]
        elapsed = int(time.monotonic() - started_all)
        tot_speed = 0.0
        rows = []
        for st in active:
            dl_cur, dl_tot, ex_cur, ex_tot, done_l, tot_l, a_dl, a_ex, spd, eta = calc_stats(st)
            tot_speed += spd
            if st["phase"] == "retrying":
                detail = f"retrying ({st['attempt']}/{attempts})..."
            elif a_dl > 0 or (dl_tot > 0 and dl_cur < dl_tot):
                pct = (dl_cur * 100.0 / dl_tot) if dl_tot > 0 else 0.0
                bar_w = 14
                filled = min(bar_w, int(pct * bar_w / 100.0))
                bar = "#" * filled + "-" * (bar_w - filled)
                detail = f"[{bar}] {pct:5.1f}% {fmt_bytes(dl_cur)}/{fmt_bytes(dl_tot)} {fmt_bytes(spd)}/s ETA {fmt_eta(eta)}"
            elif a_ex > 0 and ex_tot > 0:
                pct = ex_cur * 100.0 / ex_tot
                detail = f"Extracting {pct:5.1f}% {fmt_bytes(ex_cur)}/{fmt_bytes(ex_tot)} ({done_l}/{tot_l} layers)"
            elif tot_l > 0:
                detail = f"Verifying/Extracting ({done_l}/{tot_l} layers)"
            else:
                detail = "Connecting to registry..."
            rows.append(f"  > {st['name'][:26]:26s} {detail}")
        header = f"{label} [{completed}/{len(images)}] | {elapsed}s | {fmt_bytes(tot_speed)}/s"
        lines = [ln[:max(30, width - 1)] for ln in ([header] + rows)]
        clear_tty()
        sys.stderr.write("\n".join(lines))
        sys.stderr.flush()
        rendered_lines = len(lines)

def pull_one(ref):
    global completed
    st = states[ref]
    if image_cached(ref):
        with lock:
            st["phase"] = "cached"
            completed += 1
        log_line(f"CACHED {ref}")
        emit_permanent(f"  [OK] [{st['idx']}/{len(images)}] {st['name']} (cached)")
        return True
    from_img, tag = split_ref(ref)
    query = urllib.parse.urlencode({"fromImage": from_img, **({"tag": tag} if tag else {})})
    headers = {}
    auth = load_auth(ref)
    if auth:
        headers["X-Registry-Auth"] = auth
    for attempt in range(1, attempts + 1):
        if stop_event.is_set():
            return False
        with lock:
            st["phase"] = "pulling"
            st["attempt"] = attempt
            st["started"] = time.monotonic()
            st["layers"] = {}
            st["samples"].clear()
            st["error"] = ""
        log_line(f"PULL {ref} attempt={attempt}/{attempts}")
        if mode == "plain":
            emit_permanent(f"  [..] [{st['idx']}/{len(images)}] Pulling {st['name']} (attempt {attempt}/{attempts})")
        last_activity = time.monotonic()
        last_plain = last_activity
        last_sig = (0, 0, ())
        waiting_for = "registry response"

        def poll_timeout():
            if stop_event.is_set():
                raise InterruptedError("pull cancelled")
            if not idle_timeout:
                return 1.0
            remaining = idle_timeout - (time.monotonic() - last_activity)
            if remaining <= 0:
                raise TimeoutError(f"no {waiting_for} for {idle_timeout}s")
            return min(1.0, remaining)

        conn = UnixConn(sock_path, timeout=1.0, poll_timeout=poll_timeout)
        try:
            conn.request("POST", f"/images/create?{query}", headers=headers)
            resp = conn.getresponse()
            if resp.status >= 400:
                body = resp.read(2048).decode("utf-8", "replace").strip()
                raise RuntimeError(f"HTTP {resp.status}: {body}")
            waiting_for = "download progress"
            last_activity = time.monotonic()
            while not stop_event.is_set():
                raw_line = resp.readline()
                if not raw_line:
                    break
                raw_line = raw_line.strip()
                if not raw_line:
                    continue
                ev = json.loads(raw_line.decode("utf-8", "replace"))
                if ev.get("error") or ev.get("errorDetail"):
                    raise RuntimeError(ev.get("error") or str(ev.get("errorDetail")))
                lid = ev.get("id") or ""
                status = ev.get("status") or ""
                pd = ev.get("progressDetail") or {}
                cur = int(pd.get("current") or 0)
                tot = int(pd.get("total") or 0)
                if mode == "raw":
                    emit_permanent(f"[{st['name']}] {lid} {status} {fmt_bytes(cur) + '/' + fmt_bytes(tot) if tot else ''}".strip())
                with lock:
                    if lid:
                        l = st["layers"].setdefault(lid, {"status": "", "dl_cur": 0, "dl_tot": 0, "ex_cur": 0, "ex_tot": 0})
                        prev_s = l["status"]
                        l["status"] = status
                        if status == "Downloading":
                            l["dl_cur"] = max(l["dl_cur"], cur)
                            l["dl_tot"] = max(l["dl_tot"], tot)
                        elif status == "Extracting":
                            l["ex_cur"] = max(l["ex_cur"], cur)
                            l["ex_tot"] = max(l["ex_tot"], tot)
                        if prev_s != status:
                            log_line(f"{st['name']} {lid}: {status}")
                    dl_cur, dl_tot, ex_cur, ex_tot, done_l, tot_l, a_dl, a_ex, spd, eta = calc_stats(st)
                    sig = (dl_cur, ex_cur, tuple((k, v["status"]) for k, v in sorted(st["layers"].items())))
                    now = time.monotonic()
                    if sig != last_sig:
                        last_sig = sig
                        last_activity = now
                        st["samples"].append((now, dl_cur))
                    elif idle_timeout > 0 and now - last_activity >= idle_timeout:
                        raise TimeoutError(f"no download progress for {idle_timeout}s")
                    if mode == "plain" and now - last_plain >= 10.0:
                        last_plain = now
                        pct = (dl_cur * 100.0 / dl_tot) if dl_tot > 0 else 0.0
                        emit_permanent(f"  [..] [{st['idx']}/{len(images)}] {st['name']} {pct:.1f}% {fmt_bytes(dl_cur)}/{fmt_bytes(dl_tot)} {fmt_bytes(spd)}/s ({done_l}/{tot_l} layers)")
            if stop_event.is_set():
                return False
            dur = time.monotonic() - st["started"]
            with lock:
                dl_cur, dl_tot, *_ = calc_stats(st)
                st["phase"] = "done"
                completed += 1
            log_line(f"DONE {ref} bytes={max(dl_cur, dl_tot)} elapsed={dur:.1f}s")
            size_note = f"{fmt_bytes(max(dl_cur, dl_tot))}, " if max(dl_cur, dl_tot) > 0 else ""
            emit_permanent(f"  [OK] [{st['idx']}/{len(images)}] {st['name']} ({size_note}{dur:.1f}s)")
            return True
        except Exception as exc:
            err_msg = str(exc)
            log_line(f"ERROR {ref} attempt={attempt}/{attempts}: {err_msg}")
            with lock:
                st["error"] = err_msg
                st["phase"] = "retrying" if attempt < attempts else "failed"
            emit_permanent(f"  [!!] [{st['idx']}/{len(images)}] {st['name']} attempt {attempt}/{attempts} failed: {err_msg}")
            if attempt < attempts and not stop_event.is_set():
                stop_event.wait(5)
        finally:
            try:
                conn.close()
            except Exception:
                pass
    return False

def ui_loop():
    while not stop_event.is_set():
        render_tty()
        stop_event.wait(0.25)

ui_thread = threading.Thread(target=ui_loop, daemon=True)
if mode == "tty":
    ui_thread.start()

ok = True
try:
    with concurrent.futures.ThreadPoolExecutor(max_workers=max(1, min(concurrency, max(1, len(images))))) as pool:
        futs = [pool.submit(pull_one, ref) for ref in images]
        for fut in concurrent.futures.as_completed(futs):
            if not fut.result():
                ok = False
finally:
    stop_event.set()
    if mode == "tty":
        ui_thread.join(timeout=1.0)
        with lock:
            clear_tty()
            sys.stderr.flush()
    log_fp.close()

sys.exit(0 if ok else 1)
SKYSHIELD_INLINE_PULL_PY
  status=$?
  rm -f "$images_file"
  printf 'Pull log: %s\n' "$pull_log" >&2
  pull_dir=
  return "$status"
}

pull_with_retry() {
  use_socket=0
  sock="${SKYSHIELD_DOCKER_SOCK_INTERNAL:-/var/run/docker.sock}"
  if [ "${SKYSHIELD_PULL_BACKEND:-auto}" != compose ] && [ -S "$sock" ] && command -v python3 >/dev/null 2>&1; then
    use_socket=1
  fi
  if [ "$use_socket" = 1 ]; then
    if pull_with_socket_api "$@"; then
      return 0
    else
      rc=$?
      if [ "$rc" -eq 125 ]; then
        pull_with_compose_fallback "$@"
        return $?
      fi
      return "$rc"
    fi
  else
    pull_with_compose_fallback "$@"
  fi
}

validate_pull_settings() {
  umask 077
  pull_progress="${SKYSHIELD_PULL_PROGRESS:-auto}"
  if [ "$pull_progress" = auto ]; then
    if [ -t 2 ] && [ "${TERM:-dumb}" != dumb ]; then pull_progress=tty; else pull_progress=plain; fi
  fi
  case "$pull_progress" in tty|plain|raw) ;; *) echo 'SKYSHIELD_PULL_PROGRESS must be auto, tty, plain or raw.' >&2; exit 2 ;; esac
  pull_width="${COLUMNS:-100}"
  case "$pull_width" in ''|*[!0-9]*) pull_width=100 ;; esac
  if ! [ "$pull_width" -ge 40 ] 2>/dev/null || ! [ "$pull_width" -le 240 ] 2>/dev/null; then pull_width=100; fi
  pull_width=$((pull_width - 1))
  pull_log_root="${SKYSHIELD_DEPLOY_LOG_DIR:-/var/lib/skyshield-deploy}"
  mkdir -p "$pull_log_root"
  pull_idle_timeout="${SKYSHIELD_PULL_IDLE_TIMEOUT:-300}"
  pull_attempts="${SKYSHIELD_PULL_ATTEMPTS:-3}"
  pull_concurrency="${SKYSHIELD_PULL_CONCURRENCY:-2}"
  case "$pull_idle_timeout" in ''|*[!0-9]*) echo 'SKYSHIELD_PULL_IDLE_TIMEOUT must be an integer from 0 to 86400 seconds.' >&2; exit 2 ;; esac
  case "$pull_attempts" in ''|*[!0-9]*) echo 'SKYSHIELD_PULL_ATTEMPTS must be an integer from 1 to 20.' >&2; exit 2 ;; esac
  case "$pull_concurrency" in ''|*[!0-9]*) echo 'SKYSHIELD_PULL_CONCURRENCY must be an integer from 1 to 6.' >&2; exit 2 ;; esac
  if ! [ "$pull_idle_timeout" -le 86400 ] 2>/dev/null || ! [ "$pull_attempts" -ge 1 ] 2>/dev/null || ! [ "$pull_attempts" -le 20 ] 2>/dev/null || ! [ "$pull_concurrency" -ge 1 ] 2>/dev/null || ! [ "$pull_concurrency" -le 6 ] 2>/dev/null; then
    echo 'SKYSHIELD_PULL_IDLE_TIMEOUT must be 0-86400, SKYSHIELD_PULL_ATTEMPTS 1-20, SKYSHIELD_PULL_CONCURRENCY 1-6.' >&2
    exit 2
  fi
}

check_docker_platform() {
  need_firmware_isolation=$1
  architecture=$(docker version --format '{{.Server.Os}}/{{.Server.Arch}}' </dev/null)
  [ "$architecture" = linux/amd64 ] || { echo 'SkyShield requires a Linux amd64 Docker daemon.' >&2; exit 1; }
  major=$(docker version --format '{{.Server.Version}}' </dev/null)
  major=${major%%.*}
  case "$major" in ''|*[!0-9]*) echo 'Could not determine the Docker Engine version.' >&2; exit 1 ;; esac
  if [ "$major" -lt 24 ]; then
    echo "Docker Engine 24 or newer is required (detected ${major}.x; Docker 26+ recommended for firmware volume isolation)." >&2
    exit 1
  fi
  if [ "$major" -lt 26 ]; then
    if [ "$need_firmware_isolation" = 1 ]; then
      echo "Docker Engine 26 or newer is required for firmware worker volume-subpath isolation (detected ${major}.x)." >&2
      exit 1
    fi
    printf 'Warning: Docker Engine %s.x detected. Core ASM/AI features work normally, but Firmware Workbench requires Docker Engine 26+.\n' "$major" >&2
  fi
}

check_volumes() {
  for volume in lunafox_data lunafox_engine_execution lunafox_agent_state; do
    if docker volume inspect "$volume" </dev/null >/dev/null 2>&1; then
      owner=$(docker volume inspect "$volume" --format '{{index .Labels "com.docker.compose.project"}}' </dev/null)
      [ "$owner" = tianqiong ] || { echo "Volume $volume belongs to another installation." >&2; exit 1; }
    fi
  done
  if docker volume inspect lunafox_data </dev/null >/dev/null 2>&1 && ! docker volume inspect tianqiong_secrets </dev/null >/dev/null 2>&1; then
    echo 'An existing source/local deployment was detected. Migrate its secrets and firmware data before using the portable release.' >&2
    exit 1
  fi
}

action="${1:-up}"
shift || true
prepare_compose_file

# Allow flags such as --with-firmware directly (e.g. ./deploy.sh --with-firmware)
with_firmware="${SKYSHIELD_PREPULL_FIRMWARE:-0}"
case "$action" in
  --with-firmware)
    action=up
    with_firmware=1
    ;;
esac
for arg in "$@"; do
  case "$arg" in
    --with-firmware) with_firmware=1 ;;
    --without-firmware) with_firmware=0 ;;
  esac
done

case "$action" in
  up|pull)
    validate_pull_settings
    check_docker_platform "$with_firmware"
    check_volumes
    prepare_runtime_proxy_policy
    if [ "$managed_by_updater" = 1 ]; then
      printf 'Notice: Detected updater-managed deployment (compose.runtime.json); preserving upgraded version (use ./update.sh to upgrade further).\n' >&2
    fi
    printf '[2/3] Pulling core application images (concurrency=%s)...\n' "$pull_concurrency" >&2
    pull_with_retry 'application images' pull
    if [ "$with_firmware" = 1 ]; then
      printf '[2/3] Pulling optional firmware worker image...\n' >&2
      pull_with_retry 'firmware worker image' --profile tools pull firmware-worker
    fi
    if [ "$action" = pull ]; then
      printf 'Image download complete.\n' >&2
      exit 0
    fi
    printf '[3/3] Starting services and verifying scan engine inventory (this may take 1-3 minutes on first run)...\n' >&2
    if prepare_bootstrap_network; then
      :
    else
      startup_status=$?
      report_startup_failure "$startup_status"
      exit "$startup_status"
    fi
    if compose up -d --no-build --wait --wait-timeout 900; then
      :
    else
      startup_status=$?
      report_startup_failure "$startup_status"
      exit "$startup_status"
    fi
    display_ver=$(read_installed_version)
    display_ep=$(read_runtime_endpoint)
    printf '\nSkyShield %s is ready: https://%s\n' "$display_ver" "$display_ep"
    if [ "$with_firmware" != 1 ]; then
      printf 'Note: Firmware worker image was skipped to speed up first install. Run "./deploy.sh pull-firmware" when you need Firmware Workbench.\n'
    fi
    case "${SKYSHIELD_HOST_DISTRO:-linux}" in
      rhel)
        printf 'Tip (CentOS/RHEL/Rocky/Alma): If port %s is unreachable remotely, open it in firewalld:\n  sudo firewall-cmd --permanent --add-port=%s/tcp && sudo firewall-cmd --reload\n' "${PUBLIC_PORT:-8443}" "${PUBLIC_PORT:-8443}"
        ;;
    esac
    ;;
  pull-firmware)
    validate_pull_settings
    check_docker_platform 1
    printf 'Pulling firmware worker image...\n' >&2
    pull_with_retry 'firmware worker image' --profile tools pull firmware-worker
    printf 'Firmware worker image is ready.\n' >&2
    printf 'Tip: To sync the offline CVE database into persistent storage, run: ./deploy.sh sync-firmware-db\n' >&2
    ;;
  sync-firmware-db)
    validate_pull_settings
    check_docker_platform 1
    fw_image=$(compose --profile tools config --images firmware-worker 2>/dev/null | head -n 1 || true)
    [ -n "$fw_image" ] || fw_image="${SKYSHIELD_IMAGE_REGISTRY:-docker.io/solder110}/skyshield-firmware-worker:${SKYSHIELD_IMAGE_TAG:-v0.1.4}"
    if ! docker image inspect "$fw_image" </dev/null >/dev/null 2>&1; then
      printf 'Firmware worker image not found locally; pulling first...\n' >&2
      pull_with_retry 'firmware worker image' --profile tools pull firmware-worker
    fi
    printf 'Syncing Grype offline CVE database into volume tianqiong_firmware_data/grype-db...\n' >&2
    docker volume create --label com.docker.compose.project=tianqiong tianqiong_firmware_data </dev/null >/dev/null
    docker run --rm --security-opt label=disable \
      --mount type=volume,source=tianqiong_firmware_data,target=/opt/skyshield/firmware \
      --env GRYPE_DB_CACHE_DIR=/opt/skyshield/firmware/grype-db \
      --env HTTP_PROXY="${SKYSHIELD_HTTP_PROXY:-}" \
      --env HTTPS_PROXY="${SKYSHIELD_HTTPS_PROXY:-${SKYSHIELD_HTTP_PROXY:-}}" \
      "$fw_image" sync-grype-db </dev/null
    printf 'Firmware offline CVE database is ready.\n' >&2
    ;;
  status) compose ps ;;
  logs) compose logs --tail 100 "$@" ;;
  pull-logs)
    pull_log_root="${SKYSHIELD_DEPLOY_LOG_DIR:-/var/lib/skyshield-deploy}"
    latest_log=$(ls -t "$pull_log_root"/pull.*/progress 2>/dev/null | head -n 1)
    if [ -z "$latest_log" ]; then echo 'No saved image download log.'; else tail -n 100 "$latest_log"; fi
    ;;
  stop) compose stop ;;
  start) compose start --wait ;;
  restart) compose restart ;;
  config) prepare_runtime_proxy_policy; compose config "$@" ;;
  *)
    echo 'Usage: deploy.sh [up [--with-firmware]|pull [--with-firmware]|pull-firmware|sync-firmware-db|status|logs [service]|pull-logs|stop|start|restart]' >&2
    exit 2
    ;;
esac
