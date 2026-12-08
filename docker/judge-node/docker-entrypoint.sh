#!/bin/sh
set -eu

# Seed bundled plugin.oi_coding@1.0.0 into the shared plugins volume if absent
# (preserves any additional plugins placed in the shared volume by operators).
SRC_DIR="/opt/simulsys/bundled-plugins/plugin.oi_coding/1.0.0"
DST_DIR="/opt/simulsys/plugins/plugin.oi_coding/1.0.0"
if [ -d "$SRC_DIR" ] && [ ! -x "$DST_DIR/simulsys-plugin-oi-coding" ]; then
  mkdir -p "$DST_DIR"
  cp -a "$SRC_DIR/." "$DST_DIR/"
fi

exec /usr/local/bin/simulsys-node "$@"
