#!/usr/bin/env python3
"""Inspeksi DLQ OLION tanpa mengubah state.

Membaca pesan dari topic DLQ (default: olion.domain.events.dlq.v1) lalu
mencetak satu baris JSON per pesan. Topik asal, stage, error_code, trace_id,
dan cuplikan pesan asli ikut ditampilkan agar operator dapat memutuskan replay.

Contoh:
    python analytics/tools/dlq_inspect.py --bootstrap localhost:19092 --limit 20
"""
from __future__ import annotations

import argparse
import json
import sys
from typing import Any

try:
    from kafka import KafkaConsumer
except ImportError:  # pragma: no cover - pesan operasional
    print("kafka-python belum terpasang: pip install -r analytics/tools/requirements.txt", file=sys.stderr)
    raise SystemExit(2)


def parse_args() -> argparse.Namespace:
    parser = argparse.ArgumentParser(description="Inspeksi pesan DLQ OLION (read-only).")
    parser.add_argument("--bootstrap", default="localhost:19092", help="Alamat broker Kafka.")
    parser.add_argument("--topic", default="olion.domain.events.dlq.v1", help="Topic DLQ.")
    parser.add_argument("--limit", type=int, default=20, help="Jumlah pesan maksimum.")
    parser.add_argument("--offset-reset", choices=["earliest", "latest"], default="earliest")
    parser.add_argument("--group", default=None, help="Group id unik; default dibuat acak agar tidak menggeser offset konsumen lain.")
    parser.add_argument("--raw", action="store_true", help="Cetak payload DLQ mentah, bukan ringkasan.")
    return parser.parse_args()


def summarize(value: bytes) -> dict[str, Any]:
    try:
        payload = json.loads(value.decode("utf-8"))
    except (UnicodeDecodeError, json.JSONDecodeError):
        return {"valid_json": False, "preview": value.decode("utf-8", errors="replace")[:500]}
    return {
        "valid_json": True,
        "dlq_id": payload.get("dlq_id"),
        "failed_at": payload.get("failed_at"),
        "original_topic": payload.get("original_topic"),
        "stage": payload.get("stage"),
        "error_code": payload.get("error_code"),
        "error_message": payload.get("error_message"),
        "trace_id": payload.get("trace_id"),
        "original_message_preview": str(payload.get("original_message", ""))[:300],
    }


def main() -> int:
    args = parse_args()
    if args.limit <= 0:
        print("--limit harus > 0", file=sys.stderr)
        return 2
    consumer = KafkaConsumer(
        args.topic,
        bootstrap_servers=args.bootstrap.split(","),
        auto_offset_reset=args.offset_reset,
        enable_auto_commit=False,
        consumer_timeout_ms=5000,
        group_id=args.group,
        value_deserializer=lambda v: v,
    )
    try:
        printed = 0
        for record in consumer:
            output = record.value.decode("utf-8", errors="replace") if args.raw else json.dumps(summarize(record.value), ensure_ascii=False)
            print(json.dumps({
                "topic": record.topic,
                "partition": record.partition,
                "offset": record.offset,
                "key": record.key.decode("utf-8", errors="replace") if record.key else None,
                "message": json.loads(output) if not args.raw else output,
            }, ensure_ascii=False))
            printed += 1
            if printed >= args.limit:
                break
        print(f"inspected={printed}", file=sys.stderr)
        return 0
    finally:
        consumer.close()


if __name__ == "__main__":
    raise SystemExit(main())
