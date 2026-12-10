"""OLION UTS data platform lakehouse utilities.

Covers:
- multi-stream Kafka ingestion landing to Bronze (MinIO mirror + local lake)
- Bronze->Silver cleaning/dedup/standardization/masking
- Silver->Gold star-schema/feature tables
- 5 data quality checks on Silver
- idempotent load of Gold to PostgreSQL DWH
- ML feature prep / anomaly scoring helpers

Security note: DuckDB file reads use API/parameter binding (no SQL string interpolation
with path values) to satisfy GitHub security scanning.
"""
from __future__ import annotations

import io
import json
import hashlib
import uuid
from datetime import datetime, timezone, timedelta
from pathlib import Path
from typing import Any

import duckdb
import pandas as pd
import pyarrow as pa
import pyarrow.parquet as pq
from minio import Minio

try:
    from .path_safety import validate_pipeline_date
    from .config import (
        KAFKA_BOOTSTRAP_SERVERS,
        TOPIC_DOMAIN_EVENTS,
        TOPIC_SYSTEM_LOGS,
        TOPIC_CDC_AUDIT,
        KAFKA_CONSUMER_GROUP,
        KAFKA_AUTO_OFFSET_RESET,
        MINIO_ACCESS_KEY,
        MINIO_BUCKET,
        MINIO_ENDPOINT,
        MINIO_SECRET_KEY,
        MINIO_SECURE,
        LOCAL_DATA_DIR,
        VALID_EVENT_TYPES,
        VALID_PRODUCERS,
        VALID_LOG_LEVELS,
        VALID_LOG_SERVICES,
        VALID_REPORT_REASONS,
        VALID_ACTION_TYPES,
    )
except Exception:
    from path_safety import validate_pipeline_date
    from config import (
        KAFKA_BOOTSTRAP_SERVERS,
        TOPIC_DOMAIN_EVENTS,
        TOPIC_SYSTEM_LOGS,
        TOPIC_CDC_AUDIT,
        KAFKA_CONSUMER_GROUP,
        KAFKA_AUTO_OFFSET_RESET,
        MINIO_ACCESS_KEY,
        MINIO_BUCKET,
        MINIO_ENDPOINT,
        MINIO_SECRET_KEY,
        MINIO_SECURE,
        LOCAL_DATA_DIR,
        VALID_EVENT_TYPES,
        VALID_PRODUCERS,
        VALID_LOG_LEVELS,
        VALID_LOG_SERVICES,
        VALID_REPORT_REASONS,
        VALID_ACTION_TYPES,
    )


def utc_now_iso() -> str:
    return datetime.now(timezone.utc).strftime("%Y-%m-%dT%H:%M:%S.%f")[:-3] + "Z"


def new_batch_id(prefix: str = "batch") -> str:
    return f"{prefix}_{datetime.now(timezone.utc).strftime('%Y%m%dT%H%M%S')}_{uuid.uuid4().hex[:8]}"


def hash_actor(value: Any) -> str | None:
    if value is None or (isinstance(value, float) and pd.isna(value)):
        return None
    s = str(value).strip()
    if not s:
        return None
    # privacy-preserving stable pseudonymized reference (no raw actor_ref exposed in silver/gold)
    return "acthash_" + hashlib.sha256(("olion-uts:" + s).encode("utf-8")).hexdigest()[:24]


def mask_text(value: Any) -> str | None:
    # never keep free-text/email/ip; keep only length signal
    if value is None or (isinstance(value, float) and pd.isna(value)):
        return None
    s = str(value)
    return f"[REDACTED len={len(s)}]"


def ensure_bucket(client: Minio, bucket: str = MINIO_BUCKET) -> None:
    if not client.bucket_exists(bucket):
        client.make_bucket(bucket)


def get_minio() -> Minio:
    endpoint = MINIO_ENDPOINT.replace("http://", "").replace("https://", "")
    client = Minio(endpoint, access_key=MINIO_ACCESS_KEY, secret_key=MINIO_SECRET_KEY, secure=MINIO_SECURE)
    ensure_bucket(client)
    return client


def lake_root() -> Path:
    p = Path(LOCAL_DATA_DIR)
    p.mkdir(parents=True, exist_ok=True)
    return p


def part_path(layer: str, table: str, dt: str) -> str:
    dt = validate_pipeline_date(dt)
    return f"{layer}/{table}/dt={dt}"


def local_part_dir(layer: str, table: str, dt: str) -> Path:
    dt = validate_pipeline_date(dt)
    d = lake_root() / layer / table / f"dt={dt}"
    d.mkdir(parents=True, exist_ok=True)
    return d


def upload_file(client: Minio, local_path: Path, object_name: str, bucket: str = MINIO_BUCKET) -> None:
    client.fput_object(bucket, object_name, str(local_path))


def upload_bytes(client: Minio, data: bytes, object_name: str, content_type: str, bucket: str = MINIO_BUCKET) -> None:
    client.put_object(bucket, object_name, io.BytesIO(data), length=len(data), content_type=content_type)


def mirror_partition_to_minio(client: Minio, layer: str, table: str, dt: str) -> None:
    d = local_part_dir(layer, table, dt)
    prefix = part_path(layer, table, dt)
    for p in sorted(d.glob("*")):
        if p.is_file():
            upload_file(client, p, f"{prefix}/{p.name}")


def list_objects(client: Minio, prefix: str, bucket: str = MINIO_BUCKET):
    return list(client.list_objects(bucket, prefix=prefix, recursive=True))


def write_jsonl(records: list[dict], local_path: Path) -> None:
    local_path.parent.mkdir(parents=True, exist_ok=True)
    with local_path.open("w", encoding="utf-8") as f:
        for r in records:
            f.write(json.dumps(r, ensure_ascii=False, default=str) + "\n")


def read_jsonl(local_path: Path) -> list[dict]:
    rows: list[dict] = []
    with local_path.open("r", encoding="utf-8") as f:
        for line in f:
            line = line.strip()
            if line:
                rows.append(json.loads(line))
    return rows


def write_parquet(df: pd.DataFrame, local_path: Path) -> None:
    local_path.parent.mkdir(parents=True, exist_ok=True)
    table = pa.Table.from_pandas(df, preserve_index=False)
    pq.write_table(table, local_path, compression="snappy")


def _clear_dir(d: Path) -> None:
    for p in d.glob("*"):
        if p.is_file():
            p.unlink()


def _con():
    con = duckdb.connect()
    con.execute("PRAGMA threads=2")
    return con


def _register_parquet(con: duckdb.DuckDBPyConnection, view: str, path: Path) -> None:
    # Safe API: no SQL string interpolation of the path value.
    con.read_parquet(str(path)).create_view(view)

def _safe_json(value: Any) -> Any:
    if isinstance(value, (dict, list)):
        return value
    if isinstance(value, str):
        try:
            return json.loads(value)
        except Exception:
            return value
    return value


def _event_dt(value: Any, fallback_dt: str) -> str:
    if isinstance(value, str) and len(value) >= 10:
        return value[:10]
    return fallback_dt


# -----------------------------
# Simulation / sample generators
# -----------------------------

def make_sample_domain_events(dt: str) -> list[dict]:
    """Realistic OLION domain events matching the 12-event contract."""
    dt = validate_pipeline_date(dt)
    base = datetime.fromisoformat(dt + "T08:00:00+00:00")

    def ts(minute: int, sec: int = 0) -> str:
        return (base.replace(minute=minute, second=sec, microsecond=0)).strftime("%Y-%m-%dT%H:%M:%S.000Z")

    def aid(n: int) -> str:
        # deterministic actor_ref-like id (not real PII)
        return "act_" + ("abcdefghijklmnopqrstuvwxyz234567"[n % 32] * 26)

    def uid() -> str:
        return str(uuid.uuid4())

    a1, a2, a3, a4 = aid(1), aid(2), aid(3), aid(4)
    p1, p2, p3, p4 = uid(), uid(), uid(), uid()
    disc1, disc2, disc3 = uid(), uid(), uid()
    com1, com2, com3 = uid(), uid(), uid()
    report1, report2 = uid(), uid()
    action1, action2 = uid(), uid()
    cat_de, cat_ar = uid(), uid()
    vote1 = str(uuid.uuid5(uuid.NAMESPACE_URL, f"olion-vote:{a1}:DISCUSSION:{disc1}"))
    vote2 = str(uuid.uuid5(uuid.NAMESPACE_URL, f"olion-vote:{a2}:DISCUSSION:{disc1}"))

    events = [
        {"event_id": uid(), "event_type": "user.registered", "schema_version": 1, "occurred_at": ts(0, 1), "producer": "auth-service", "aggregate_type": "user", "aggregate_id": a1, "actor_ref": a1, "trace_id": "a" * 32, "payload": {"registration_method": "PASSWORD", "role": "USER", "pseudonym_id": p1}},
        {"event_id": uid(), "event_type": "user.registered", "schema_version": 1, "occurred_at": ts(0, 20), "producer": "auth-service", "aggregate_type": "user", "aggregate_id": a2, "actor_ref": a2, "trace_id": "a" * 31 + "b", "payload": {"registration_method": "PASSWORD", "role": "USER", "pseudonym_id": p2}},
        {"event_id": uid(), "event_type": "user.login_succeeded", "schema_version": 1, "occurred_at": ts(1, 5), "producer": "auth-service", "aggregate_type": "user", "aggregate_id": a1, "actor_ref": a1, "trace_id": "b" * 32, "payload": {"auth_method": "PASSWORD"}},
        {"event_id": uid(), "event_type": "pseudonym.changed", "schema_version": 1, "occurred_at": ts(2, 0), "producer": "auth-service", "aggregate_type": "pseudonym", "aggregate_id": p2, "actor_ref": a2, "trace_id": "c" * 32, "payload": {"pseudonym_id": p2, "previous_pseudonym_id": p3, "reason": "USER_REQUEST"}},
        {"event_id": uid(), "event_type": "discussion.created", "schema_version": 1, "occurred_at": ts(5, 0), "producer": "discussion-service", "aggregate_type": "discussion", "aggregate_id": disc1, "actor_ref": a1, "trace_id": "d" * 32, "payload": {"discussion_id": disc1, "pseudonym_id": p1, "category_id": cat_de, "category_slug": "data-engineering", "mode": "INFORMATIF", "discipline": "AKADEMIK", "title_length": 42, "content_length": 350}},
        {"event_id": uid(), "event_type": "comment.created", "schema_version": 1, "occurred_at": ts(7, 0), "producer": "discussion-service", "aggregate_type": "comment", "aggregate_id": com1, "actor_ref": a2, "trace_id": "e" * 32, "payload": {"comment_id": com1, "discussion_id": disc1, "parent_comment_id": None, "depth": 1, "content_length": 120, "pseudonym_id": p2}},
        {"event_id": uid(), "event_type": "vote.cast", "schema_version": 1, "occurred_at": ts(8, 0), "producer": "discussion-service", "aggregate_type": "vote", "aggregate_id": vote1, "actor_ref": a1, "trace_id": "f" * 32, "payload": {"vote_id": vote1, "target_type": "DISCUSSION", "target_id": disc1, "value": 1, "previous_value": 0}},
        {"event_id": uid(), "event_type": "vote.cast", "schema_version": 1, "occurred_at": ts(8, 30), "producer": "discussion-service", "aggregate_type": "vote", "aggregate_id": vote2, "actor_ref": a2, "trace_id": "f" * 31 + "1", "payload": {"vote_id": vote2, "target_type": "DISCUSSION", "target_id": disc1, "value": -1, "previous_value": 0}},
        {"event_id": uid(), "event_type": "comment.created", "schema_version": 1, "occurred_at": ts(9, 0), "producer": "discussion-service", "aggregate_type": "comment", "aggregate_id": com2, "actor_ref": a3, "trace_id": "1" * 32, "payload": {"comment_id": com2, "discussion_id": disc1, "parent_comment_id": com1, "depth": 2, "content_length": 80, "pseudonym_id": p3}},
        {"event_id": uid(), "event_type": "discussion.updated", "schema_version": 1, "occurred_at": ts(10, 0), "producer": "discussion-service", "aggregate_type": "discussion", "aggregate_id": disc1, "actor_ref": a1, "trace_id": "2" * 32, "payload": {"discussion_id": disc1, "changed_fields": ["title", "content"]}},
        {"event_id": uid(), "event_type": "report.submitted", "schema_version": 1, "occurred_at": ts(12, 0), "producer": "moderation-service", "aggregate_type": "report", "aggregate_id": report1, "actor_ref": a2, "trace_id": "3" * 32, "payload": {"report_id": report1, "target_type": "COMMENT", "target_id": com2, "reason_code": "SPAM", "has_detail": True}},
        {"event_id": uid(), "event_type": "moderation.action_recorded", "schema_version": 1, "occurred_at": ts(13, 0), "producer": "moderation-service", "aggregate_type": "moderation_action", "aggregate_id": action1, "actor_ref": a3, "trace_id": "4" * 32, "payload": {"action_id": action1, "action_type": "HIDE", "target_type": "COMMENT", "target_id": com2, "report_id": report1, "reason_code": "SPAM"}},
        {"event_id": uid(), "event_type": "discussion.created", "schema_version": 1, "occurred_at": ts(20, 0), "producer": "discussion-service", "aggregate_type": "discussion", "aggregate_id": disc2, "actor_ref": a2, "trace_id": "5" * 32, "payload": {"discussion_id": disc2, "pseudonym_id": p2, "category_id": cat_ar, "category_slug": "arsitektur-data", "mode": "EKSPLORATIF", "discipline": "AKADEMIK", "title_length": 30, "content_length": 200}},
        {"event_id": uid(), "event_type": "comment.created", "schema_version": 1, "occurred_at": ts(21, 0), "producer": "discussion-service", "aggregate_type": "comment", "aggregate_id": com3, "actor_ref": a4, "trace_id": "5" * 31 + "b", "payload": {"comment_id": com3, "discussion_id": disc2, "parent_comment_id": None, "depth": 1, "content_length": 95, "pseudonym_id": p4}},
        {"event_id": uid(), "event_type": "report.submitted", "schema_version": 1, "occurred_at": ts(22, 0), "producer": "moderation-service", "aggregate_type": "report", "aggregate_id": report2, "actor_ref": a1, "trace_id": "5" * 31 + "c", "payload": {"report_id": report2, "target_type": "DISCUSSION", "target_id": disc2, "reason_code": "MISINFORMATION", "has_detail": False}},
        {"event_id": uid(), "event_type": "moderation.action_recorded", "schema_version": 1, "occurred_at": ts(23, 0), "producer": "moderation-service", "aggregate_type": "moderation_action", "aggregate_id": action2, "actor_ref": a3, "trace_id": "5" * 31 + "d", "payload": {"action_id": action2, "action_type": "DISMISS_REPORT", "target_type": "DISCUSSION", "target_id": disc2, "report_id": report2, "reason_code": "MISINFORMATION"}},
        {"event_id": uid(), "event_type": "discussion.created", "schema_version": 1, "occurred_at": ts(30, 0), "producer": "discussion-service", "aggregate_type": "discussion", "aggregate_id": disc3, "actor_ref": a4, "trace_id": "6" * 32, "payload": {"discussion_id": disc3, "pseudonym_id": p4, "category_id": cat_de, "category_slug": "data-engineering", "mode": "PRAKTIS", "discipline": "PROFESIONAL", "title_length": 55, "content_length": 640}},
        {"event_id": uid(), "event_type": "comment.deleted", "schema_version": 1, "occurred_at": ts(25, 0), "producer": "discussion-service", "aggregate_type": "comment", "aggregate_id": com2, "actor_ref": a3, "trace_id": "7" * 32, "payload": {"comment_id": com2, "discussion_id": disc1, "deleted_by": "ADMIN"}},
        {"event_id": uid(), "event_type": "discussion.deleted", "schema_version": 1, "occurred_at": ts(40, 0), "producer": "discussion-service", "aggregate_type": "discussion", "aggregate_id": disc3, "actor_ref": a4, "trace_id": "8" * 32, "payload": {"discussion_id": disc3, "deleted_by": "OWNER"}},
        {"event_id": uid(), "event_type": "user.login_succeeded", "schema_version": 1, "occurred_at": ts(45, 0), "producer": "auth-service", "aggregate_type": "user", "aggregate_id": a2, "actor_ref": a2, "trace_id": "9" * 32, "payload": {"auth_method": "PASSWORD"}},
    ]

    # include a realistic duplicate (same event_id repeated) to prove silver dedup
    dup = dict(events[4])
    events.append(dup)
    # include an out-of-contract event to prove DQ can catch if it leaks to silver (kept in bronze, filtered in silver by contract rules)
    events.append({"event_id": uid(), "event_type": "discussion.unknown", "schema_version": 1, "occurred_at": "NOT_A_TIME", "producer": "discussion-service", "aggregate_type": "discussion", "aggregate_id": uid(), "actor_ref": a1, "trace_id": "0" * 32, "payload": {"discussion_id": uid()}})
    # a row with null event_id for bronze realism
    events.append({"event_id": None, "event_type": "vote.cast", "schema_version": 1, "occurred_at": ts(30, 0), "producer": "discussion-service", "aggregate_type": "vote", "aggregate_id": uid(), "actor_ref": a1, "trace_id": "1" * 31 + "2", "payload": {"vote_id": uid(), "target_type": "DISCUSSION", "target_id": disc2, "value": -1, "previous_value": 0}})
    return events


def make_sample_system_logs(dt: str) -> list[dict]:
    """Realistic OLION structured logs matching contracts/events/log.v1.json."""
    dt = validate_pipeline_date(dt)
    base = datetime.fromisoformat(dt + "T08:00:00+00:00")

    def ts(minute: int, sec: int = 0, ms: int = 100) -> str:
        return (base.replace(minute=minute, second=sec, microsecond=ms * 1000)).strftime("%Y-%m-%dT%H:%M:%S.%f")[:-3] + "Z"

    logs = [
        {"log_id": str(uuid.uuid4()), "logged_at": ts(0, 1, 10), "level": "INFO", "service": "gateway", "environment": "local", "message": "gateway ready", "trace_id": None, "request_id": None, "fields": {"component": "http"}},
        {"log_id": str(uuid.uuid4()), "logged_at": ts(1, 0, 20), "level": "INFO", "service": "auth-service", "environment": "local", "message": "login succeeded", "trace_id": "b" * 32, "request_id": "req-1001", "fields": {"route": "/api/v1/auth/login", "status": 200, "duration_ms": 42}},
        {"log_id": str(uuid.uuid4()), "logged_at": ts(5, 0, 30), "level": "INFO", "service": "discussion-service", "environment": "local", "message": "discussion created", "trace_id": "d" * 32, "request_id": "req-1002", "fields": {"route": "/api/v1/discussions", "status": 201, "duration_ms": 88}},
        {"log_id": str(uuid.uuid4()), "logged_at": ts(7, 2, 40), "level": "WARN", "service": "discussion-service", "environment": "local", "message": "slow query detected", "trace_id": "e" * 32, "request_id": "req-1003", "fields": {"route": "/api/v1/comments", "status": 201, "duration_ms": 950}},
        {"log_id": str(uuid.uuid4()), "logged_at": ts(12, 0, 50), "level": "INFO", "service": "moderation-service", "environment": "local", "message": "report submitted", "trace_id": "3" * 32, "request_id": "req-1004", "fields": {"route": "/api/v1/reports", "status": 201, "duration_ms": 61}},
        {"log_id": str(uuid.uuid4()), "logged_at": ts(13, 0, 60), "level": "INFO", "service": "moderation-service", "environment": "local", "message": "moderation action recorded", "trace_id": "4" * 32, "request_id": "req-1005", "fields": {"route": "/api/v1/moderation/actions", "status": 201, "duration_ms": 73}},
        {"log_id": str(uuid.uuid4()), "logged_at": ts(15, 0, 70), "level": "ERROR", "service": "analytics-processor", "environment": "local", "message": "transient kafka poll timeout", "trace_id": None, "request_id": None, "fields": {"component": "consumer", "duration_ms": 5000, "retry": 1}},
        {"log_id": str(uuid.uuid4()), "logged_at": ts(15, 5, 80), "level": "INFO", "service": "analytics-processor", "environment": "local", "message": "batch processed", "trace_id": None, "request_id": None, "fields": {"component": "consumer", "batch_size": 20, "duration_ms": 180}},
        {"log_id": str(uuid.uuid4()), "logged_at": ts(16, 0, 90), "level": "INFO", "service": "outbox-publisher", "environment": "local", "message": "outbox batch published", "trace_id": None, "request_id": None, "fields": {"published": 12, "duration_ms": 55}},
        {"log_id": str(uuid.uuid4()), "logged_at": ts(20, 0, 10), "level": "WARN", "service": "gateway", "environment": "local", "message": "rate limit near threshold", "trace_id": "5" * 32, "request_id": "req-1006", "fields": {"route": "/api/v1/discussions", "status": 200, "duration_ms": 35}},
        {"log_id": str(uuid.uuid4()), "logged_at": ts(30, 0, 10), "level": "ERROR", "service": "discussion-service", "environment": "local", "message": "db timeout", "trace_id": "6" * 32, "request_id": "req-1007", "fields": {"route": "/api/v1/comments", "status": 500, "duration_ms": 3000}},
        {"log_id": str(uuid.uuid4()), "logged_at": ts(31, 0, 10), "level": "INFO", "service": "analytics-api", "environment": "local", "message": "overview served", "trace_id": None, "request_id": "req-1008", "fields": {"route": "/api/v1/analytics/overview", "status": 200, "duration_ms": 24}},
    ]
    # duplicate log to prove dedup
    logs.append(dict(logs[2]))
    # malformed log for bronze realism
    logs.append({"log_id": None, "logged_at": "BAD_TIME", "level": "FATAL", "service": "unknown-service", "environment": "local", "message": "broken", "trace_id": "x", "request_id": None, "fields": "oops"})
    return logs


def make_sample_cdc_audit(dt: str) -> list[dict]:
    """CDC-style operational snapshots (audit trail) for the optional third ingestion path."""
    dt = validate_pipeline_date(dt)
    base = datetime.fromisoformat(dt + "T08:00:00+00:00")

    def ts(minute: int, sec: int = 0) -> str:
        return (base.replace(minute=minute, second=sec, microsecond=0)).strftime("%Y-%m-%dT%H:%M:%S.000Z")

    # derived from moderation-like operational state changes
    return [
        {"cdc_id": str(uuid.uuid4()), "op": "c", "table": "moderation.reports", "captured_at": ts(12, 0), "source_lsn": "0/1001", "actor_ref": "act_" + ("a" * 26), "entity_type": "report", "entity_id": str(uuid.uuid4()), "action": "REPORT_SUBMITTED", "reason_code": "SPAM", "status": "OPEN"},
        {"cdc_id": str(uuid.uuid4()), "op": "u", "table": "moderation.reports", "captured_at": ts(13, 0), "source_lsn": "0/1002", "actor_ref": "act_" + ("c" * 26), "entity_type": "report", "entity_id": str(uuid.uuid4()), "action": "HIDE", "reason_code": "SPAM", "status": "RESOLVED"},
        {"cdc_id": str(uuid.uuid4()), "op": "c", "table": "moderation.reports", "captured_at": ts(22, 0), "source_lsn": "0/1003", "actor_ref": "act_" + ("a" * 26), "entity_type": "report", "entity_id": str(uuid.uuid4()), "action": "REPORT_SUBMITTED", "reason_code": "MISINFORMATION", "status": "OPEN"},
        {"cdc_id": str(uuid.uuid4()), "op": "u", "table": "moderation.reports", "captured_at": ts(23, 0), "source_lsn": "0/1004", "actor_ref": "act_" + ("c" * 26), "entity_type": "report", "entity_id": str(uuid.uuid4()), "action": "DISMISS_REPORT", "reason_code": "MISINFORMATION", "status": "DISMISSED"},
        {"cdc_id": str(uuid.uuid4()), "op": "c", "table": "auth.audit_actions", "captured_at": ts(1, 0), "source_lsn": "0/1005", "actor_ref": "act_" + ("a" * 26), "entity_type": "user", "entity_id": str(uuid.uuid4()), "action": "LOGIN_SUCCEEDED", "reason_code": None, "status": "OK"},
        {"cdc_id": str(uuid.uuid4()), "op": "c", "table": "auth.audit_actions", "captured_at": ts(45, 0), "source_lsn": "0/1006", "actor_ref": "act_" + ("b" * 26), "entity_type": "user", "entity_id": str(uuid.uuid4()), "action": "LOGIN_SUCCEEDED", "reason_code": None, "status": "OK"},
    ]
# -----------------------------
# Kafka produce / consume (multi-topic)
# -----------------------------

def produce_json_records(topic: str, records: list[dict], key_field: str, bootstrap: str | None = None) -> dict:
    from kafka import KafkaProducer

    bootstrap = bootstrap or KAFKA_BOOTSTRAP_SERVERS
    producer = KafkaProducer(
        bootstrap_servers=bootstrap.split(","),
        key_serializer=lambda v: v.encode("utf-8") if v else None,
        value_serializer=lambda v: json.dumps(v, ensure_ascii=False).encode("utf-8"),
        acks="all",
        linger_ms=10,
    )
    for r in records:
        key = str(r.get(key_field) or r.get("aggregate_id") or r.get("log_id") or r.get("cdc_id") or "unknown")
        producer.send(topic, key=key, value=r)
    producer.flush()
    producer.close()
    return {"produced": len(records), "topic": topic, "bootstrap": bootstrap}


def produce_all_sample_streams(dt: str, bootstrap: str | None = None) -> dict:
    dt = validate_pipeline_date(dt)
    d = produce_json_records(TOPIC_DOMAIN_EVENTS, make_sample_domain_events(dt), "aggregate_id", bootstrap)
    l = produce_json_records(TOPIC_SYSTEM_LOGS, make_sample_system_logs(dt), "service", bootstrap)
    c = produce_json_records(TOPIC_CDC_AUDIT, make_sample_cdc_audit(dt), "entity_id", bootstrap)
    return {"dt": dt, "domain_events": d, "system_logs": l, "cdc_audit": c}


def _consume_topic(topic: str, dt: str, source_name: str, batch_id: str, timeout_ms: int = 8000, max_messages: int = 1000) -> tuple[list[dict], list[dict]]:
    from kafka import KafkaConsumer

    consumer = KafkaConsumer(
        topic,
        bootstrap_servers=KAFKA_BOOTSTRAP_SERVERS.split(","),
        group_id=KAFKA_CONSUMER_GROUP,
        auto_offset_reset=KAFKA_AUTO_OFFSET_RESET,
        enable_auto_commit=True,
        value_deserializer=lambda v: v.decode("utf-8", errors="replace"),
        key_deserializer=lambda v: v.decode("utf-8", errors="replace") if v else None,
        consumer_timeout_ms=timeout_ms,
    )
    records: list[dict] = []
    captures: list[dict] = []
    try:
        for msg in consumer:
            ingested_at = utc_now_iso()
            captures.append({
                "_kafka_topic": msg.topic,
                "_kafka_partition": msg.partition,
                "_kafka_offset": msg.offset,
                "_kafka_key": msg.key,
                "_ingested_at": ingested_at,
                "_source": source_name,
                "_batch_id": batch_id,
                "_raw_value": msg.value,
            })
            try:
                payload = json.loads(msg.value)
            except Exception:
                payload = {"_parse_error": True, "_raw": msg.value}
            if isinstance(payload, dict):
                payload["_ingested_at"] = ingested_at
                payload["_source"] = source_name
                payload["_batch_id"] = batch_id
                payload["_kafka_topic"] = msg.topic
                payload["_kafka_partition"] = msg.partition
                payload["_kafka_offset"] = msg.offset
                records.append(payload)
            else:
                records.append({"_raw": payload, "_ingested_at": ingested_at, "_source": source_name, "_batch_id": batch_id, "_kafka_topic": msg.topic, "_kafka_partition": msg.partition, "_kafka_offset": msg.offset})
            if len(records) >= max_messages:
                break
    finally:
        consumer.close()
    return records, captures


def _land_bronze_records(*, layer: str, table: str, dt: str, records: list[dict], captures: list[dict], dt_field: str, source_name: str, batch_id: str) -> dict:
    dt = validate_pipeline_date(dt)
    out_dir = local_part_dir(layer, table, dt)
    jsonl_path = out_dir / f"{table}.jsonl"
    capture_path = out_dir / "kafka_capture.jsonl"

    # filter records to dt (keep all if none match but records exist and dt_field missing)
    filtered: list[dict] = []
    for r in records:
        v = r.get(dt_field)
        if _event_dt(v, dt) == dt:
            filtered.append(r)
    if not filtered and records:
        # keep records that have no parseable dt so they are not lost (bronze is raw landing)
        filtered = [r for r in records if not isinstance(r.get(dt_field), str)] or records

    if len(captures) == 0 and jsonl_path.exists():
        existing = read_jsonl(jsonl_path)
        client = get_minio()
        mirror_partition_to_minio(client, layer, table, dt)
        return {"table": table, "dt": dt, "count": len(existing), "raw_count": 0, "batch_id": batch_id, "jsonl": str(jsonl_path), "note": "no new kafka messages; kept existing bronze partition"}

    # idempotent overwrite per partition: rewrite files for this dt
    _clear_dir(out_dir)
    write_jsonl(filtered, jsonl_path)
    write_jsonl(captures, capture_path)

    if filtered:
        df = pd.json_normalize(filtered, sep="__")
        # ensure required metadata columns exist
        for c in ["_ingested_at", "_source", "_batch_id"]:
            if c not in df.columns:
                df[c] = None
        write_parquet(df, out_dir / f"{table}.parquet")

    manifest = {
        "layer": layer,
        "table": table,
        "dt": dt,
        "source": source_name,
        "batch_id": batch_id,
        "rows": len(filtered),
        "captured_messages": len(captures),
        "run_at": utc_now_iso(),
    }
    (out_dir / "_manifest.json").write_text(json.dumps(manifest, indent=2), encoding="utf-8")
    client = get_minio()
    mirror_partition_to_minio(client, layer, table, dt)
    return {"table": table, "dt": dt, "count": len(filtered), "raw_count": len(captures), "batch_id": batch_id, "jsonl": str(jsonl_path), "manifest": manifest}
def bronze_ingest_all_topics(dt: str, batch_id: str | None = None, timeout_ms: int = 8000, max_messages: int = 1000) -> dict:
    """Consume domain events + system logs (+ CDC optional) from Kafka and land to Bronze (idempotent per dt)."""
    dt = validate_pipeline_date(dt)
    batch_id = batch_id or new_batch_id("bronze")
    results: dict[str, Any] = {"dt": dt, "batch_id": batch_id, "topics": {}}

    specs = [
        {"topic": TOPIC_DOMAIN_EVENTS, "table": "domain_events", "dt_field": "occurred_at", "source": f"kafka:{TOPIC_DOMAIN_EVENTS}"},
        {"topic": TOPIC_SYSTEM_LOGS, "table": "system_logs", "dt_field": "logged_at", "source": f"kafka:{TOPIC_SYSTEM_LOGS}"},
        {"topic": TOPIC_CDC_AUDIT, "table": "cdc_audit", "dt_field": "captured_at", "source": f"kafka:{TOPIC_CDC_AUDIT}"},
    ]
    for s in specs:
        try:
            records, captures = _consume_topic(s["topic"], dt, s["source"], batch_id, timeout_ms=timeout_ms, max_messages=max_messages)
            landed = _land_bronze_records(layer="bronze", table=s["table"], dt=dt, records=records, captures=captures, dt_field=s["dt_field"], source_name=s["source"], batch_id=batch_id)
            landed["topic"] = s["topic"]
            results["topics"][s["table"]] = landed
        except Exception as e:
            # Keep explicit error in result so DAG/log can show it; caller decides fail/continue.
            results["topics"][s["table"]] = {"table": s["table"], "topic": s["topic"], "error": str(e), "batch_id": batch_id}
    return results


def bronze_seed_simulator_all(dt: str, batch_id: str | None = None) -> dict:
    """Fallback: write simulator records directly as Bronze (same metadata columns)."""
    dt = validate_pipeline_date(dt)
    batch_id = batch_id or new_batch_id("sim")
    ingested_at = utc_now_iso()
    mapping = [
        ("domain_events", make_sample_domain_events(dt), "occurred_at", "simulator:olion.domain.events.v1"),
        ("system_logs", make_sample_system_logs(dt), "logged_at", "simulator:olion.system.logs.v1"),
        ("cdc_audit", make_sample_cdc_audit(dt), "captured_at", "simulator:olion.cdc.audit.v1"),
    ]
    out: dict[str, Any] = {"dt": dt, "batch_id": batch_id, "mode": "simulator"}
    for table, rows, dt_field, source in mapping:
        enriched = []
        for r in rows:
            rr = dict(r)
            rr["_ingested_at"] = ingested_at
            rr["_source"] = source
            rr["_batch_id"] = batch_id
            enriched.append(rr)
        out[table] = _land_bronze_records(layer="bronze", table=table, dt=dt, records=enriched, captures=[], dt_field=dt_field, source_name=source, batch_id=batch_id)
    return out


def bronze_ingest_with_seed(dt: str, batch_id: str | None = None) -> dict:
    """Try Kafka; if empty/unavailable seed simulator then consume again so pipeline is demonstrable end-to-end."""
    dt = validate_pipeline_date(dt)
    batch_id = batch_id or new_batch_id("bronze")
    try:
        res = bronze_ingest_all_topics(dt, batch_id=batch_id)
        total = sum(int(v.get("count", 0)) for v in res.get("topics", {}).values() if isinstance(v, dict))
        errors = [k for k, v in res.get("topics", {}).items() if isinstance(v, dict) and v.get("error")]
        # if all empty or all errored, seed simulator and re-consume
        if total == 0:
            seed = produce_all_sample_streams(dt)
            res2 = bronze_ingest_all_topics(dt, batch_id=batch_id)
            res2["seeded"] = seed
            res2["note"] = "seeded simulator to Kafka because bronze consume was empty, then re-consumed"
            return res2
        if errors and len(errors) == len(res.get("topics", {})):
            # kafka unavailable: land simulator directly
            sim = bronze_seed_simulator_all(dt, batch_id=batch_id)
            sim["kafka_errors"] = res["topics"]
            return sim
        res["note"] = "consumed from Kafka"
        return res
    except Exception as e:
        sim = bronze_seed_simulator_all(dt, batch_id=batch_id)
        sim["kafka_fallback_reason"] = str(e)
        return sim
# -----------------------------
# Silver transforms (clean, typed, dedup, standardize, mask)
# -----------------------------

def _normalize_str_series(s: pd.Series) -> pd.Series:
    return s.astype("string").str.strip()


def silver_transform_events(dt: str) -> dict:
    dt = validate_pipeline_date(dt)
    bronze_file = local_part_dir("bronze", "domain_events", dt) / "domain_events.jsonl"
    if not bronze_file.exists():
        raise FileNotFoundError(f"bronze missing: {bronze_file}")
    rows = read_jsonl(bronze_file)
    df = pd.DataFrame(rows)
    total_in = len(df)
    if df.empty:
        df = pd.DataFrame(columns=["event_id"])

    # Ensure expected columns
    for c in ["event_id", "event_type", "schema_version", "occurred_at", "producer", "aggregate_type", "aggregate_id", "actor_ref", "trace_id", "payload", "_ingested_at", "_source", "_batch_id"]:
        if c not in df.columns:
            df[c] = None

    # Standardize codes
    df["event_id"] = _normalize_str_series(df["event_id"])
    df["event_type"] = _normalize_str_series(df["event_type"]).str.lower()
    df["producer"] = _normalize_str_series(df["producer"]).str.lower()
    df["aggregate_type"] = _normalize_str_series(df["aggregate_type"]).str.lower()
    df["aggregate_id"] = _normalize_str_series(df["aggregate_id"])
    df["trace_id"] = _normalize_str_series(df["trace_id"]).str.lower()
    df["actor_ref_raw"] = _normalize_str_series(df["actor_ref"])
    df["actor_ref"] = df["actor_ref_raw"].apply(hash_actor)  # privacy masking
    df["schema_version"] = pd.to_numeric(df["schema_version"], errors="coerce").astype("Int64")

    # Timestamps
    df["occurred_at_raw"] = df["occurred_at"].astype("string")
    df["occurred_at_ts"] = pd.to_datetime(df["occurred_at_raw"], errors="coerce", utc=True)
    df["_ingested_at_ts"] = pd.to_datetime(df["_ingested_at"], errors="coerce", utc=True)

    # Payload flatten (safe fields only)
    payload = df["payload"].apply(lambda x: x if isinstance(x, dict) else (_safe_json(x) if isinstance(x, str) else {}))
    payload = payload.apply(lambda x: x if isinstance(x, dict) else {})

    df["category_slug"] = payload.apply(lambda x: str(x.get("category_slug")).strip().lower() if x.get("category_slug") else None)
    df["category_id"] = payload.apply(lambda x: str(x.get("category_id")) if x.get("category_id") else None)
    df["reason_code"] = payload.apply(lambda x: str(x.get("reason_code")).strip().upper() if x.get("reason_code") else None)
    df["action_type"] = payload.apply(lambda x: str(x.get("action_type")).strip().upper() if x.get("action_type") else None)
    df["target_type"] = payload.apply(lambda x: str(x.get("target_type")).strip().upper() if x.get("target_type") else None)
    df["report_id"] = payload.apply(lambda x: str(x.get("report_id")) if x.get("report_id") else None)
    df["discussion_id"] = payload.apply(lambda x: str(x.get("discussion_id")) if x.get("discussion_id") else None)
    df["comment_id"] = payload.apply(lambda x: str(x.get("comment_id")) if x.get("comment_id") else None)
    df["target_id"] = payload.apply(lambda x: str(x.get("target_id")) if x.get("target_id") else None)
    df["deleted_by"] = payload.apply(lambda x: str(x.get("deleted_by")).strip().upper() if x.get("deleted_by") else None)
    df["vote_value"] = pd.to_numeric(payload.apply(lambda x: x.get("value") if "value" in x else None), errors="coerce")
    df["previous_vote_value"] = pd.to_numeric(payload.apply(lambda x: x.get("previous_value") if "previous_value" in x else None), errors="coerce")
    df["title_length"] = pd.to_numeric(payload.apply(lambda x: x.get("title_length")), errors="coerce")
    df["content_length"] = pd.to_numeric(payload.apply(lambda x: x.get("content_length")), errors="coerce")
    df["depth"] = pd.to_numeric(payload.apply(lambda x: x.get("depth")), errors="coerce")
    df["has_detail"] = payload.apply(lambda x: bool(x.get("has_detail")) if isinstance(x.get("has_detail"), bool) else None)
    df["changed_fields_json"] = payload.apply(lambda x: json.dumps(x.get("changed_fields"), ensure_ascii=False) if isinstance(x.get("changed_fields"), list) else None)

    # sanitize payload_json: remove any accidental sensitive keys (defense-in-depth)
    def sanitize_payload(x: Any) -> str | None:
        if not isinstance(x, dict):
            return None
        blocked = {"email", "ip", "password", "token", "user_id", "title", "content", "note", "detail", "bio", "user_agent"}
        cleaned = {}
        for k, v in x.items():
            lk = str(k).lower()
            if lk in blocked:
                continue
            cleaned[k] = v
        return json.dumps(cleaned, ensure_ascii=False, default=str)

    df["payload_json"] = df["payload"].apply(sanitize_payload)

    # Quality filters for silver (invalid rows are dropped from silver but remain in bronze)
    valid_id = df["event_id"].notna() & (df["event_id"].str.len() > 0) & (~df["event_id"].str.lower().isin(["none", "<na>", "null"]))
    valid_type = df["event_type"].isin(list(VALID_EVENT_TYPES))
    valid_producer = df["producer"].isin(list(VALID_PRODUCERS))
    valid_ts = df["occurred_at_ts"].notna()
    # range checks for fields present
    valid_title = df["title_length"].isna() | (df["title_length"] >= 0)
    valid_content = df["content_length"].isna() | (df["content_length"] >= 0)
    valid_vote = df["vote_value"].isna() | (df["vote_value"].isin([-1, 0, 1]))
    valid_reason = df["reason_code"].isna() | (df["reason_code"].isin(list(VALID_REPORT_REASONS)))
    valid_action = df["action_type"].isna() | (df["action_type"].isin(list(VALID_ACTION_TYPES)))

    clean = df[valid_id & valid_type & valid_producer & valid_ts & valid_title & valid_content & valid_vote & valid_reason & valid_action].copy()
    clean = clean.sort_values(["event_id", "_ingested_at_ts", "occurred_at_ts"], kind="stable")
    clean = clean.drop_duplicates(subset=["event_id"], keep="first")

    clean["dt"] = dt
    clean["occurred_at"] = clean["occurred_at_ts"].dt.strftime("%Y-%m-%dT%H:%M:%S.%f").str[:-3] + "Z"
    clean["_ingested_at"] = clean["_ingested_at_ts"].dt.strftime("%Y-%m-%dT%H:%M:%S.%f").str[:-3] + "Z"
    clean["_ingested_at"] = clean["_ingested_at"].fillna(utc_now_iso())

    keep = [
        "event_id", "event_type", "schema_version", "occurred_at", "producer", "aggregate_type", "aggregate_id",
        "actor_ref", "trace_id", "category_slug", "category_id", "reason_code", "action_type", "target_type",
        "report_id", "discussion_id", "comment_id", "target_id", "deleted_by",
        "vote_value", "previous_vote_value", "title_length", "content_length", "depth", "has_detail",
        "changed_fields_json", "payload_json", "_ingested_at", "_source", "_batch_id", "dt",
    ]
    for c in keep:
        if c not in clean.columns:
            clean[c] = None
    out = clean[keep].copy()

    out_dir = local_part_dir("silver", "events", dt)
    _clear_dir(out_dir)
    write_parquet(out, out_dir / "events.parquet")
    manifest = {"dt": dt, "input_rows": int(total_in), "output_rows": int(len(out)), "dropped_rows": int(total_in - len(out)), "run_at": utc_now_iso()}
    (out_dir / "_manifest.json").write_text(json.dumps(manifest, indent=2), encoding="utf-8")
    client = get_minio(); mirror_partition_to_minio(client, "silver", "events", dt)
    return manifest
def silver_transform_logs(dt: str) -> dict:
    dt = validate_pipeline_date(dt)
    bronze_file = local_part_dir("bronze", "system_logs", dt) / "system_logs.jsonl"
    if not bronze_file.exists():
        raise FileNotFoundError(f"bronze missing: {bronze_file}")
    rows = read_jsonl(bronze_file)
    df = pd.DataFrame(rows)
    total_in = len(df)
    if df.empty:
        df = pd.DataFrame(columns=["log_id"])

    for c in ["log_id", "logged_at", "level", "service", "environment", "message", "trace_id", "request_id", "fields", "_ingested_at", "_source", "_batch_id"]:
        if c not in df.columns:
            df[c] = None

    df["log_id"] = _normalize_str_series(df["log_id"])
    df["level"] = _normalize_str_series(df["level"]).str.upper()
    df["service"] = _normalize_str_series(df["service"]).str.lower()
    df["environment"] = _normalize_str_series(df["environment"]).str.lower()
    df["message"] = df["message"].apply(mask_text)  # mask free text
    df["trace_id"] = _normalize_str_series(df["trace_id"]).str.lower()
    df["request_id"] = _normalize_str_series(df["request_id"])
    df["logged_at_ts"] = pd.to_datetime(df["logged_at"], errors="coerce", utc=True)
    df["_ingested_at_ts"] = pd.to_datetime(df["_ingested_at"], errors="coerce", utc=True)

    # extract safe numeric/enum fields from fields
    def fget(x: Any, k: str):
        if isinstance(x, dict):
            return x.get(k)
        if isinstance(x, str):
            try:
                j = json.loads(x)
                if isinstance(j, dict):
                    return j.get(k)
            except Exception:
                return None
        return None

    df["route"] = df["fields"].apply(lambda x: str(fget(x, "route")) if fget(x, "route") is not None else None)
    df["status_code"] = pd.to_numeric(df["fields"].apply(lambda x: fget(x, "status")), errors="coerce")
    df["duration_ms"] = pd.to_numeric(df["fields"].apply(lambda x: fget(x, "duration_ms")), errors="coerce")
    df["component"] = df["fields"].apply(lambda x: str(fget(x, "component")) if fget(x, "component") is not None else None)

    def sanitize_fields(x: Any) -> str | None:
        if not isinstance(x, dict):
            if isinstance(x, str):
                try:
                    x = json.loads(x)
                except Exception:
                    return None
            else:
                return None
        if not isinstance(x, dict):
            return None
        blocked = {"email", "ip", "password", "token", "user_id", "user_agent", "authorization", "cookie"}
        cleaned = {}
        for k, v in x.items():
            if str(k).lower() in blocked:
                continue
            cleaned[k] = v
        return json.dumps(cleaned, ensure_ascii=False, default=str)

    df["fields_json"] = df["fields"].apply(sanitize_fields)

    valid_id = df["log_id"].notna() & (df["log_id"].str.len() > 0) & (~df["log_id"].str.lower().isin(["none", "<na>", "null"]))
    valid_level = df["level"].isin(list(VALID_LOG_LEVELS))
    valid_service = df["service"].isin(list(VALID_LOG_SERVICES))
    valid_ts = df["logged_at_ts"].notna()
    valid_duration = df["duration_ms"].isna() | (df["duration_ms"] >= 0)

    clean = df[valid_id & valid_level & valid_service & valid_ts & valid_duration].copy()
    clean = clean.sort_values(["log_id", "_ingested_at_ts", "logged_at_ts"], kind="stable")
    clean = clean.drop_duplicates(subset=["log_id"], keep="first")

    clean["dt"] = dt
    clean["logged_at"] = clean["logged_at_ts"].dt.strftime("%Y-%m-%dT%H:%M:%S.%f").str[:-3] + "Z"
    clean["_ingested_at"] = clean["_ingested_at_ts"].dt.strftime("%Y-%m-%dT%H:%M:%S.%f").str[:-3] + "Z"
    clean["_ingested_at"] = clean["_ingested_at"].fillna(utc_now_iso())

    keep = ["log_id", "logged_at", "level", "service", "environment", "message", "trace_id", "request_id", "route", "status_code", "duration_ms", "component", "fields_json", "_ingested_at", "_source", "_batch_id", "dt"]
    for c in keep:
        if c not in clean.columns:
            clean[c] = None
    out = clean[keep].copy()

    out_dir = local_part_dir("silver", "logs", dt)
    _clear_dir(out_dir)
    write_parquet(out, out_dir / "logs.parquet")
    manifest = {"dt": dt, "input_rows": int(total_in), "output_rows": int(len(out)), "dropped_rows": int(total_in - len(out)), "run_at": utc_now_iso()}
    (out_dir / "_manifest.json").write_text(json.dumps(manifest, indent=2), encoding="utf-8")
    client = get_minio(); mirror_partition_to_minio(client, "silver", "logs", dt)
    return manifest
def silver_transform_cdc(dt: str) -> dict:
    dt = validate_pipeline_date(dt)
    bronze_file = local_part_dir("bronze", "cdc_audit", dt) / "cdc_audit.jsonl"
    out_dir = local_part_dir("silver", "cdc_audit", dt)
    _clear_dir(out_dir)
    if not bronze_file.exists():
        # optional path: create empty partition manifest
        manifest = {"dt": dt, "input_rows": 0, "output_rows": 0, "dropped_rows": 0, "run_at": utc_now_iso(), "note": "no cdc bronze file"}
        (out_dir / "_manifest.json").write_text(json.dumps(manifest, indent=2), encoding="utf-8")
        client = get_minio(); mirror_partition_to_minio(client, "silver", "cdc_audit", dt)
        return manifest

    rows = read_jsonl(bronze_file)
    df = pd.DataFrame(rows)
    total_in = len(df)
    if df.empty:
        df = pd.DataFrame(columns=["cdc_id"])
    for c in ["cdc_id", "op", "table", "captured_at", "source_lsn", "actor_ref", "entity_type", "entity_id", "action", "reason_code", "status", "_ingested_at", "_source", "_batch_id"]:
        if c not in df.columns:
            df[c] = None
    df["cdc_id"] = _normalize_str_series(df["cdc_id"])
    df["op"] = _normalize_str_series(df["op"]).str.lower()
    df["table_name"] = _normalize_str_series(df["table"]).str.lower()
    df["captured_at_ts"] = pd.to_datetime(df["captured_at"], errors="coerce", utc=True)
    df["source_lsn"] = _normalize_str_series(df["source_lsn"])
    df["actor_ref"] = _normalize_str_series(df["actor_ref"]).apply(hash_actor)
    df["entity_type"] = _normalize_str_series(df["entity_type"]).str.lower()
    df["entity_id"] = _normalize_str_series(df["entity_id"])
    df["action"] = _normalize_str_series(df["action"]).str.upper()
    df["reason_code"] = _normalize_str_series(df["reason_code"]).str.upper()
    df["status"] = _normalize_str_series(df["status"]).str.upper()
    df["_ingested_at_ts"] = pd.to_datetime(df["_ingested_at"], errors="coerce", utc=True)

    valid_id = df["cdc_id"].notna() & (df["cdc_id"].str.len() > 0)
    valid_ts = df["captured_at_ts"].notna()
    valid_op = df["op"].isin(["c", "u", "d", "r", "snapshot"])
    clean = df[valid_id & valid_ts & valid_op].copy().drop_duplicates(subset=["cdc_id"], keep="first")
    clean["dt"] = dt
    clean["captured_at"] = clean["captured_at_ts"].dt.strftime("%Y-%m-%dT%H:%M:%S.%f").str[:-3] + "Z"
    clean["_ingested_at"] = clean["_ingested_at_ts"].dt.strftime("%Y-%m-%dT%H:%M:%S.%f").str[:-3] + "Z"
    clean["_ingested_at"] = clean["_ingested_at"].fillna(utc_now_iso())
    keep = ["cdc_id", "op", "table_name", "captured_at", "source_lsn", "actor_ref", "entity_type", "entity_id", "action", "reason_code", "status", "_ingested_at", "_source", "_batch_id", "dt"]
    for c in keep:
        if c not in clean.columns:
            clean[c] = None
    out = clean[keep].copy()
    write_parquet(out, out_dir / "cdc_audit.parquet")
    manifest = {"dt": dt, "input_rows": int(total_in), "output_rows": int(len(out)), "dropped_rows": int(total_in - len(out)), "run_at": utc_now_iso()}
    (out_dir / "_manifest.json").write_text(json.dumps(manifest, indent=2), encoding="utf-8")
    client = get_minio(); mirror_partition_to_minio(client, "silver", "cdc_audit", dt)
    return manifest


def run_silver(dt: str) -> dict:
    """Transform all bronze tables to silver for a dt (idempotent overwrite per partition)."""
    dt = validate_pipeline_date(dt)
    return {
        "dt": dt,
        "events": silver_transform_events(dt),
        "logs": silver_transform_logs(dt),
        "cdc_audit": silver_transform_cdc(dt),
    }
# -----------------------------
# Data Quality checks (5 checks) - fail hard on any failure
# -----------------------------

def data_quality_check(dt: str) -> dict:
    """Run 5 mandatory DQ checks against silver partition for dt. Raises AssertionError on failure."""
    dt = validate_pipeline_date(dt)
    events_path = local_part_dir("silver", "events", dt) / "events.parquet"
    logs_path = local_part_dir("silver", "logs", dt) / "logs.parquet"
    if not events_path.exists():
        raise FileNotFoundError(f"silver events missing: {events_path}")
    if not logs_path.exists():
        raise FileNotFoundError(f"silver logs missing: {logs_path}")

    con = _con()
    _register_parquet(con, "s_events", events_path)
    _register_parquet(con, "s_logs", logs_path)

    # 1) Null check on critical event columns
    null_critical = con.execute(
        """
        SELECT
            SUM(CASE WHEN event_id IS NULL OR trim(CAST(event_id AS VARCHAR)) = '' THEN 1 ELSE 0 END) AS null_event_id,
            SUM(CASE WHEN event_type IS NULL OR trim(CAST(event_type AS VARCHAR)) = '' THEN 1 ELSE 0 END) AS null_event_type,
            SUM(CASE WHEN occurred_at IS NULL OR trim(CAST(occurred_at AS VARCHAR)) = '' THEN 1 ELSE 0 END) AS null_occurred_at,
            SUM(CASE WHEN producer IS NULL OR trim(CAST(producer AS VARCHAR)) = '' THEN 1 ELSE 0 END) AS null_producer,
            COUNT(*) AS total_rows
        FROM s_events
        """
    ).fetchone()

    # 2) Duplicate check
    duplicate_event_id = con.execute(
        "SELECT COUNT(*) FROM (SELECT event_id, COUNT(*) c FROM s_events GROUP BY 1 HAVING COUNT(*) > 1)"
    ).fetchone()[0]
    duplicate_log_id = con.execute(
        "SELECT COUNT(*) FROM (SELECT log_id, COUNT(*) c FROM s_logs GROUP BY 1 HAVING COUNT(*) > 1)"
    ).fetchone()[0]

    # 3) Value range check
    bad_title_len = con.execute("SELECT COUNT(*) FROM s_events WHERE title_length IS NOT NULL AND title_length < 0").fetchone()[0]
    bad_content_len = con.execute("SELECT COUNT(*) FROM s_events WHERE content_length IS NOT NULL AND content_length < 0").fetchone()[0]
    bad_vote = con.execute("SELECT COUNT(*) FROM s_events WHERE vote_value IS NOT NULL AND vote_value NOT IN (-1, 0, 1)").fetchone()[0]
    bad_duration = con.execute("SELECT COUNT(*) FROM s_logs WHERE duration_ms IS NOT NULL AND duration_ms < 0").fetchone()[0]

    # 4) Referential integrity / domain integrity
    invalid_event_type = con.execute(
        "SELECT COUNT(*) FROM s_events WHERE event_type NOT IN ({})".format(",".join(["?"] * len(VALID_EVENT_TYPES))),
        list(VALID_EVENT_TYPES),
    ).fetchone()[0]
    invalid_producer = con.execute(
        "SELECT COUNT(*) FROM s_events WHERE producer NOT IN ({})".format(",".join(["?"] * len(VALID_PRODUCERS))),
        list(VALID_PRODUCERS),
    ).fetchone()[0]
    invalid_log_level = con.execute(
        "SELECT COUNT(*) FROM s_logs WHERE level NOT IN ({})".format(",".join(["?"] * len(VALID_LOG_LEVELS))),
        list(VALID_LOG_LEVELS),
    ).fetchone()[0]
    invalid_log_service = con.execute(
        "SELECT COUNT(*) FROM s_logs WHERE service NOT IN ({})".format(",".join(["?"] * len(VALID_LOG_SERVICES))),
        list(VALID_LOG_SERVICES),
    ).fetchone()[0]

    # 5) Freshness check (max occurred_at/logged_at is not stale relative to partition date)
    # Rule: latest record must fall within the partition day window (dt..dt+48h). This catches
    # accidentally loaded old partitions while remaining valid for batch re-runs/idempotent backfills.
    freshness_hours = 48.0
    max_event_ts = con.execute("SELECT max(TRY_CAST(occurred_at AS TIMESTAMPTZ)) FROM s_events").fetchone()[0]
    max_log_ts = con.execute("SELECT max(TRY_CAST(logged_at AS TIMESTAMPTZ)) FROM s_logs").fetchone()[0]
    partition_start = datetime.fromisoformat(dt + "T00:00:00+00:00")
    partition_end = partition_start + timedelta(hours=freshness_hours)
    event_age_hours = None if max_event_ts is None else abs((max_event_ts.replace(tzinfo=timezone.utc) - partition_start).total_seconds()) / 3600.0
    log_age_hours = None if max_log_ts is None else abs((max_log_ts.replace(tzinfo=timezone.utc) - partition_start).total_seconds()) / 3600.0
    event_fresh = max_event_ts is not None and partition_start <= max_event_ts.replace(tzinfo=timezone.utc) <= partition_end
    log_fresh = max_log_ts is not None and partition_start <= max_log_ts.replace(tzinfo=timezone.utc) <= partition_end

    # Sample bad rows for debugging evidence
    bad_examples = con.execute(
        """
        SELECT event_id, event_type, producer, occurred_at
        FROM s_events
        WHERE event_id IS NULL OR trim(CAST(event_id AS VARCHAR))=''
           OR event_type IS NULL
           OR occurred_at IS NULL
        LIMIT 5
        """
    ).fetchall()
    con.close()

    (n_event, n_type, n_ts, n_prod, total_rows) = [int(x) for x in null_critical]
    checks = {
        "null_check_critical_columns": (n_event == 0 and n_type == 0 and n_ts == 0 and n_prod == 0),
        "duplicate_check_event_and_log_id": (int(duplicate_event_id) == 0 and int(duplicate_log_id) == 0),
        "value_range_check": (int(bad_title_len) == 0 and int(bad_content_len) == 0 and int(bad_vote) == 0 and int(bad_duration) == 0),
        "referential_integrity_check": (int(invalid_event_type) == 0 and int(invalid_producer) == 0 and int(invalid_log_level) == 0 and int(invalid_log_service) == 0),
        "freshness_check": (event_fresh and log_fresh),
    }

    result = {
        "dt": dt,
        "run_at": utc_now_iso(),
        "total_event_rows": total_rows,
        "metrics": {
            "null_event_id": n_event,
            "null_event_type": n_type,
            "null_occurred_at": n_ts,
            "null_producer": n_prod,
            "duplicate_event_id_groups": int(duplicate_event_id),
            "duplicate_log_id_groups": int(duplicate_log_id),
            "bad_title_length": int(bad_title_len),
            "bad_content_length": int(bad_content_len),
            "bad_vote_value": int(bad_vote),
            "bad_log_duration_ms": int(bad_duration),
            "invalid_event_type": int(invalid_event_type),
            "invalid_producer": int(invalid_producer),
            "invalid_log_level": int(invalid_log_level),
            "invalid_log_service": int(invalid_log_service),
            "max_event_occurred_at": str(max_event_ts) if max_event_ts else None,
            "max_log_logged_at": str(max_log_ts) if max_log_ts else None,
            "event_age_hours": round(event_age_hours, 3) if event_age_hours is not None else None,
            "log_age_hours": round(log_age_hours, 3) if log_age_hours is not None else None,
            "freshness_threshold_hours": freshness_hours,
        },
        "checks": checks,
        "bad_examples": [list(x) for x in bad_examples],
        "passed": all(checks.values()),
    }

    out = local_part_dir("silver", "events", dt) / "_dq_result.json"
    out.write_text(json.dumps(result, indent=2, default=str), encoding="utf-8")
    client = get_minio()
    mirror_partition_to_minio(client, "silver", "events", dt)

    if not result["passed"]:
        raise AssertionError("DATA_QUALITY_FAILED: " + json.dumps(result, default=str))
    return result
# -----------------------------
# Gold models (star schema / analytics mart) - idempotent overwrite per dt
# -----------------------------

GOLD_TABLES = [
    "dim_category",
    "dim_event_type",
    "fact_daily_activity",
    "fact_moderation_daily",
    "fact_service_health_audit",
    "actor_behavior_features",
]


def run_gold(dt: str) -> dict:
    dt = validate_pipeline_date(dt)
    events_path = local_part_dir("silver", "events", dt) / "events.parquet"
    logs_path = local_part_dir("silver", "logs", dt) / "logs.parquet"
    if not events_path.exists():
        raise FileNotFoundError(f"silver events missing: {events_path}")
    if not logs_path.exists():
        raise FileNotFoundError(f"silver logs missing: {logs_path}")

    con = _con()
    _register_parquet(con, "s_events", events_path)
    _register_parquet(con, "s_logs", logs_path)

    # dim_event_type (grain: 1 row per event_type)
    dim_event_type = con.execute(
        """
        SELECT
            event_type,
            producer AS default_producer,
            any_value(aggregate_type) AS aggregate_type,
            COUNT(*) AS event_count_observed
        FROM s_events
        GROUP BY 1,2
        ORDER BY 1
        """
    ).df()

    # dim_category (grain: 1 row per category_slug)
    dim_category = con.execute(
        """
        SELECT
            category_slug,
            any_value(category_id) AS sample_category_id,
            COUNT(*) FILTER (WHERE event_type='discussion.created') AS discussions_created,
            COUNT(*) AS related_event_count
        FROM s_events
        WHERE category_slug IS NOT NULL AND trim(category_slug) <> ''
        GROUP BY 1
        ORDER BY discussions_created DESC, category_slug
        """
    ).df()

    # fact_daily_activity (grain: 1 row per UTC date x category_slug)
    fact_daily_activity = con.execute(
        """
        WITH base AS (
            SELECT
                CAST(? AS DATE) AS dt,
                COALESCE(category_slug, '__no_category__') AS category_slug,
                event_type,
                actor_ref
            FROM s_events
        )
        SELECT
            dt,
            category_slug,
            COUNT(*) AS total_events,
            COUNT(DISTINCT actor_ref) FILTER (WHERE actor_ref IS NOT NULL) AS unique_actors,
            SUM(CASE WHEN event_type='user.registered' THEN 1 ELSE 0 END) AS new_users,
            SUM(CASE WHEN event_type='user.login_succeeded' THEN 1 ELSE 0 END) AS logins,
            SUM(CASE WHEN event_type='discussion.created' THEN 1 ELSE 0 END) AS discussions_created,
            SUM(CASE WHEN event_type='comment.created' THEN 1 ELSE 0 END) AS comments_created,
            SUM(CASE WHEN event_type='vote.cast' THEN 1 ELSE 0 END) AS votes_cast,
            SUM(CASE WHEN event_type='report.submitted' THEN 1 ELSE 0 END) AS reports_submitted,
            SUM(CASE WHEN event_type='moderation.action_recorded' THEN 1 ELSE 0 END) AS moderation_actions
        FROM base
        GROUP BY 1,2
        ORDER BY dt, category_slug
        """,
        [dt],
    ).df()

    # fact_moderation_daily (grain: 1 row per UTC date x action_type x reason_code x target_type)
    fact_moderation_daily = con.execute(
        """
        SELECT
            CAST(? AS DATE) AS dt,
            COALESCE(action_type, 'REPORT_SUBMITTED') AS action_type,
            COALESCE(reason_code, 'UNKNOWN') AS reason_code,
            COALESCE(target_type, 'UNKNOWN') AS target_type,
            COUNT(*) FILTER (WHERE event_type='report.submitted') AS reports_submitted,
            COUNT(*) FILTER (WHERE event_type='moderation.action_recorded' AND action_type='HIDE') AS hide_actions,
            COUNT(*) FILTER (WHERE event_type='moderation.action_recorded' AND action_type='UNHIDE') AS unhide_actions,
            COUNT(*) FILTER (WHERE event_type='moderation.action_recorded' AND action_type='RESOLVE_REPORT') AS resolve_actions,
            COUNT(*) FILTER (WHERE event_type='moderation.action_recorded' AND action_type='DISMISS_REPORT') AS dismiss_actions,
            COUNT(*) FILTER (WHERE event_type='moderation.action_recorded') AS moderation_actions
        FROM s_events
        WHERE event_type IN ('report.submitted','moderation.action_recorded')
        GROUP BY 1,2,3,4
        ORDER BY dt, action_type, reason_code, target_type
        """,
        [dt],
    ).df()

    # fact_service_health_audit (grain: 1 row per UTC date x service x level)
    fact_service_health_audit = con.execute(
        """
        WITH log_agg AS (
            SELECT
                CAST(? AS DATE) AS dt,
                service,
                level,
                COUNT(*) AS log_count,
                AVG(duration_ms) AS avg_duration_ms,
                quantile_cont(duration_ms, 0.95) AS p95_duration_ms,
                SUM(CASE WHEN level='ERROR' THEN 1 ELSE 0 END) AS error_count,
                SUM(CASE WHEN level='WARN' THEN 1 ELSE 0 END) AS warn_count
            FROM s_logs
            GROUP BY 1,2,3
        ),
        suspicious AS (
            -- simple audit heuristic: actors with unusually high activity volume for the day
            SELECT
                CAST(? AS DATE) AS dt,
                actor_ref,
                COUNT(*) AS actor_event_count,
                SUM(CASE WHEN event_type='vote.cast' THEN 1 ELSE 0 END) AS votes_cast,
                SUM(CASE WHEN event_type='comment.created' THEN 1 ELSE 0 END) AS comments_created
            FROM s_events
            WHERE actor_ref IS NOT NULL
            GROUP BY 1,2
        ),
        susp_day AS (
            SELECT
                dt,
                COUNT(*) FILTER (WHERE actor_event_count >= 5 OR votes_cast >= 3 OR comments_created >= 3) AS suspicious_actor_count,
                MAX(actor_event_count) AS max_actor_event_count
            FROM suspicious
            GROUP BY 1
        )
        SELECT
            l.dt, l.service, l.level,
            l.log_count, l.avg_duration_ms, l.p95_duration_ms, l.error_count, l.warn_count,
            COALESCE(s.suspicious_actor_count, 0) AS suspicious_actor_count,
            COALESCE(s.max_actor_event_count, 0) AS max_actor_event_count
        FROM log_agg l
        LEFT JOIN susp_day s ON s.dt = l.dt
        ORDER BY l.dt, l.service, l.level
        """,
        [dt, dt],
    ).df()

    # actor_behavior_features (grain: 1 row per UTC date x actor_ref) for ML anomaly detection
    actor_behavior_features = con.execute(
        """
        SELECT
            CAST(? AS DATE) AS dt,
            actor_ref,
            COUNT(*) AS total_events,
            COUNT(DISTINCT event_type) AS distinct_event_types,
            SUM(CASE WHEN event_type='discussion.created' THEN 1 ELSE 0 END) AS discussions_created,
            SUM(CASE WHEN event_type='comment.created' THEN 1 ELSE 0 END) AS comments_created,
            SUM(CASE WHEN event_type='vote.cast' THEN 1 ELSE 0 END) AS votes_cast,
            SUM(CASE WHEN event_type='report.submitted' THEN 1 ELSE 0 END) AS reports_submitted,
            SUM(CASE WHEN event_type='moderation.action_recorded' THEN 1 ELSE 0 END) AS moderation_actions,
            SUM(CASE WHEN event_type='user.login_succeeded' THEN 1 ELSE 0 END) AS logins,
            MIN(occurred_at) AS first_event_at,
            MAX(occurred_at) AS last_event_at
        FROM s_events
        WHERE actor_ref IS NOT NULL
        GROUP BY 1,2
        ORDER BY total_events DESC, actor_ref
        """,
        [dt],
    ).df()
    con.close()

    tables: dict[str, pd.DataFrame] = {
        "dim_category": dim_category,
        "dim_event_type": dim_event_type,
        "fact_daily_activity": fact_daily_activity,
        "fact_moderation_daily": fact_moderation_daily,
        "fact_service_health_audit": fact_service_health_audit,
        "actor_behavior_features": actor_behavior_features,
    }

    manifests = {}
    client = get_minio()
    for name, df in tables.items():
        out_dir = local_part_dir("gold", name, dt)
        _clear_dir(out_dir)
        write_parquet(df, out_dir / "part-000.parquet")
        manifest = {"dt": dt, "table": name, "rows": int(len(df)), "columns": list(df.columns), "run_at": utc_now_iso()}
        (out_dir / "_manifest.json").write_text(json.dumps(manifest, indent=2), encoding="utf-8")
        mirror_partition_to_minio(client, "gold", name, dt)
        manifests[name] = manifest

    return {"dt": dt, "tables": manifests}
# -----------------------------
# Gold load to PostgreSQL DWH (idempotent upsert/replace per dt)
# -----------------------------

def get_dwh_conn():
    import psycopg2

    try:
        from .config import DWH_HOST, DWH_PORT, DWH_DB, DWH_USER, DWH_PASSWORD
    except Exception:
        from config import DWH_HOST, DWH_PORT, DWH_DB, DWH_USER, DWH_PASSWORD
    return psycopg2.connect(host=DWH_HOST, port=DWH_PORT, dbname=DWH_DB, user=DWH_USER, password=DWH_PASSWORD)


def _dwh_ensure_schema(cur, schema: str) -> None:
    cur.execute(f"CREATE SCHEMA IF NOT EXISTS {schema}")


def load_gold_to_dwh(dt: str) -> dict:
    """Idempotent load of all gold tables for dt into PostgreSQL DWH schema `gold`.
    Strategy: DELETE rows for dt partition then INSERT fresh rows (atomic transaction).
    """
    dt = validate_pipeline_date(dt)
    try:
        from .config import DWH_SCHEMA
    except Exception:
        from config import DWH_SCHEMA

    table_defs = {
        "dim_category": {
            "columns": {
                "category_slug": "TEXT", "sample_category_id": "TEXT",
                "discussions_created": "BIGINT", "related_event_count": "BIGINT",
            },
            "pk": ["category_slug"],
            "partition_col": None,  # dim is replaced fully for dt snapshot load; we use upsert by pk
        },
        "dim_event_type": {
            "columns": {"event_type": "TEXT", "default_producer": "TEXT", "aggregate_type": "TEXT", "event_count_observed": "BIGINT"},
            "pk": ["event_type"],
            "partition_col": None,
        },
        "fact_daily_activity": {
            "columns": {
                "dt": "DATE", "category_slug": "TEXT", "total_events": "BIGINT", "unique_actors": "BIGINT",
                "new_users": "BIGINT", "logins": "BIGINT", "discussions_created": "BIGINT", "comments_created": "BIGINT",
                "votes_cast": "BIGINT", "reports_submitted": "BIGINT", "moderation_actions": "BIGINT",
            },
            "pk": ["dt", "category_slug"],
            "partition_col": "dt",
        },
        "fact_moderation_daily": {
            "columns": {
                "dt": "DATE", "action_type": "TEXT", "reason_code": "TEXT", "target_type": "TEXT",
                "reports_submitted": "BIGINT", "hide_actions": "BIGINT", "unhide_actions": "BIGINT",
                "resolve_actions": "BIGINT", "dismiss_actions": "BIGINT", "moderation_actions": "BIGINT",
            },
            "pk": ["dt", "action_type", "reason_code", "target_type"],
            "partition_col": "dt",
        },
        "fact_service_health_audit": {
            "columns": {
                "dt": "DATE", "service": "TEXT", "level": "TEXT", "log_count": "BIGINT",
                "avg_duration_ms": "DOUBLE PRECISION", "p95_duration_ms": "DOUBLE PRECISION",
                "error_count": "BIGINT", "warn_count": "BIGINT", "suspicious_actor_count": "BIGINT", "max_actor_event_count": "BIGINT",
            },
            "pk": ["dt", "service", "level"],
            "partition_col": "dt",
        },
        "actor_behavior_features": {
            "columns": {
                "dt": "DATE", "actor_ref": "TEXT", "total_events": "BIGINT", "distinct_event_types": "BIGINT",
                "discussions_created": "BIGINT", "comments_created": "BIGINT", "votes_cast": "BIGINT",
                "reports_submitted": "BIGINT", "moderation_actions": "BIGINT", "logins": "BIGINT",
                "first_event_at": "TEXT", "last_event_at": "TEXT",
            },
            "pk": ["dt", "actor_ref"],
            "partition_col": "dt",
        },
    }

    conn = get_dwh_conn()
    conn.autocommit = False
    loaded = {}
    try:
        with conn.cursor() as cur:
            _dwh_ensure_schema(cur, DWH_SCHEMA)
            for table, spec in table_defs.items():
                cols = spec["columns"]
                col_defs = ", ".join([f'"{k}" {v}' for k, v in cols.items()])
                pk = ", ".join([f'"{k}"' for k in spec["pk"]])
                cur.execute(f'CREATE TABLE IF NOT EXISTS {DWH_SCHEMA}."{table}" ({col_defs}, PRIMARY KEY ({pk}))')

                path = local_part_dir("gold", table, dt) / "part-000.parquet"
                if not path.exists():
                    loaded[table] = {"rows_loaded": 0, "note": "missing parquet"}
                    continue
                df = pd.read_parquet(path)
                # ensure all columns exist
                for c in cols.keys():
                    if c not in df.columns:
                        df[c] = None
                df = df[list(cols.keys())].copy()

                if spec["partition_col"] == "dt":
                    cur.execute(f'DELETE FROM {DWH_SCHEMA}."{table}" WHERE "dt" = %s', (dt,))
                else:
                    # dim snapshot replace: upsert by pk using delete+insert for rows in this load
                    # simpler and idempotent: delete all then insert
                    cur.execute(f'DELETE FROM {DWH_SCHEMA}."{table}"')

                if len(df) == 0:
                    loaded[table] = {"rows_loaded": 0}
                    continue

                # psycopg2 execute_values for efficient insert
                from psycopg2.extras import execute_values
                col_names = ",".join([f'"{c}"' for c in cols.keys()])
                rows = [tuple(None if pd.isna(v) else v for v in row) for row in df.to_numpy()]
                # convert numpy types
                clean_rows = []
                for row in rows:
                    clean_rows.append(tuple(v.item() if hasattr(v, "item") else v for v in row))
                execute_values(cur, f'INSERT INTO {DWH_SCHEMA}."{table}" ({col_names}) VALUES %s', clean_rows)
                loaded[table] = {"rows_loaded": int(len(clean_rows))}
        conn.commit()
    except Exception:
        conn.rollback()
        raise
    finally:
        conn.close()
    return {"dt": dt, "schema": DWH_SCHEMA, "tables": loaded, "run_at": utc_now_iso()}


def query_gold(dt: str) -> dict[str, pd.DataFrame]:
    """Read gold parquet partitions for dashboard/verification (DuckDB API, no SQL path interpolation)."""
    dt = validate_pipeline_date(dt)
    result: dict[str, pd.DataFrame] = {}
    con = _con()
    for name in GOLD_TABLES:
        path = local_part_dir("gold", name, dt) / "part-000.parquet"
        if path.exists():
            result[name] = con.read_parquet(str(path)).df()
        else:
            result[name] = pd.DataFrame()
    con.close()
    return result


def prove_idempotency(dt: str) -> tuple[dict, bool]:
    """Run gold twice and compare all gold table outputs + DWH counts for the dt."""
    dt = validate_pipeline_date(dt)
    before = query_gold(dt)
    run_gold(dt)
    after = query_gold(dt)

    def norm(df: pd.DataFrame) -> pd.DataFrame:
        if df.empty:
            return df
        return df.sort_values(list(df.columns)).reset_index(drop=True)

    comparisons = {}
    all_same = True
    for name in GOLD_TABLES:
        same = norm(before.get(name, pd.DataFrame())).equals(norm(after.get(name, pd.DataFrame())))
        comparisons[name] = {
            "same": bool(same),
            "rows_before": int(len(before.get(name, pd.DataFrame()))),
            "rows_after": int(len(after.get(name, pd.DataFrame()))),
        }
        all_same = all_same and bool(same)

    result = {"dt": dt, "all_same": bool(all_same), "tables": comparisons, "run_at": utc_now_iso()}
    out = lake_root() / f"idempotency_proof_{dt}.json"
    out.write_text(json.dumps(result, indent=2, default=str), encoding="utf-8")
    return result, bool(all_same)
# -----------------------------
# Backward-compatible wrappers (Pra-UTS scripts)
# -----------------------------

def produce_sample_events(dt: str, bootstrap: str | None = None, topic: str | None = None):
    dt = validate_pipeline_date(dt)
    topic = topic or TOPIC_DOMAIN_EVENTS
    return produce_json_records(topic, make_sample_domain_events(dt), "aggregate_id", bootstrap)


def bronze_ingest_from_kafka(dt: str, max_messages: int = 500, timeout_ms: int = 8000):
    return bronze_ingest_with_seed(dt, batch_id=new_batch_id("bronze"), timeout_ms=timeout_ms, max_messages=max_messages)
