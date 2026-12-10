"""OLION UTS Data Engineering DAG.

Flow:
  ingest_to_bronze >> transform_bronze_to_silver >> run_data_quality_checks >> build_gold_tables >> load_gold_to_dwh >> run_ml_anomaly_scoring

Idempotent per partition dt (YYYY-MM-DD): each task overwrites only that dt partition.
"""
from __future__ import annotations
from datetime import datetime, timedelta
import os
import sys

CANDIDATES = [
    "/opt/airflow/src",
    os.path.abspath(os.path.join(os.path.dirname(__file__), "..", "src")),
    os.path.abspath(os.path.join(os.path.dirname(__file__), "..", "..", "data-platform", "src")),
]
for p in CANDIDATES:
    if p not in sys.path:
        sys.path.insert(0, p)

from airflow import DAG
from airflow.operators.python import PythonOperator

DEFAULT_DT = os.getenv("PIPELINE_DATE", "2026-12-05")


def _dt(**context):
    dag_run = context.get("dag_run")
    conf = (dag_run.conf or {}) if dag_run else {}
    return conf.get("dt") or os.getenv("PIPELINE_DATE", DEFAULT_DT)


def ingest_to_bronze(**context):
    from lakehouse import bronze_ingest_with_seed
    dt = _dt(**context)
    res = bronze_ingest_with_seed(dt)
    print("BRONZE_RESULT=", res)
    return res


def transform_bronze_to_silver(**context):
    from lakehouse import run_silver, local_part_dir, get_minio, mirror_partition_to_minio
    import pandas as pd
    dt = _dt(**context)
    res = run_silver(dt)
    # Optional sabotage mode for demo: inject bad row AFTER silver so DQ fails and Gold is blocked.
    # Use conf {'dt':'2026-12-06','sabotage':true} to isolate from main dt.
    dag_run = context.get('dag_run')
    conf = (dag_run.conf or {}) if dag_run else {}
    if conf.get('sabotage'):
        pth = local_part_dir('silver','events', dt) / 'events.parquet'
        df = pd.read_parquet(pth)
        bad = df.head(1).copy()
        bad['event_id'] = None
        bad['event_type'] = 'discussion.UNKNOWN_BAD'
        bad['producer'] = 'unknown-service'
        bad['vote_value'] = 999
        bad['content_length'] = -5
        bad['occurred_at'] = None
        bad['dt'] = dt
        sabotaged = pd.concat([df, bad], ignore_index=True)
        sabotaged.to_parquet(pth, index=False)
        client = get_minio(); mirror_partition_to_minio(client,'silver','events',dt)
        res['sabotage_injected'] = True
        print('SABOTAGE_INJECTED_FOR_DEMO dt=' + dt)
    print("SILVER_RESULT=", res)
    return res


def run_data_quality_checks(**context):
    from lakehouse import data_quality_check
    dt = _dt(**context)
    res = data_quality_check(dt)
    print("DQ_RESULT=", res)
    return res


def build_gold_tables(**context):
    from lakehouse import run_gold
    dt = _dt(**context)
    res = run_gold(dt)
    print("GOLD_RESULT=", res)
    return res


def load_gold_to_dwh(**context):
    from lakehouse import load_gold_to_dwh
    dt = _dt(**context)
    res = load_gold_to_dwh(dt)
    print("DWH_LOAD_RESULT=", res)
    return res


def run_ml_anomaly_scoring(**context):
    # lightweight scoring step: train+score IsolationForest on actor_behavior_features for dt
    # kept inside DAG to satisfy "pipeline ML scoring" requirement; dashboard/ML UI uses same module.
    import json
    from pathlib import Path
    from lakehouse import local_part_dir, validate_pipeline_date
    import pandas as pd
    from sklearn.ensemble import IsolationForest

    dt = validate_pipeline_date(_dt(**context))
    feat_path = local_part_dir("gold", "actor_behavior_features", dt) / "part-000.parquet"
    if not feat_path.exists():
        print("ML_SKIP: no actor_behavior_features for", dt)
        return {"dt": dt, "scored": 0, "note": "no features"}
    df = pd.read_parquet(feat_path)
    if df.empty:
        return {"dt": dt, "scored": 0, "note": "empty features"}
    feature_cols = ["total_events", "distinct_event_types", "discussions_created", "comments_created", "votes_cast", "reports_submitted", "moderation_actions", "logins"]
    for c in feature_cols:
        if c not in df.columns:
            df[c] = 0
    X = df[feature_cols].fillna(0).astype(float)
    model = IsolationForest(n_estimators=100, contamination=min(0.25, max(0.1, 2 / max(len(df), 2))), random_state=42)
    model.fit(X)
    df["anomaly_score"] = (-model.score_samples(X)).round(6)
    df["is_anomaly"] = (model.predict(X) == -1).astype(int)
    out_dir = local_part_dir("gold", "ml_actor_anomaly_scores", dt)
    out_dir.mkdir(parents=True, exist_ok=True)
    out_path = out_dir / "part-000.parquet"
    df.to_parquet(out_path, index=False)
    manifest = {"dt": dt, "rows": int(len(df)), "anomalies": int(df["is_anomaly"].sum()), "feature_cols": feature_cols}
    (out_dir / "_manifest.json").write_text(json.dumps(manifest, indent=2), encoding="utf-8")
    print("ML_SCORE_RESULT=", manifest)
    return manifest


default_args = {
    "owner": "olion-data-engineering",
    "depends_on_past": False,
    "retries": 1,
    "retry_delay": timedelta(minutes=1),
}

with DAG(
    dag_id="olion_uts_medallion_dag",
    description="OLION UTS DE: multi-source Kafka -> Bronze/Silver/Gold/DWH/ML (idempotent per dt)",
    default_args=default_args,
    start_date=datetime(2026, 12, 1),
    schedule_interval="@daily",
    catchup=False,
    max_active_runs=1,
    tags=["olion", "uts", "medallion", "kafka", "minio", "dq", "ml"],
) as dag:
    t_ingest = PythonOperator(task_id="ingest_to_bronze", python_callable=ingest_to_bronze)
    t_silver = PythonOperator(task_id="transform_bronze_to_silver", python_callable=transform_bronze_to_silver)
    t_dq = PythonOperator(task_id="run_data_quality_checks", python_callable=run_data_quality_checks)
    t_gold = PythonOperator(task_id="build_gold_tables", python_callable=build_gold_tables)
    t_dwh = PythonOperator(task_id="load_gold_to_dwh", python_callable=load_gold_to_dwh)
    t_ml = PythonOperator(task_id="run_ml_anomaly_scoring", python_callable=run_ml_anomaly_scoring)

    t_ingest >> t_silver >> t_dq >> t_gold >> t_dwh >> t_ml
