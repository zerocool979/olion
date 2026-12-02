# Kafka Infrastructure

Phase 0 frozen topics are declared in `contracts/kafka/topics.yaml`.

## Topics

| Topic | Purpose | Key |
|---|---|---|
| `olion.domain.events.v1` | Domain events from outbox publisher | `aggregate_id` |
| `olion.system.logs.v1` | Structured service logs | `service` |
| `olion.domain.events.dlq.v1` | Failed domain event processing | original `event_id` or `aggregate_id` |
| `olion.system.logs.dlq.v1` | Failed log processing | `service` |

## Local bootstrap

```bash
docker compose up -d redpanda
docker compose exec redpanda bash /infra/kafka/topics.sh
```

Production uses managed Kafka; do not enable auto-create topics. Configure SASL/TLS per environment.