# Analytics DLQ Tools (Person 2)

Dua utilitas operasional untuk topic DLQ `olion.domain.events.dlq.v1` dan
`olion.system.logs.dlq.v1`. Keduanya hanya memakai `kafka-python`, tidak
menulis ke Analytics PostgreSQL, dan tidak memerlukan kredensial portal.

## Prasyarat

```bash
python -m pip install -r analytics/tools/requirements.txt
```

Broker Redpanda lokal mengekspos listener eksternal pada `localhost:19092`
(`docker-compose.yml`). Di lingkungan 3 node, gunakan `IP_NODE2:19092`.

## Inspeksi (read-only)

```bash
python analytics/tools/dlq_inspect.py --bootstrap localhost:19092 --limit 20
python analytics/tools/dlq_inspect.py --bootstrap localhost:19092 --topic olion.system.logs.dlq.v1
```

Keluarannya satu baris JSON per pesan: `dlq_id`, `original_topic`, `stage`,
`error_code`, `trace_id`, dan cuplikan pesan asli.

## Replay idempoten

```bash
# Lihat dampak tanpa mengirim apa pun.
python analytics/tools/dlq_replay.py --bootstrap localhost:19092 --dry-run

# Replay sungguhan; dlq_id dicatat ke state file.
python analytics/tools/dlq_replay.py --bootstrap localhost:19092 --state .dlq-replayed.json
```

Mekanisme idempotensi:

1. `dlq_id` dari payload DLQ menjadi kunci state file. Bila sudah ada, pesan
   dilewati (`skipped_duplicate`).
2. State file ditulis atomik (temporary file + `os.replace`) setelah setiap
   pesan berhasil dikirim dengan `acks=all`, sehingga proses yang terhenti
   tidak mengirim ulang pesan yang sudah tercatat.
3. `original_topic` wajib ada di allowlist (`olion.domain.events.v1`,
   `olion.system.logs.v1`); topic lain ditolak.
4. Header `x-dlq-replay-id`, `x-dlq-replayed-at`, dan `x-dlq-original-topic`
   ditambahkan agar pesan replay dapat dibedakan dari pesan asli.
5. Konsumen hilir tetap idempoten: `raw_events.event_id` dan
   `audit_trail.audit_id` memakai `ON CONFLICT DO NOTHING`, sehingga replay
   ganda tidak menggandakan metrik atau audit.

`.dlq-replayed.json` adalah state lokal dan tidak boleh di-commit (lihat
`.gitignore`).
