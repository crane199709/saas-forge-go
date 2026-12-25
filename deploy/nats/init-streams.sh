#!/bin/sh
# 幂等初始化 NATS JetStream 基础事件流。
set -eu

NATS_URL="${NATS_URL:-nats://nats:4222}"
STREAM_NAME="${FORGE_NATS_EVENTS_STREAM:-FORGE_EVENTS}"
STREAM_SUBJECTS="${FORGE_NATS_EVENTS_SUBJECTS:-forge.events.>}"

if nats --server="$NATS_URL" stream info "$STREAM_NAME" >/dev/null 2>&1; then
  echo "JetStream stream already exists: $STREAM_NAME"
  exit 0
fi

nats --server="$NATS_URL" stream add "$STREAM_NAME" \
  --subjects="$STREAM_SUBJECTS" \
  --storage=file \
  --retention=limits \
  --discard=old \
  --max-age=7d \
  --dupe-window=2m \
  --replicas=1 \
  --defaults

echo "JetStream stream created: $STREAM_NAME ($STREAM_SUBJECTS)"
