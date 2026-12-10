"""Produce sample OLION streams (domain events, system logs, CDC audit) to Kafka topics."""
from __future__ import annotations
import argparse
import os
import sys

ROOT = os.path.abspath(os.path.join(os.path.dirname(__file__), "..", "src"))
if ROOT not in sys.path:
    sys.path.insert(0, ROOT)

from lakehouse import produce_all_sample_streams, validate_pipeline_date


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--dt", default=os.getenv("PIPELINE_DATE", "2026-12-05"))
    parser.add_argument("--bootstrap", default=os.getenv("KAFKA_BOOTSTRAP_SERVERS", "localhost:19092"))
    args = parser.parse_args()
    dt = validate_pipeline_date(args.dt)
    res = produce_all_sample_streams(dt, bootstrap=args.bootstrap)
    print("PRODUCE_RESULT=")
    print(res)


if __name__ == "__main__":
    main()
