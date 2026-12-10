#!/bin/sh
set -eu

# Run the server as the unprivileged "refity" user. When started as root (the default), first give that
# user the data directory, the local staging directory and any SPOOL_DIR / READ_CACHE_DIR set outside it: volumes written by older images, which ran
# the server as root, are root-owned. The recursive chown runs only when the top directory is not
# already owned by refity, so normal restarts skip it.
RUN_UID=10001
if [ "$(id -u)" = "0" ]; then
    for dir in /app/data /tmp/refity ${SPOOL_DIR:-} ${READ_CACHE_DIR:-}; do
        mkdir -p "$dir"
        if [ "$(stat -c %u "$dir")" != "$RUN_UID" ]; then
            echo "docker-entrypoint: handing $dir to uid $RUN_UID"
            chown -R refity:refity "$dir"
        fi
    done
    exec su-exec refity "$@"
fi

exec "$@"
