#!/bin/sh
set -eu
project_dir="$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)"
if [ -f "$project_dir/scripts/afrog-manager.py" ]; then
  exec python3 "$project_dir/scripts/afrog-manager.py" "$@"
fi
# The downloaded launcher also works on a Docker-only deployment host.
exec docker run --rm --interactive --network host \
  --mount type=bind,source=/var/run/docker.sock,target=/var/run/docker.sock \
  --mount type=volume,source=tianqiong_afrog_management,target=/var/lib/skyshield-afrog \
  --env HTTP_PROXY --env HTTPS_PROXY --env ALL_PROXY --env NO_PROXY \
  --entrypoint python3 \
  "${SKYSHIELD_BOOTSTRAP_IMAGE:-docker.io/solder110/skyshield-bootstrap:v0.1.5}" \
  /usr/local/lib/skyshield/scripts/afrog-manager.py --state-dir /var/lib/skyshield-afrog "$@"
