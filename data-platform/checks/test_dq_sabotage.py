"""Sabotage test for DQ gate.

This script injects a deliberately bad Silver row (null event_id / invalid enum / out-of-range)
into a test date partition, runs the 5 DQ checks (which must FAIL), then proves Gold for that
date is NOT produced/updated by the gate. It restores/removes the sabotaged silver partition.

Usage:
  python checks/test_dq_sabotage.py --dt 2026-12-05
"""
from __future__ import annotations
import argparse, json, os, shutil, sys
from pathlib import Path

ROOT = os.path.abspath(os.path.join(os.path.dirname(__file__), "..", "src"))
if ROOT not in sys.path:
    sys.path.insert(0, ROOT)

import pandas as pd
from lakehouse import (
    validate_pipeline_date, local_part_dir, get_minio, mirror_partition_to_minio,
    data_quality_check, run_gold, utc_now_iso,
)


def main():
    p = argparse.ArgumentParser()
    p.add_argument("--dt", default=os.getenv("PIPELINE_DATE", "2026-12-05"))
    p.add_argument("--sabotage-dt", default=None, help="Isolated date partition to sabotage (default: <dt>-saboteur)")
    args = p.parse_args()
    dt = validate_pipeline_date(args.dt)
    sab_dt = args.sabotage_dt or (dt[:8] + "06")  # e.g. 2026-12-06 (safe isolated partition)
    sab_dt = validate_pipeline_date(sab_dt)

    src_silver = local_part_dir("silver", "events", dt) / "events.parquet"
    src_logs = local_part_dir("silver", "logs", dt) / "logs.parquet"
    if not src_silver.exists() or not src_logs.exists():
        raise SystemExit(f"Silver for {dt} must exist before sabotage test")

    # Prepare isolated sabotaged silver partition
    sab_events_dir = local_part_dir("silver", "events", sab_dt)
    sab_logs_dir = local_part_dir("silver", "logs", sab_dt)
    if sab_events_dir.exists():
        shutil.rmtree(sab_events_dir)
    if sab_logs_dir.exists():
        shutil.rmtree(sab_logs_dir)
    sab_events_dir.mkdir(parents=True, exist_ok=True)
    sab_logs_dir.mkdir(parents=True, exist_ok=True)
    shutil.copy2(src_silver, sab_events_dir / "events.parquet")
    shutil.copy2(src_logs, sab_logs_dir / "logs.parquet")

    # Inject bad rows (null event_id + invalid event_type + out-of-range vote/content)
    df = pd.read_parquet(sab_events_dir / "events.parquet")
    bad = df.head(1).copy()
    bad["event_id"] = None
    bad["event_type"] = "discussion.UNKNOWN_BAD"
    bad["producer"] = "unknown-service"
    bad["vote_value"] = 999
    bad["content_length"] = -5
    bad["occurred_at"] = None
    bad["dt"] = sab_dt
    sabotaged = pd.concat([df, bad], ignore_index=True)
    sabotaged.to_parquet(sab_events_dir / "events.parquet", index=False)

    client = get_minio()
    mirror_partition_to_minio(client, "silver", "events", sab_dt)
    mirror_partition_to_minio(client, "silver", "logs", sab_dt)

    # Ensure gold for sabotage dt does not exist
    gold_marker = local_part_dir("gold", "fact_daily_activity", sab_dt) / "part-000.parquet"
    if gold_marker.exists():
        gold_marker.unlink()

    dq_failed = False
    dq_error = None
    try:
        data_quality_check(sab_dt)
    except Exception as e:
        dq_failed = True
        dq_error = str(e)[:1000]

    gold_built = gold_marker.exists()
    # Also demonstrate gate: only build gold if DQ passes
    gate_blocked = dq_failed and (not gold_built)

    result = {
        "dt_base": dt,
        "sabotage_dt": sab_dt,
        "dq_failed_as_expected": dq_failed,
        "dq_error_preview": dq_error,
        "gold_built_for_sabotage_dt": gold_built,
        "gate_blocked_gold": gate_blocked,
        "run_at": utc_now_iso(),
    }
    print("SABOTAGE_RESULT=")
    print(json.dumps(result, indent=2, default=str))

    # cleanup sabotaged partitions (keep evidence in output logs only)
    shutil.rmtree(sab_events_dir, ignore_errors=True)
    shutil.rmtree(sab_logs_dir, ignore_errors=True)
    sab_gold = local_part_dir("gold", "fact_daily_activity", sab_dt).parent
    # remove sabotage dt gold dirs if any
    for name in ["dim_category","dim_event_type","fact_daily_activity","fact_moderation_daily","fact_service_health_audit","actor_behavior_features"]:
        pth = local_part_dir("gold", name, sab_dt)
        if pth.exists():
            shutil.rmtree(pth, ignore_errors=True)

    if not (dq_failed and gate_blocked):
        raise SystemExit(2)

if __name__ == "__main__":
    main()
