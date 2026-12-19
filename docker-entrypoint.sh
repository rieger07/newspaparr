#!/bin/sh
set -e

if [ "$(id -u)" = "0" ]; then
    PUID="${PUID:-1000}"
    PGID="${PGID:-1000}"
    CONFIG_DIR="${NEWSPAPARR_CONFIG_DIR:-/config}"
    ARCHIVE_DIR="${NEWSPAPARR_ARCHIVE_DIR:-/archive}"

    mkdir -p "$CONFIG_DIR" "$ARCHIVE_DIR"
    chown -R "$PUID:$PGID" "$CONFIG_DIR" "$ARCHIVE_DIR"

    exec su-exec "$PUID:$PGID" /usr/local/bin/newspaparr "$@"
fi

exec /usr/local/bin/newspaparr "$@"
