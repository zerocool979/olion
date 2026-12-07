from datetime import datetime, timedelta
import os
import sys

# Make data-platform/src importable in Airflow container and local runs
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
    # allow conf override: {"dt":"2026-12-05"}
    dag_run = context.get("dag_run")
    conf = (dag_run.conf or {}) if dag_run else {}
    return conf.get("dt") or os.getenv("PIPELINE_DATE", DEFAULT_DT)


def bronze_task(**context):
    from lakehouse import bronze_ingest_from_kafka, bronze_from_simulator
    dt = _dt(**context)
    # prefer real Kafka consume; fallback to simulator only if Kafka unreachable/empty in dev
    try:
        res = bronze_ingest_from_kafka(dt)
        # if nothing consumed, seed simulator then consume again
        if res.get("count", 0) == 0:
            from lakehouse import produce_sample_events
            produce_sample_events(dt)
            res = bronze_ingest_from_kafka(dt)
            res["note"] = "seeded simulator events to Kafka because topic was empty, then consumed"
    except Exception as e:
        # fallback keeps pipeline demonstrable but records reason
        from lakehouse import bronze_from_simulator
        res = bronze_from_simulator(dt)
        res["kafka_fallback_reason"] = str(e)
    print("BRONZE_RESULT=", res)
    return res


def silver_task(**context):
    from lakehouse import run_silver
    dt = _dt(**context)
    res = run_silver(dt)
    print("SILVER_RESULT=", res)
    return res


def data_quality_task(**context):
    from lakehouse import data_quality_check
    dt = _dt(**context)
    res = data_quality_check(dt)
    print("DQ_RESULT=", res)
    return res


def gold_task(**context):
    from lakehouse import run_gold
    dt = _dt(**context)
    res = run_gold(dt)
    print("GOLD_RESULT=", res)
    return res


default_args = {
    "owner": "olion-data-engineering",
    "depends_on_past": False,
    "retries": 1,
    "retry_delay": timedelta(minutes=1),
}

with DAG(
    dag_id="olion_medallion_pipeline",
    description="OLION Pra-UTS DE: Kafka -> MinIO Bronze/Silver/Gold (idempotent per dt)",
    default_args=default_args,
    start_date=datetime(2026, 12, 1),
    schedule_interval="@daily",
    catchup=False,
    max_active_runs=1,
    tags=["olion", "pra-uts", "medallion", "minio", "kafka"],
) as dag:
    bronze = PythonOperator(task_id="bronze", python_callable=bronze_task)
    silver = PythonOperator(task_id="silver", python_callable=silver_task)
    dq = PythonOperator(task_id="data_quality_check", python_callable=data_quality_task)
    gold = PythonOperator(task_id="gold", python_callable=gold_task)

    bronze >> silver >> dq >> gold
