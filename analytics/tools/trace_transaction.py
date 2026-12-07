#!/usr/bin/env python3
"""Telusuri satu transaksi OLION dari Gateway sampai Analytics DB.

Rantai yang diperiksa:

    Gateway (HTTP, X-Trace-Id)
      -> Go service menulis auth/discussion/moderation.outbox_events
      -> Outbox Publisher mengirim ke Kafka (published_at terisi)
      -> Analytics Processor mengonsumsi dan menulis analytics.raw_events
      -> analytics.processed_events, analytics.application_logs,
         dan analytics.audit_trail

Skrip ini hanya membaca (SELECT) lewat `docker compose exec`; tidak ada
UPDATE/DELETE sehingga aman dijalankan pada data demo.

Contoh:
    python analytics/tools/trace_transaction.py --trace-id 367d0a1ed4e9e7b42f5748fab88b802d
    python analytics/tools/trace_transaction.py --trace-id ... --json
"""
from __future__ import annotations

import argparse
import json
import subprocess
import sys
from dataclasses import dataclass
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]


@dataclass
class Stage:
    name: str
    ok: bool
    detail: str


def run_psql(compose_file: str, service: str, user: str, database: str, sql: str) -> list[str]:
    command = [
        "docker", "compose", "-f", compose_file, "exec", "-T", service,
        "psql", "-U", user, "-d", database, "-At", "-F", "|", "-v", "ON_ERROR_STOP=1", "-c", sql,
    ]
    result = subprocess.run(command, cwd=ROOT, capture_output=True, text=True)
    if result.returncode != 0:
        raise SystemExit(f"psql gagal pada {service}: {result.stderr.strip()}")
    return [line for line in result.stdout.splitlines() if line.strip()]


def main() -> int:
    parser = argparse.ArgumentParser(description="Telusuri satu trace_id lintas service OLION.")
    parser.add_argument("--trace-id", required=True, help="32 karakter heksadesimal dari header X-Trace-Id.")
    parser.add_argument("--compose-file", default="docker-compose.yml",
                        help="Compose file yang menjalankan seluruh stack.")
    parser.add_argument("--ops-service", default="postgres")
    parser.add_argument("--ops-user", default="olion_admin")
    parser.add_argument("--ops-db", default="olion_ops")
    parser.add_argument("--analytics-service", default="analytics-postgres")
    parser.add_argument("--analytics-user", default="olion_analytics_admin")
    parser.add_argument("--analytics-db", default="olion_analytics")
    parser.add_argument("--json", action="store_true", help="Cetak hasil sebagai satu objek JSON.")
    args = parser.parse_args()

    trace_id = args.trace_id.strip().lower()
    if len(trace_id) != 32 or any(c not in "0123456789abcdef" for c in trace_id):
        print("trace_id harus 32 karakter heksadesimal", file=sys.stderr)
        return 2

    quoted = "'" + trace_id + "'"

    outbox_sql = f"""
        SELECT 'auth' AS src, event_id, event_type, created_at, published_at
        FROM auth.outbox_events WHERE trace_id = {quoted}
        UNION ALL
        SELECT 'discussion', event_id, event_type, created_at, published_at
        FROM discussion.outbox_events WHERE trace_id = {quoted}
        UNION ALL
        SELECT 'moderation', event_id, event_type, created_at, published_at
        FROM moderation.outbox_events WHERE trace_id = {quoted}
        ORDER BY created_at
    """
    # Tabel outbox berada di schema service; role admin memiliki akses penuh.
    outbox_rows = run_psql(args.compose_file, args.ops_service, args.ops_user, args.ops_db, outbox_sql)

    counts_sql = f"""
        SELECT 'raw_events', count(*) FROM analytics.raw_events WHERE trace_id = {quoted}
        UNION ALL
        SELECT 'processed_events', count(*) FROM analytics.processed_events WHERE trace_id = {quoted}
        UNION ALL
        SELECT 'application_logs', count(*) FROM analytics.application_logs WHERE trace_id = {quoted}
        UNION ALL
        SELECT 'audit_trail', count(*) FROM analytics.audit_trail WHERE trace_id = {quoted}
    """
    counts = {}
    for line in run_psql(args.compose_file, args.analytics_service, args.analytics_user,
                         args.analytics_db, counts_sql):
        key, value = line.split("|", 1)
        counts[key] = int(value)

    services = sorted({row.split("|")[0] for row in outbox_rows})
    unpublished = [row for row in outbox_rows if row.split("|")[4] in ("", None)]
    audit_actions = [line for line in run_psql(
        args.compose_file, args.analytics_service, args.analytics_user, args.analytics_db,
        f"SELECT action || ':' || result FROM analytics.audit_trail WHERE trace_id = {quoted} ORDER BY occurred_at",
    )]

    stages = [
        Stage("1. Gateway -> Go service",
              bool(outbox_rows),
              f"outbox row: {len(outbox_rows)} ({', '.join(services) if services else '-'})"),
        Stage("2. Go service -> Outbox",
              bool(outbox_rows) and len(unpublished) < len(outbox_rows),
              f"published: {len(outbox_rows) - len(unpublished)}/{len(outbox_rows)}"),
        Stage("3. Kafka -> Processor",
              counts["raw_events"] > 0,
              f"analytics.raw_events: {counts['raw_events']}"),
        Stage("4. Processor -> Analytics DB",
              counts["processed_events"] > 0,
              f"processed_events: {counts['processed_events']}"),
        Stage("5. Log terstruktur",
              counts["application_logs"] > 0,
              f"application_logs: {counts['application_logs']}"),
        Stage("6. Audit trail",
              counts["audit_trail"] > 0,
              f"audit_trail: {counts['audit_trail']} ({', '.join(audit_actions) if audit_actions else '-'})"),
    ]

    if args.json:
        print(json.dumps({
            "trace_id": trace_id,
            "stages": [{"stage": s.name, "ok": s.ok, "detail": s.detail} for s in stages],
            "complete": all(s.ok for s in stages),
        }, indent=2))
    else:
        print(f"trace_id = {trace_id}")
        print("-" * 78)
        for stage in stages:
            print(f"[{'OK' if stage.ok else 'MISSING'}] {stage.name:<28} {stage.detail}")
        print("-" * 78)
        print("RANTAI LENGKAP" if all(s.ok for s in stages) else "RANTAI BELUM LENGKAP")

    return 0 if all(s.ok for s in stages) else 1


if __name__ == "__main__":
    raise SystemExit(main())
