#!/bin/bash
# CITtok all-in-one entrypoint. Runs CITtok, Caddy and the nightly backup in
# one container, and stops the container if CITtok or Caddy stops.
# With arguments it runs them instead, e.g. `cittok restore -force file.tar`.
set -euo pipefail

DATA="${CITTOK_DATA_DIR:-/var/lib/cittok}"
BACKUPS="${CITTOK_BACKUP_DIR:-/backups}"
log() { echo "cittok-aio: $*"; }

# Bind-mounted folders (for example on a Proxmox mount point) may be owned by
# someone else: hand them to the cittok user.
mkdir -p "$DATA" "$BACKUPS"
for d in "$DATA" "$BACKUPS"; do
  if [ "$(stat -c %u "$d")" != "$(id -u cittok)" ]; then
    chown -R cittok:cittok "$d"
  fi
done

# First start: put the default config in the data folder so it can be edited
# there (and is part of every backup of that folder).
if [ ! -f "$DATA/cittok.toml" ]; then
  install -o cittok -g cittok -m 640 /usr/local/share/cittok/cittok.toml "$DATA/cittok.toml"
  log "wrote the default config to $DATA/cittok.toml"
fi

if [ "$#" -gt 0 ]; then
  exec "$@"
fi

# CITtok listens only inside the container; Caddy is the front door.
export CITTOK_LISTEN=127.0.0.1:3000

HOSTS="${CITTOK_HTTPS_HOSTS:-}"
if [ -n "$HOSTS" ]; then
  export CITTOK_SECURE_COOKIES=true
fi

case "${CITTOK_SCREENING,,}" in
  on|true|yes|1)
    if [ "$(cat /usr/local/share/cittok/screening)" = 1 ]; then
      export CITTOK_SCREEN_COMMAND="/opt/cittok-screen/bin/python /opt/cittok-screen/nudenet_screen.py"
      log "automatic screening is on (NudeNet)"
    else
      log "CITTOK_SCREENING is on, but this image was built without the screening model; use the :screening image"
    fi
    ;;
esac

# Admin passcode: CITTOK_PASSCODE, or a random one made on the first start.
pass="${CITTOK_PASSCODE:-}"
generated=0
if [ -z "$pass" ]; then
  pass="$(tr -dc 'a-km-zA-HJ-NP-Z2-9' </dev/urandom | head -c 16 || true)"
  generated=1
fi
if out="$(CITTOK_PASSCODE="$pass" cittok init 2>&1)"; then
  if grep -q "passcode saved" <<<"$out"; then
    if [ "$generated" = 1 ]; then
      umask 077
      printf '%s\n' "$pass" >"$DATA/admin-passcode.txt"
      chown cittok:cittok "$DATA/admin-passcode.txt"
      log "============================================================"
      log " Admin passcode: $pass"
      log " (also saved in $DATA/admin-passcode.txt; change it with"
      log "  docker compose exec cittok cittok passcode)"
      log "============================================================"
    else
      log "admin passcode set from CITTOK_PASSCODE"
    fi
  fi
else
  echo "$out" >&2
  exit 1
fi
unset pass CITTOK_PASSCODE

# Caddy config, rebuilt on every start from the environment.
mkdir -p "$DATA/caddy"
chown cittok:cittok "$DATA/caddy"
CF=/tmp/Caddyfile
{
  echo "{"
  echo "	admin off"
  echo "	persist_config off"
  echo "	skip_install_trust"
  echo "	http_port 8080"
  echo "	https_port 8443"
  echo "	auto_https disable_redirects"
  echo "	storage file_system $DATA/caddy"
  if [ -n "$HOSTS" ]; then
    # Browsers send no server name when they connect by IP address, so pick
    # the certificate for the first IP in the list (or the first name).
    sni=""
    for h in $HOSTS; do
      if [[ "$h" =~ ^[0-9.]+$ || "$h" == *:* ]]; then sni="$h"; break; fi
    done
    [ -n "$sni" ] || sni="${HOSTS%% *}"
    echo "	default_sni $sni"
  fi
  echo "	servers {"
  echo "		trusted_proxies static private_ranges"
  echo "	}"
  echo "}"
  echo "(cittok) {"
  echo "	reverse_proxy 127.0.0.1:3000 {"
  echo "		flush_interval -1"
  echo "	}"
  echo "}"
  if [ -n "$HOSTS" ]; then
    port=""
    [ "${CITTOK_HTTPS_PORT:-443}" = 443 ] || port=":${CITTOK_HTTPS_PORT}"
    sites=""
    for h in $HOSTS; do sites="$sites https://$h,"; done
    sites="${sites%,}"
    echo "${sites# } {"
    echo "	tls internal"
    echo "	import cittok"
    echo "}"
    echo "http://:8080 {"
    echo "	handle /cittok-ca.crt {"
    echo "		header Content-Type application/x-x509-ca-cert"
    echo "		root * $DATA/caddy/pki/authorities/local"
    echo "		rewrite * /root.crt"
    echo "		file_server"
    echo "	}"
    echo "	handle /healthz {"
    echo "		import cittok"
    echo "	}"
    echo "	handle {"
    echo "		redir https://{host}${port}{uri} 308"
    echo "	}"
    echo "}"
  else
    echo "http://:8080 {"
    echo "	import cittok"
    echo "}"
  fi
} >"$CF"
chown cittok:cittok "$CF"

pids=()
cleanup() {
  trap - TERM INT
  kill -TERM "${pids[@]}" 2>/dev/null || true
  wait || true
}
trap cleanup TERM INT

gosu cittok /usr/local/lib/cittok/cittok -config "$DATA/cittok.toml" serve &
pids+=($!)
HOME="$DATA/caddy" XDG_DATA_HOME="$DATA/caddy" XDG_CONFIG_HOME="$DATA/caddy" \
  gosu cittok caddy run --config "$CF" --adapter caddyfile &
pids+=($!)

# Nightly backup at CITTOK_BACKUP_TIME (HH:MM, container time zone = TZ).
bt="${CITTOK_BACKUP_TIME:-02:30}"
if [[ "${bt,,}" != off && -n "$bt" ]]; then
  (
    last=""
    while sleep 30; do
      now="$(date +%H:%M)" today="$(date +%F)"
      if [ "$now" = "$bt" ] && [ "$last" != "$today" ]; then
        last="$today"
        cittok backup || echo "cittok-aio: nightly backup failed" >&2
      fi
    done
  ) &
  pids+=($!)
  log "nightly backup at $bt ($TZ) into $BACKUPS"
fi

if [ -n "$HOSTS" ]; then
  log "serving HTTPS for: $HOSTS (HTTP redirects there; CA certificate at http://<host>/cittok-ca.crt)"
else
  log "serving plain HTTP (set CITTOK_HTTPS_HOSTS for HTTPS, needed for camera recording)"
fi

# Stop the whole container when CITtok or Caddy exits, so Docker restarts it.
set +e
wait -n "${pids[0]}" "${pids[1]}"
code=$?
log "a service stopped (exit $code); shutting down"
cleanup
exit "$code"
