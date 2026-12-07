import io
import json
import os
import uuid
from datetime import date, datetime, timezone
from pathlib import Path

import duckdb
import pandas as pd
import pyarrow as pa
import pyarrow.parquet as pq
from minio import Minio

try:
    from .path_safety import validate_pipeline_date
except ImportError:
    from path_safety import validate_pipeline_date

try:
    from .config import (
        KAFKA_TOPIC,
        LOCAL_DATA_DIR,
        MINIO_ACCESS_KEY,
        MINIO_BUCKET,
        MINIO_ENDPOINT,
        MINIO_SECRET_KEY,
        MINIO_SECURE,
        VALID_EVENT_TYPES,
    )
except Exception:
    from config import (
        KAFKA_TOPIC,
        LOCAL_DATA_DIR,
        MINIO_ACCESS_KEY,
        MINIO_BUCKET,
        MINIO_ENDPOINT,
        MINIO_SECRET_KEY,
        MINIO_SECURE,
        VALID_EVENT_TYPES,
    )


def utc_now_iso():
    return datetime.now(timezone.utc).strftime("%Y-%m-%dT%H:%M:%S.%f")[:-3] + "Z"


def ensure_bucket(client: Minio, bucket: str = MINIO_BUCKET):
    if not client.bucket_exists(bucket):
        client.make_bucket(bucket)


def get_minio():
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


def upload_file(client: Minio, local_path: Path, object_name: str, bucket: str = MINIO_BUCKET):
    client.fput_object(bucket, object_name, str(local_path))


def upload_bytes(client: Minio, data: bytes, object_name: str, content_type: str, bucket: str = MINIO_BUCKET):
    client.put_object(bucket, object_name, io.BytesIO(data), length=len(data), content_type=content_type)


def write_jsonl(records, local_path: Path):
    local_path.parent.mkdir(parents=True, exist_ok=True)
    with local_path.open("w", encoding="utf-8") as f:
        for r in records:
            f.write(json.dumps(r, ensure_ascii=False) + "\n")


def read_jsonl(local_path: Path):
    rows = []
    with local_path.open("r", encoding="utf-8") as f:
        for line in f:
            line = line.strip()
            if line:
                rows.append(json.loads(line))
    return rows


def write_parquet(df: pd.DataFrame, local_path: Path):
    local_path.parent.mkdir(parents=True, exist_ok=True)
    table = pa.Table.from_pandas(df, preserve_index=False)
    pq.write_table(table, local_path, compression="snappy")


def mirror_partition_to_minio(client: Minio, layer: str, table: str, dt: str):
    d = local_part_dir(layer, table, dt)
    prefix = part_path(layer, table, dt)
    for p in d.glob("*"):
        if p.is_file():
            upload_file(client, p, f"{prefix}/{p.name}")


def list_objects(client: Minio, prefix: str, bucket: str = MINIO_BUCKET):
    return list(client.list_objects(bucket, prefix=prefix, recursive=True))


def bronze_ingest_from_kafka(dt: str, max_messages: int = 500, timeout_ms: int = 8000):
    """Consume OLION domain events from Kafka and land them as raw JSONL in bronze."""
    dt = validate_pipeline_date(dt)
    from kafka import KafkaConsumer
    try:
        from .config import KAFKA_BOOTSTRAP_SERVERS, KAFKA_CONSUMER_GROUP, KAFKA_AUTO_OFFSET_RESET
    except Exception:
        from config import KAFKA_BOOTSTRAP_SERVERS, KAFKA_CONSUMER_GROUP, KAFKA_AUTO_OFFSET_RESET

    consumer = KafkaConsumer(
        KAFKA_TOPIC,
        bootstrap_servers=KAFKA_BOOTSTRAP_SERVERS.split(","),
        group_id=KAFKA_CONSUMER_GROUP,
        auto_offset_reset=KAFKA_AUTO_OFFSET_RESET,
        enable_auto_commit=True,
        value_deserializer=lambda v: v.decode("utf-8", errors="replace"),
        key_deserializer=lambda v: v.decode("utf-8", errors="replace") if v else None,
        consumer_timeout_ms=timeout_ms,
    )
    records = []
    raw_rows = []
    try:
        for i, msg in enumerate(consumer):
            ingested_at = utc_now_iso()
            raw_rows.append({
                "_kafka_topic": msg.topic,
                "_kafka_partition": msg.partition,
                "_kafka_offset": msg.offset,
                "_kafka_key": msg.key,
                "_ingested_at": ingested_at,
                "_source": "kafka:olion.domain.events.v1",
                "_raw_value": msg.value,
            })
            try:
                payload = json.loads(msg.value)
            except Exception:
                payload = {"_parse_error": True, "_raw": msg.value}
            if isinstance(payload, dict):
                payload["_ingested_at"] = ingested_at
                payload["_source"] = "kafka:olion.domain.events.v1"
                payload.setdefault("_kafka_partition", msg.partition)
                payload.setdefault("_kafka_offset", msg.offset)
            records.append(payload)
            if len(records) >= max_messages:
                break
    finally:
        consumer.close()

    def event_dt(r):
        v = r.get("occurred_at")
        if isinstance(v, str) and len(v) >= 10:
            return v[:10]
        return dt
    filtered = [r for r in records if event_dt(r) == dt]
    if not filtered and records:
        filtered = records

    out_dir = local_part_dir("bronze", "events", dt)
    jsonl_path = out_dir / "events.jsonl"
    # If nothing was consumed (e.g. group already committed), do not overwrite existing bronze partition.
    if len(raw_rows) == 0:
        if jsonl_path.exists():
            existing = read_jsonl(jsonl_path)
            client = get_minio()
            mirror_partition_to_minio(client, "bronze", "events", dt)
            return {"count": len(existing), "raw_count": 0, "jsonl": str(jsonl_path), "note": "no new kafka messages; kept existing bronze partition"}
        # no existing data and nothing consumed
        write_jsonl([], jsonl_path)
        client = get_minio()
        mirror_partition_to_minio(client, "bronze", "events", dt)
        return {"count": 0, "raw_count": 0, "jsonl": str(jsonl_path), "note": "no kafka messages consumed and no existing bronze partition"}

    write_jsonl(filtered, jsonl_path)
    write_jsonl(raw_rows, out_dir / "kafka_capture.jsonl")
    if filtered:
        df = pd.json_normalize(filtered, sep="__")
        for c in ["_ingested_at", "_source"]:
            if c not in df.columns:
                df[c] = None
        write_parquet(df, out_dir / "events.parquet")

    client = get_minio()
    mirror_partition_to_minio(client, "bronze", "events", dt)
    return {"count": len(filtered), "raw_count": len(raw_rows), "jsonl": str(jsonl_path)}


def make_sample_events(dt: str):
    """Create realistic OLION domain events for the given dt (simulator for local test)."""
    dt = validate_pipeline_date(dt)
    base = datetime.fromisoformat(dt + "T08:00:00+00:00")
    def ts(minute, sec=0):
        return (base.replace(minute=minute, second=sec)).strftime("%Y-%m-%dT%H:%M:%S.000Z")
    def uid():
        return str(uuid.uuid4())
    def actor(n):
        tail = f"{n:026d}"[-26:]
        return "act_" + "".join("abcdefghijklmnopqrstuv234567"[int(c) % 32] for c in tail)
    a1, a2, a3 = actor(1), actor(2), actor(3)
    p1, p2, p3 = uid(), uid(), uid()
    disc1, disc2 = uid(), uid()
    com1, com2 = uid(), uid()
    report1 = uid()
    action1 = uid()
    vote1 = str(uuid.uuid5(uuid.NAMESPACE_URL, f"olion-vote:{a1}:DISCUSSION:{disc1}"))

    events = [
        {"event_id": str(uuid.uuid4()), "event_type":"user.registered","schema_version":1,"occurred_at":ts(0,1),"producer":"auth-service","aggregate_type":"user","aggregate_id":a1,"actor_ref":a1,"trace_id":"a"*32,"payload":{"registration_method":"PASSWORD","role":"USER","pseudonym_id":p1}},
        {"event_id": str(uuid.uuid4()), "event_type":"user.login_succeeded","schema_version":1,"occurred_at":ts(1,5),"producer":"auth-service","aggregate_type":"user","aggregate_id":a1,"actor_ref":a1,"trace_id":"b"*32,"payload":{"auth_method":"PASSWORD"}},
        {"event_id": str(uuid.uuid4()), "event_type":"pseudonym.changed","schema_version":1,"occurred_at":ts(2,0),"producer":"auth-service","aggregate_type":"pseudonym","aggregate_id":p2,"actor_ref":a2,"trace_id":"c"*32,"payload":{"pseudonym_id":p2,"previous_pseudonym_id":p3,"reason":"USER_REQUEST"}},
        {"event_id": str(uuid.uuid4()), "event_type":"discussion.created","schema_version":1,"occurred_at":ts(5,0),"producer":"discussion-service","aggregate_type":"discussion","aggregate_id":disc1,"actor_ref":a1,"trace_id":"d"*32,"payload":{"discussion_id":disc1,"pseudonym_id":p1,"category_id":uid(),"category_slug":"data-engineering","mode":"INFORMATIF","discipline":"AKADEMIK","title_length":42,"content_length":350}},
        {"event_id": str(uuid.uuid4()), "event_type":"comment.created","schema_version":1,"occurred_at":ts(7,0),"producer":"discussion-service","aggregate_type":"comment","aggregate_id":com1,"actor_ref":a2,"trace_id":"e"*32,"payload":{"comment_id":com1,"discussion_id":disc1,"parent_comment_id":None,"depth":1,"content_length":120,"pseudonym_id":p2}},
        {"event_id": str(uuid.uuid4()), "event_type":"vote.cast","schema_version":1,"occurred_at":ts(8,0),"producer":"discussion-service","aggregate_type":"vote","aggregate_id":vote1,"actor_ref":a1,"trace_id":"f"*32,"payload":{"vote_id":vote1,"target_type":"DISCUSSION","target_id":disc1,"value":1,"previous_value":0}},
        {"event_id": str(uuid.uuid4()), "event_type":"comment.created","schema_version":1,"occurred_at":ts(9,0),"producer":"discussion-service","aggregate_type":"comment","aggregate_id":com2,"actor_ref":a3,"trace_id":"1"*32,"payload":{"comment_id":com2,"discussion_id":disc1,"parent_comment_id":com1,"depth":2,"content_length":80,"pseudonym_id":p3}},
        {"event_id": str(uuid.uuid4()), "event_type":"discussion.updated","schema_version":1,"occurred_at":ts(10,0),"producer":"discussion-service","aggregate_type":"discussion","aggregate_id":disc1,"actor_ref":a1,"trace_id":"2"*32,"payload":{"discussion_id":disc1,"changed_fields":["title","content"]}},
        {"event_id": str(uuid.uuid4()), "event_type":"report.submitted","schema_version":1,"occurred_at":ts(12,0),"producer":"moderation-service","aggregate_type":"report","aggregate_id":report1,"actor_ref":a2,"trace_id":"3"*32,"payload":{"report_id":report1,"target_type":"COMMENT","target_id":com2,"reason_code":"SPAM","has_detail":True}},
        {"event_id": str(uuid.uuid4()), "event_type":"moderation.action_recorded","schema_version":1,"occurred_at":ts(13,0),"producer":"moderation-service","aggregate_type":"moderation_action","aggregate_id":action1,"actor_ref":a3,"trace_id":"4"*32,"payload":{"action_id":action1,"action_type":"HIDE","target_type":"COMMENT","target_id":com2,"report_id":report1,"reason_code":"SPAM"}},
        {"event_id": str(uuid.uuid4()), "event_type":"discussion.created","schema_version":1,"occurred_at":ts(20,0),"producer":"discussion-service","aggregate_type":"discussion","aggregate_id":disc2,"actor_ref":a2,"trace_id":"5"*32,"payload":{"discussion_id":disc2,"pseudonym_id":p2,"category_id":uid(),"category_slug":"arsitektur-data","mode":"EKSPLORATIF","discipline":"AKADEMIK","title_length":30,"content_length":200}},
        {"event_id": str(uuid.uuid4()), "event_type":"comment.deleted","schema_version":1,"occurred_at":ts(25,0),"producer":"discussion-service","aggregate_type":"comment","aggregate_id":com2,"actor_ref":a3,"trace_id":"6"*32,"payload":{"comment_id":com2,"discussion_id":disc1,"deleted_by":"ADMIN"}},
    ]
    dup = dict(events[0])
    events.append(dup)
    bad = {"event_id": str(uuid.uuid4()), "event_type":"discussion.unknown","schema_version":1,"occurred_at":"NOT_A_TIME","producer":"discussion-service","aggregate_type":"discussion","aggregate_id":uid(),"actor_ref":a1,"trace_id":"7"*32,"payload":{"discussion_id":uid()}}
    events.append(bad)
    bad2 = {"event_id": None, "event_type":"vote.cast","schema_version":1,"occurred_at":ts(30,0),"producer":"discussion-service","aggregate_type":"vote","aggregate_id":uid(),"actor_ref":a1,"trace_id":"8"*32,"payload":{"vote_id":uid(),"target_type":"DISCUSSION","target_id":disc2,"value":-1,"previous_value":0}}
    events.append(bad2)
    return events


def produce_sample_events(dt: str, bootstrap: str = None, topic: str = None):
    dt = validate_pipeline_date(dt)
    from kafka import KafkaProducer
    try:
        from .config import KAFKA_BOOTSTRAP_SERVERS, KAFKA_TOPIC
    except Exception:
        from config import KAFKA_BOOTSTRAP_SERVERS, KAFKA_TOPIC
    bootstrap = bootstrap or KAFKA_BOOTSTRAP_SERVERS
    topic = topic or KAFKA_TOPIC
    producer = KafkaProducer(
        bootstrap_servers=bootstrap.split(","),
        key_serializer=lambda v: v.encode("utf-8") if v else None,
        value_serializer=lambda v: json.dumps(v).encode("utf-8"),
        acks="all",
        linger_ms=10,
    )
    events = make_sample_events(dt)
    for e in events:
        key = e.get("aggregate_id") or "unknown"
        producer.send(topic, key=key, value=e)
    producer.flush()
    producer.close()
    return {"produced": len(events), "topic": topic, "bootstrap": bootstrap}


def bronze_from_simulator(dt: str):
    """Fallback: write simulator events directly as bronze (same schema/metadata)."""
    dt = validate_pipeline_date(dt)
    events = make_sample_events(dt)
    ingested_at = utc_now_iso()
    rows = []
    for e in events:
        r = dict(e)
        r["_ingested_at"] = ingested_at
        r["_source"] = "simulator:olion.domain.events.v1"
        rows.append(r)
    out_dir = local_part_dir("bronze", "events", dt)
    write_jsonl(rows, out_dir / "events.jsonl")
    df = pd.json_normalize(rows, sep="__")
    write_parquet(df, out_dir / "events.parquet")
    client = get_minio()
    mirror_partition_to_minio(client, "bronze", "events", dt)
    return {"count": len(rows), "source": "simulator"}


def run_silver(dt: str):
    """Read bronze for dt, clean/dedup/validate, write silver parquet partition (idempotent overwrite)."""
    dt = validate_pipeline_date(dt)
    bronze_file = local_part_dir("bronze", "events", dt) / "events.jsonl"
    if not bronze_file.exists():
        raise FileNotFoundError(f"bronze missing: {bronze_file}")
    rows = read_jsonl(bronze_file)
    df = pd.DataFrame(rows)
    total_in = len(df)
    if "event_id" not in df.columns:
        df["event_id"] = None
    if "event_type" not in df.columns:
        df["event_type"] = None
    if "occurred_at" not in df.columns:
        df["occurred_at"] = None

    df["event_id"] = df["event_id"].astype("string")
    df["event_type"] = df["event_type"].astype("string")
    df["occurred_at_raw"] = df["occurred_at"].astype("string")
    df["occurred_at_ts"] = pd.to_datetime(df["occurred_at_raw"], errors="coerce", utc=True)

    valid_type = df["event_type"].isin(list(VALID_EVENT_TYPES))
    valid_id = df["event_id"].notna() & (df["event_id"].str.len() > 0) & (df["event_id"].str.lower() != "none") & (df["event_id"].str.lower() != "<na>")
    valid_ts = df["occurred_at_ts"].notna()
    clean = df[valid_type & valid_id & valid_ts].copy()

    sort_col = "_ingested_at" if "_ingested_at" in clean.columns else "occurred_at_raw"
    clean = clean.sort_values(["event_id", sort_col], kind="stable")
    clean = clean.drop_duplicates(subset=["event_id"], keep="first")

    clean["dt"] = dt
    clean["occurred_at"] = clean["occurred_at_ts"].dt.strftime("%Y-%m-%dT%H:%M:%S.%f").str[:-3] + "Z"
    if "payload" in clean.columns:
        clean["payload_json"] = clean["payload"].apply(lambda x: json.dumps(x, ensure_ascii=False) if isinstance(x, (dict, list)) else (str(x) if pd.notna(x) else None))
    else:
        clean["payload_json"] = None

    keep_cols = [c for c in ["event_id","event_type","schema_version","occurred_at","producer","aggregate_type","aggregate_id","actor_ref","trace_id","payload_json","_ingested_at","_source","dt"] if c in clean.columns]
    out = clean[keep_cols].copy()

    out_dir = local_part_dir("silver", "events", dt)
    for p in out_dir.glob("*"):
        if p.is_file():
            p.unlink()
    write_parquet(out, out_dir / "events.parquet")
    manifest = {
        "dt": dt,
        "input_rows": int(total_in),
        "output_rows": int(len(out)),
        "dropped_rows": int(total_in - len(out)),
        "run_at": utc_now_iso(),
    }
    (out_dir / "_manifest.json").write_text(json.dumps(manifest, indent=2), encoding="utf-8")

    client = get_minio()
    mirror_partition_to_minio(client, "silver", "events", dt)
    return manifest


def run_gold(dt: str):
    """Build gold aggregates from silver (idempotent overwrite per dt)."""
    dt = validate_pipeline_date(dt)
    silver_file = local_part_dir("silver", "events", dt) / "events.parquet"
    if not silver_file.exists():
        raise FileNotFoundError(f"silver missing: {silver_file}")
    con = duckdb.connect()
    con.execute("PRAGMA threads=2")
    con.read_parquet(str(silver_file)).create_view("silver_events")

    cols = [r[1] for r in con.execute("PRAGMA table_info('silver_events')").fetchall()]
    actor_expr = "COUNT(DISTINCT actor_ref)" if "actor_ref" in cols else "0"
    daily = con.execute(f"""
        SELECT
            ?::DATE AS dt,
            COUNT(*) AS total_events,
            COUNT(DISTINCT event_id) AS unique_events,
            {actor_expr} AS unique_actors,
            SUM(CASE WHEN event_type = 'discussion.created' THEN 1 ELSE 0 END) AS discussions_created,
            SUM(CASE WHEN event_type = 'comment.created' THEN 1 ELSE 0 END) AS comments_created,
            SUM(CASE WHEN event_type = 'vote.cast' THEN 1 ELSE 0 END) AS votes_cast,
            SUM(CASE WHEN event_type = 'report.submitted' THEN 1 ELSE 0 END) AS reports_submitted,
            SUM(CASE WHEN event_type = 'moderation.action_recorded' THEN 1 ELSE 0 END) AS moderation_actions,
            SUM(CASE WHEN event_type = 'user.login_succeeded' THEN 1 ELSE 0 END) AS login_succeeded
        FROM silver_events
    """, [dt]).df()

    moderation = con.execute("""
        SELECT
            ?::DATE AS dt,
            event_type,
            COUNT(*) AS event_count
        FROM silver_events
        WHERE event_type IN ('report.submitted','moderation.action_recorded','comment.deleted','discussion.deleted')
        GROUP BY 1,2
        ORDER BY 2
    """, [dt]).df()

    daily_dir = local_part_dir("gold", "daily_activity_summary", dt)
    mod_dir = local_part_dir("gold", "moderation_summary", dt)
    for d in [daily_dir, mod_dir]:
        for p in d.glob("*"):
            if p.is_file():
                p.unlink()
    write_parquet(daily, daily_dir / "part-000.parquet")
    write_parquet(moderation, mod_dir / "part-000.parquet")

    manifest = {
        "dt": dt,
        "daily_rows": int(len(daily)),
        "moderation_rows": int(len(moderation)),
        "total_events": int(daily["total_events"].iloc[0]) if len(daily) else 0,
        "run_at": utc_now_iso(),
    }
    (daily_dir / "_manifest.json").write_text(json.dumps(manifest, indent=2), encoding="utf-8")

    client = get_minio()
    mirror_partition_to_minio(client, "gold", "daily_activity_summary", dt)
    mirror_partition_to_minio(client, "gold", "moderation_summary", dt)
    con.close()
    return manifest


def data_quality_check(dt: str):
    """Run DQ checks on silver. Raises on failure. Returns results dict."""
    dt = validate_pipeline_date(dt)
    silver_file = local_part_dir("silver", "events", dt) / "events.parquet"
    if not silver_file.exists():
        raise FileNotFoundError(f"silver missing: {silver_file}")
    con = duckdb.connect()
    con.read_parquet(str(silver_file)).create_view("s")
    total = con.execute("SELECT COUNT(*) FROM s").fetchone()[0]
    null_ids = con.execute("SELECT COUNT(*) FROM s WHERE event_id IS NULL OR trim(CAST(event_id AS VARCHAR)) = ''").fetchone()[0]
    dup_ids = con.execute("SELECT COUNT(*) FROM (SELECT event_id, COUNT(*) c FROM s GROUP BY 1 HAVING COUNT(*)>1)").fetchone()[0]
    invalid_type = con.execute(f"SELECT COUNT(*) FROM s WHERE event_type NOT IN ({','.join(['?']*len(VALID_EVENT_TYPES))})", list(VALID_EVENT_TYPES)).fetchone()[0]
    invalid_ts = con.execute("SELECT COUNT(*) FROM s WHERE occurred_at IS NULL OR TRY_CAST(occurred_at AS TIMESTAMPTZ) IS NULL").fetchone()[0]
    bad_examples = con.execute("SELECT event_id, event_type, occurred_at FROM s WHERE event_type IS NULL OR TRY_CAST(occurred_at AS TIMESTAMPTZ) IS NULL LIMIT 5").fetchall()
    con.close()
    results = {
        "dt": dt,
        "total_rows": int(total),
        "null_event_id": int(null_ids),
        "duplicate_event_id": int(dup_ids),
        "invalid_event_type": int(invalid_type),
        "invalid_occurred_at": int(invalid_ts),
        "checks": {
            "no_null_or_duplicate_event_id": (int(null_ids) == 0 and int(dup_ids) == 0),
            "all_event_type_valid_and_occurred_at_valid": (int(invalid_type) == 0 and int(invalid_ts) == 0),
        },
        "bad_examples": [list(x) for x in bad_examples],
    }
    out = local_part_dir("silver", "events", dt) / "_dq_result.json"
    out.write_text(json.dumps(results, indent=2, default=str), encoding="utf-8")
    client = get_minio()
    mirror_partition_to_minio(client, "silver", "events", dt)
    if not (results["checks"]["no_null_or_duplicate_event_id"] and results["checks"]["all_event_type_valid_and_occurred_at_valid"]):
        raise AssertionError(f"DATA_QUALITY_FAILED: {json.dumps(results, default=str)}")
    return results


def query_gold(dt: str):
    dt = validate_pipeline_date(dt)
    gold_file = local_part_dir("gold", "daily_activity_summary", dt) / "part-000.parquet"
    mod_file = local_part_dir("gold", "moderation_summary", dt) / "part-000.parquet"
    con = duckdb.connect()
    daily = con.read_parquet(str(gold_file)).df()
    moderation_relation = con.read_parquet(str(mod_file))
    moderation_relation.create_view("moderation_summary")
    moderation = con.execute("SELECT * FROM moderation_summary ORDER BY event_type").df()
    con.close()
    return daily, moderation


def prove_idempotency(dt: str):
    """Compare gold outputs after existing run vs a re-run. Assumes run_gold already ran once."""
    dt = validate_pipeline_date(dt)
    daily1, mod1 = query_gold(dt)
    run_gold(dt)  # second run
    daily2, mod2 = query_gold(dt)

    def norm(df):
        return df.sort_values(list(df.columns)).reset_index(drop=True)

    same_daily = norm(daily1).equals(norm(daily2))
    same_mod = norm(mod1).equals(norm(mod2))
    result = {
        "dt": dt,
        "same_daily_activity_summary": bool(same_daily),
        "same_moderation_summary": bool(same_mod),
        "daily_run1": daily1.to_dict(orient="records"),
        "daily_run2": daily2.to_dict(orient="records"),
        "moderation_run1": mod1.to_dict(orient="records"),
        "moderation_run2": mod2.to_dict(orient="records"),
    }
    out = lake_root() / f"idempotency_proof_{dt}.json"
    out.write_text(json.dumps(result, indent=2, default=str), encoding="utf-8")
    return result, (same_daily and same_mod)
