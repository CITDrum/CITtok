#!/bin/sh
# `cittok` inside the all-in-one container: runs the real binary as the
# cittok user with the config in the data folder, so
#   docker compose exec cittok cittok passcode
#   docker compose exec cittok cittok backup
# work as they do on a normal install and never leave root-owned files.
set -e
BIN=/usr/local/lib/cittok/cittok
DATA="${CITTOK_DATA_DIR:-/var/lib/cittok}"
case " $* " in *" -config "*) ;; *) set -- -config "$DATA/cittok.toml" "$@" ;; esac
run() {
  if [ "$(id -u)" = 0 ]; then gosu cittok "$BIN" "$@"; else "$BIN" "$@"; fi
}
case " $* " in
  *" passcode "*)
    # The first-start passcode file is out of date once the passcode changes.
    run "$@"
    rm -f "$DATA/admin-passcode.txt"
    ;;
  *) if [ "$(id -u)" = 0 ]; then exec gosu cittok "$BIN" "$@"; fi
     exec "$BIN" "$@" ;;
esac
