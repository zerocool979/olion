#!/usr/bin/env bash
set -euo pipefail

# Creates Phase 0 frozen Kafka topics. Idempotent.
BOOTSTRAP="${KAFKA_BOOTSTRAP_SERVERS:-redpanda:9092}"
KAFKA_BIN="${KAFKA_BIN:-/opt/kafka/bin}"
if [ -d "/opt/redpanda/bin" ]; then
  KAFKA_BIN="/opt/redpanda/bin"
fi

create_topic() {
  local name="$1" partitions="$2" retention_ms="$3" cleanup_policy="$4"
  if command -v rpk >/dev/null 2>&1; then
    rpk topic create "$name" --brokers "$BOOTSTRAP" -p "$partitions" -r 1 -c "retention.ms=$retention_ms" -c "cleanup.policy=$cleanup_policy" >/dev/null 2>&1 || true
  else
    "$KAFKA_BIN/kafka-topics.sh" --bootstrap-server "$BOOTSTRAP" --create --if-not-exists \
      --topic "$name" --partitions "$partitions" --replication-factor 1 \
      --config "retention.ms=$retention_ms" --config "cleanup.policy=$cleanup_policy"
  fi
}

# PDF Phase 0 defaults (A-09..A-12) - academic/dev sizing.
create_topic "olion.domain.events.v1" 6 604800000 delete
create_topic "olion.system.logs.v1" 3 259200000 delete
create_topic "olion.domain.events.dlq.v1" 3 1209600000 delete
create_topic "olion.system.logs.dlq.v1" 1 1209600000 delete

echo "Kafka topics ensured"
