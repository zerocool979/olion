"""Consume OLION Kafka topics and land raw records to Bronze (MinIO + local lake)."""
from __future__ import annotations
import argparse
import json
import os
import sys

ROOT = os.path.abspath(os.path.join(os.path.dirname(__file__), "..", "src"))
if ROOT not in sys.path:
    sys.path.insert(0, ROOT)

from lakehouse import bronze_ingest_with_seed, validate_pipeline_date


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--dt", default=os.getenv("PIPELINE_DATE", "2026-12-05"))
    args = parser.parse_args()
    dt = validate_pipeline_date(args.dt)
    res = bronze_ingest_with_seed(dt)
    print("BRONZE_INGEST_RESULT=")
    print(json.dumps(res, indent=2, default=str))


if __name__ == "__main__":
    main()
