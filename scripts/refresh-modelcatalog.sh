#!/bin/sh
# Pass models.json and catalog.json to rebuild without a network connection.
set -eu
root="$(CDPATH= cd -- "$(dirname "$0")/.." && pwd)"
if [ "$#" -eq 0 ]; then
    tmp="$(mktemp -d)"
    trap 'rm -f -- "$tmp/models.json" "$tmp/catalog.json"; rmdir -- "$tmp"' EXIT
    trap 'exit 1' HUP INT TERM
    for name in models catalog; do
        curl -fsS -A 'StarsCode/0' --max-time 60 -o "$tmp/$name.json" "https://models.dev/$name.json"
    done
    set -- "$tmp/models.json" "$tmp/catalog.json"
fi
python3 "$root/scripts/refresh_modelcatalog.py" "$@"
