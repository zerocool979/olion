import os
from datetime import date

def env(name, default=None):
    v = os.getenv(name)
    return v if v not in (None, "") else default

KAFKA_BOOTSTRAP_SERVERS = env("KAFKA_BOOTSTRAP_SERVERS", "localhost:19092")
KAFKA_TOPIC = env("KAFKA_TOPIC", "olion.domain.events.v1")
KAFKA_CONSUMER_GROUP = env("KAFKA_CONSUMER_GROUP", "olion-lakehouse-bronze")
KAFKA_AUTO_OFFSET_RESET = env("KAFKA_AUTO_OFFSET_RESET", "earliest")

MINIO_ENDPOINT = env("MINIO_ENDPOINT", "localhost:9000")
MINIO_ACCESS_KEY = env("MINIO_ACCESS_KEY", "minioadmin")
MINIO_SECRET_KEY = env("MINIO_SECRET_KEY", "minioadmin")
MINIO_SECURE = env("MINIO_SECURE", "false").lower() == "true"
MINIO_BUCKET = env("MINIO_BUCKET", "lake")

PIPELINE_DATE = env("PIPELINE_DATE", date.today().isoformat())
LOCAL_DATA_DIR = env("LOCAL_DATA_DIR", "./data-platform/.lake")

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
