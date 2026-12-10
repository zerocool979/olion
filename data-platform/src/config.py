"""Shared config for OLION UTS Data Engineering platform."""
from __future__ import annotations
import os
from datetime import date


def env(name: str, default: str | None = None) -> str | None:
    v = os.getenv(name)
    return v if v not in (None, "") else default


KAFKA_BOOTSTRAP_SERVERS = env("KAFKA_BOOTSTRAP_SERVERS", "localhost:19092")
TOPIC_DOMAIN_EVENTS = env("KAFKA_TOPIC_DOMAIN", "olion.domain.events.v1")
TOPIC_SYSTEM_LOGS = env("KAFKA_TOPIC_LOGS", "olion.system.logs.v1")
TOPIC_CDC_AUDIT = env("KAFKA_TOPIC_CDC", "olion.cdc.audit.v1")
KAFKA_CONSUMER_GROUP = env("KAFKA_CONSUMER_GROUP", "olion-uts-bronze-loader")
KAFKA_AUTO_OFFSET_RESET = env("KAFKA_AUTO_OFFSET_RESET", "earliest")

MINIO_ENDPOINT = env("MINIO_ENDPOINT", "localhost:9000")
MINIO_ACCESS_KEY = env("MINIO_ACCESS_KEY", "minioadmin")
MINIO_SECRET_KEY = env("MINIO_SECRET_KEY", "minioadmin")
MINIO_SECURE = (env("MINIO_SECURE", "false") or "false").lower() == "true"
MINIO_BUCKET = env("MINIO_BUCKET", "lake")

PIPELINE_DATE = env("PIPELINE_DATE", date.today().isoformat())
LOCAL_DATA_DIR = env("LOCAL_DATA_DIR", "./data-platform/.lake")

DWH_HOST = env("DWH_HOST", "localhost")
DWH_PORT = int(env("DWH_PORT", "5433") or "5433")
DWH_DB = env("DWH_DB", "olion_dwh")
DWH_USER = env("DWH_USER", "olion_dwh")
DWH_PASSWORD = env("DWH_PASSWORD", "olion_dwh")
DWH_SCHEMA = env("DWH_SCHEMA", "gold")

VALID_EVENT_TYPES = {
    "user.registered",
    "user.login_succeeded",
    "pseudonym.changed",
    "discussion.created",
    "discussion.updated",
    "discussion.deleted",
    "comment.created",
    "comment.updated",
    "comment.deleted",
    "vote.cast",
    "report.submitted",
    "moderation.action_recorded",
}
VALID_PRODUCERS = {"auth-service", "discussion-service", "moderation-service"}
VALID_LOG_LEVELS = {"DEBUG", "INFO", "WARN", "ERROR"}
VALID_LOG_SERVICES = {
    "gateway",
    "auth-service",
    "discussion-service",
    "moderation-service",
    "outbox-publisher",
    "analytics-processor",
    "analytics-api",
}
VALID_REPORT_REASONS = {"SPAM", "HARASSMENT", "HATE", "MISINFORMATION", "ADULT", "OTHER"}
VALID_ACTION_TYPES = {"HIDE", "UNHIDE", "RESOLVE_REPORT", "DISMISS_REPORT"}
