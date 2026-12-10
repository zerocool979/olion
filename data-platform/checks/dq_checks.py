"""Run 5 mandatory Data Quality checks on Silver."""
from __future__ import annotations
import argparse, json, os, sys
ROOT = os.path.abspath(os.path.join(os.path.dirname(__file__), "..", "src"))
if ROOT not in sys.path:
    sys.path.insert(0, ROOT)
from lakehouse import data_quality_check, validate_pipeline_date

def main():
    p = argparse.ArgumentParser()
    p.add_argument("--dt", default=os.getenv("PIPELINE_DATE", "2026-12-05"))
    args = p.parse_args()
    dt = validate_pipeline_date(args.dt)
    res = data_quality_check(dt)
    print("DQ_RESULT=")
    print(json.dumps(res, indent=2, default=str))

if __name__ == "__main__":
    main()
