"""Idempotent load of Gold parquet partitions into PostgreSQL DWH (schema gold)."""
from __future__ import annotations
import argparse, json, os, sys
ROOT = os.path.abspath(os.path.join(os.path.dirname(__file__), "..", "src"))
if ROOT not in sys.path:
    sys.path.insert(0, ROOT)
from lakehouse import load_gold_to_dwh, validate_pipeline_date

def main():
    p = argparse.ArgumentParser()
    p.add_argument("--dt", default=os.getenv("PIPELINE_DATE", "2026-12-05"))
    args = p.parse_args()
    dt = validate_pipeline_date(args.dt)
    res = load_gold_to_dwh(dt)
    print("DWH_LOAD_RESULT=")
    print(json.dumps(res, indent=2, default=str))

if __name__ == "__main__":
    main()
