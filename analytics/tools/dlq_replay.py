#!/usr/bin/env python3
"""Replay DLQ OLION secara idempoten.

Aturan keamanan:
  * hanya topic asal yang ada di allowlist kontrak yang boleh di-replay;
  * setiap dlq_id dicatat pada state file dan tidak pernah dikirim dua kali;
  * --dry-run tidak menulis ke Kafka maupun state file;
  * header replay (x-dlq-replay-id, x-dlq-replayed-at) ditambahkan agar
    pesan hasil replay dapat dibedakan dari pesan asli.

Contoh:
    python analytics/tools/dlq_replay.py --bootstrap localhost:19092 --dry-run
    python analytics/tools/dlq_replay.py --bootstrap localhost:19092 --state .dlq-replayed.json
"""
from __future__ import annotations

import argparse
import json
import os
import sys
import tempfile
from datetime import datetime, timezone
from pathlib import Path
from typing import Any

try:
    from kafka import KafkaConsumer, KafkaProducer
except ImportError:  # pragma: no cover
    print("kafka-python belum terpasang: pip install -r analytics/tools/requirements.txt", file=sys.stderr)
    raise SystemExit(2)

ALLOWED_TOPICS = {
    "olion.domain.events.v1",
    "olion.system.logs.v1",
}


def parse_args() -> argparse.Namespace:
    parser = argparse.ArgumentParser(description="Replay DLQ OLION secara idempoten.")
    parser.add_argument("--bootstrap", default="localhost:19092")
    parser.add_argument("--topic", default="olion.domain.events.dlq.v1")
    parser.add_argument("--limit", type=int, default=50)
    parser.add_argument("--state", default=".dlq-replayed.json", help="State file dlq_id yang sudah di-replay.")
    parser.add_argument("--dry-run", action="store_true")
    parser.add_argument("--offset-reset", choices=["earliest", "latest"], default="earliest")
    return parser.parse_args()


def load_state(path: Path) -> dict[str, Any]:
    if not path.exists():
        return {"replayed": {}}
    try:
        data = json.loads(path.read_text(encoding="utf-8"))
    except json.JSONDecodeError as exc:
        raise SystemExit(f"state file tidak valid: {exc}")
    if not isinstance(data, dict) or not isinstance(data.get("replayed"), dict):
        raise SystemExit("state file harus memuat objek 'replayed'")
    return data


def save_state(path: Path, state: dict[str, Any]) -> None:
    path.parent.mkdir(parents=True, exist_ok=True)
    fd, tmp = tempfile.mkstemp(prefix=".dlq-state-", dir=str(path.parent))
    try:
        with os.fdopen(fd, "w", encoding="utf-8") as handle:
            json.dump(state, handle, ensure_ascii=False, indent=2, sort_keys=True)
        os.replace(tmp, path)
    finally:
        if os.path.exists(tmp):
            os.unlink(tmp)


def parse_dlq(value: bytes) -> dict[str, Any]:
    data = json.loads(value.decode("utf-8"))
    if not isinstance(data, dict):
        raise ValueError("payload DLQ bukan object")
    dlq_id = data.get("dlq_id")
    original_topic = data.get("original_topic")
    original_message = data.get("original_message")
    if not dlq_id or not original_topic or original_message is None:
        raise ValueError("dlq_id/original_topic/original_message wajib ada")
    if original_topic not in ALLOWED_TOPICS:
        raise ValueError(f"topic asal tidak diizinkan: {original_topic}")
    return data


def main() -> int:
    args = parse_args()
    if args.limit <= 0:
        print("--limit harus > 0", file=sys.stderr)
        return 2
    state_path = Path(args.state).resolve()
    state = load_state(state_path)
    replayed: dict[str, Any] = state["replayed"]
    consumer = KafkaConsumer(
        args.topic,
        bootstrap_servers=args.bootstrap.split(","),
        auto_offset_reset=args.offset_reset,
        enable_auto_commit=False,
        consumer_timeout_ms=5000,
        value_deserializer=lambda v: v,
    )
    producer = None if args.dry_run else KafkaProducer(
        bootstrap_servers=args.bootstrap.split(","),
        acks="all",
        enable_idempotence=True,
        value_serializer=lambda v: v,
        key_serializer=lambda v: v,
    )
    sent = skipped = invalid = 0
    try:
        for record in consumer:
            if sent >= args.limit:
                break
            try:
                data = parse_dlq(record.value)
            except (ValueError, json.JSONDecodeError, UnicodeDecodeError) as exc:
                invalid += 1
                print(json.dumps({"offset": record.offset, "status": "INVALID", "error": str(exc)}))
                continue
            dlq_id = str(data["dlq_id"])
            if dlq_id in replayed:
                skipped += 1
                continue
            now = datetime.now(timezone.utc).isoformat()
            if args.dry_run:
                print(json.dumps({"dlq_id": dlq_id, "status": "DRY_RUN",
                                  "target": data["original_topic"], "trace_id": data.get("trace_id")}))
                sent += 1
                continue
            headers = [
                ("x-dlq-replay-id", dlq_id.encode("utf-8")),
                ("x-dlq-replayed-at", now.encode("utf-8")),
                ("x-dlq-original-topic", str(data["original_topic"]).encode("utf-8")),
            ]
            if data.get("trace_id"):
                headers.append(("x-trace-id", str(data["trace_id"]).encode("utf-8")))
            producer.send(
                data["original_topic"],
                key=record.key,
                value=str(data["original_message"]).encode("utf-8"),
                headers=headers,
            ).get(timeout=10)
            producer.flush(timeout=10)
            replayed[dlq_id] = {"replayed_at": now, "target": data["original_topic"],
                                "source_partition": record.partition, "source_offset": record.offset}
            save_state(state_path, state)
            sent += 1
            print(json.dumps({"dlq_id": dlq_id, "status": "REPLAYED",
                              "target": data["original_topic"], "trace_id": data.get("trace_id")}))
    finally:
        consumer.close()
        if producer is not None:
            producer.close(timeout=10)
    print(json.dumps({"replayed_now": sent, "skipped_duplicate": skipped, "invalid": invalid,
                      "state_file": str(state_path)}))
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
