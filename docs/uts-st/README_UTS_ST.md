# UTS Sistem Terdistribusi — OLION 3 Node

Dokumen ini menjelaskan cara menjalankan, menguji, dan membuktikan tiga hal
yang diminta pada UTS: **arsitektur 3 node**, **traceability end-to-end**, dan
**audit trail append-only** untuk seluruh aksi bisnis OLION.

| Item | Nilai |
| --- | --- |
| Repository | `https://github.com/zerocool979/olion` |
| Branch Person 2 | `feat/st-uts-person2-audit-trace-multinode` |
| Diagram | [`diagram_arkitektur_uts_3node.png`](diagram_arkitektur_uts_3node.png) (300 DPI, dibuat oleh `generate_diagram.py`) |
| Pembagian kerja | [`PEMBAGIAN_KERJA.md`](PEMBAGIAN_KERJA.md) |
| Catatan penggunaan AI | [`AI-USAGE.md`](AI-USAGE.md) |
| Compose 3 node | [`../../infra/multi-node/`](../../infra/multi-node) |

## 1. Arsitektur

OLION adalah aplikasi diskusi anonim berbasis microservice. Enam service Go
(Gateway, Auth, Discussion, Moderation, Outbox Publisher) dan satu worker Java
(Analytics Processor) berkomunikasi lewat REST internal dan Kafka. Semua event
domain ditulis ke tabel `outbox_events` di PostgreSQL dalam transaksi yang sama
dengan perubahan data, lalu dikirim ke Kafka oleh Outbox Publisher. Pola ini
mencegah dual-write: tidak ada event yang hilang ketika Kafka sedang mati, dan
tidak ada event yang dikirim untuk transaksi yang gagal commit.

Pembagian tiga node mengikuti batas kegagalan:

- **NODE 1 (Core API)** — Gateway, Auth, Discussion, Moderation, Outbox
  Publisher, PostgreSQL operasional. Menangani seluruh trafik tulis pengguna.
- **NODE 2 (Kafka & Analytics)** — Redpanda, Analytics PostgreSQL, Analytics
  Processor, Analytics API. Boleh mati tanpa menghentikan aplikasi inti.
- **NODE 3 (Web)** — Next.js `apps/web`. Hanya menyajikan halaman; seluruh data
  diambil dari Gateway NODE 1.

Kontrak antar-node hanya dua: Kafka `:19092` (event) dan HTTP `:8084`
(query analytics). Rincian alamat, port, dan urutan menyalakan ada di
[`infra/multi-node/README.md`](../../infra/multi-node/README.md).

## 2. Prasyarat

- Docker Engine 24+ dengan Compose v2
- Java 21 + Maven 3.9 (hanya untuk menjalankan tes lokal, bukan untuk runtime)
- Python 3.11+ dengan `kafka-python` bila ingin memakai utilitas DLQ

## 3. Menjalankan seluruh stack pada satu mesin

```bash
cp .env.example .env
# isi POSTGRES_PASSWORD, *_DB_PASSWORD, ANALYTICS_*_DB_PASSWORD,
# INTERNAL_API_KEY (>= 32 karakter), JWT_PRIVATE_KEY_PEM / ACTOR_REF_SECRET
docker compose up -d --build
docker compose ps
```

Health check yang harus dijawab:

```bash
curl -fsS http://localhost:8080/readyz
curl -fsS http://localhost:8084/healthz
docker compose exec -T analytics-processor \
  curl -fsS http://127.0.0.1:8086/actuator/health
```

`/healthz` Analytics API menjalankan `SELECT 1` ke Analytics PostgreSQL. Bila
database mati, jawabannya `503` dengan `"database":"down"`, bukan `200` palsu.

Untuk topologi tiga laptop, gunakan tiga compose file di `infra/multi-node/`
sesuai urutan NODE 2 → NODE 1 → NODE 3. Bagian 3 dokumen tersebut menjelaskan
variabel `NODE2_ADVERTISED_HOST`, `NODE2_KAFKA_BROKERS`, dan
`NODE1_GATEWAY_ORIGIN` yang wajib diubah.

## 4. Uji traceability satu transaksi

Setiap request dapat diberi `X-Trace-Id` sendiri. Gateway memvalidasi format
32 karakter heksadesimal, meneruskannya ke service Go, menyimpannya di
`outbox_events.trace_id`, dan mengirimkannya di header Kafka. Analytics
Processor memakai nilai yang sama untuk `analytics.raw_events` dan
`analytics.audit_trail`, serta mengisi MDC sehingga setiap baris log JSON
memuat `trace_id` yang sama.

```bash
TRACE=367d0a1ed4e9e7b42f5748fab88b802d
curl -i -X POST http://localhost:8080/api/v1/auth/register \
  -H "Content-Type: application/json" \
  -H "X-Trace-Id: $TRACE" \
  -d '{"email":"trace@example.com","password":"Password123!"}'

python analytics/tools/trace_transaction.py --trace-id "$TRACE"
```

Keluaran skrip memeriksa enam tahap: Gateway→service, service→outbox,
outbox→Kafka, Kafka→processor, processor→analytic DB, dan audit trail.
Query SQL manual tersedia di `db/analytics/tools/traceability_check.sql`:

```bash
docker compose exec -T analytics-postgres \
  psql -U olion_analytics_admin -d olion_analytics \
  -v trace_id=$TRACE -f /db/analytics/tools/traceability_check.sql
```

## 5. Uji audit trail append-only

Tabel `analytics.audit_trail` mencatat `actor_ref`, `occurred_at`,
`source_service`, `source_ip_or_origin`, `action`, `target_type`, `target_id`,
`before_state`, `after_state`, `result`, `trace_id`, dan `request_id`. Tabel
ini terpisah dari `analytics.application_logs` yang hanya berisi log teknis.

Penolakan mutasi diuji langsung di database, bukan lewat kode aplikasi:

```bash
docker compose exec -T analytics-postgres psql -U olion_analytics_admin -d olion_analytics -c "
  SELECT occurred_at, actor_ref, action, target_type, target_id, result, trace_id
  FROM analytics.audit_trail ORDER BY occurred_at DESC LIMIT 10;"

docker compose exec -T analytics-postgres psql -U olion_analytics_admin -d olion_analytics -c "
  UPDATE analytics.audit_trail SET result='FAILED';"
# ERROR: analytics.audit_trail bersifat append-only: UPDATE tidak diizinkan

docker compose exec -T analytics-postgres psql -U olion_analytics_admin -d olion_analytics -c "
  DELETE FROM analytics.audit_trail;"
# ERROR: analytics.audit_trail bersifat append-only: DELETE tidak diizinkan
```

Dua lapis pertahanan:

1. `REVOKE UPDATE, DELETE, TRUNCATE` dari `analytics_writer` dan
   `analytics_reader` (hanya `INSERT` + `SELECT` untuk writer).
2. Trigger `trg_audit_trail_no_update_delete` dan
   `trg_audit_trail_no_truncate` yang melempar exception
   `insufficient_privilege`, sehingga superuser sekalipun tidak dapat
   mengubah baris lama tanpa mematikan trigger terlebih dahulu.

Koreksi dilakukan dengan menambah baris audit baru, bukan menimpa baris lama.
`audit_id` deterministik (`UUID` dari `event_id` + `action`) membuat replay
event yang sama tidak menggandakan baris (`ON CONFLICT (audit_id) DO NOTHING`).

## 6. Uji ketahanan: matikan NODE 2

Skenario membuktikan aplikasi inti tidak bergantung pada Analytics:

```bash
# 1) Catat posisi awal.
docker compose exec -T postgres psql -U olion_admin -d olion_ops -Atc \
  "SELECT count(*) FROM discussion.outbox_events WHERE published_at IS NULL;"

# 2) Matikan consumer analytics.
docker compose stop analytics-processor

# 3) Lakukan aksi bisnis dari UI atau API (buat diskusi/komentar).
#    Aplikasi tetap menjawab 200/201 karena penulisan berjalan di NODE 1.

# 4) Event yang sudah dipublikasikan tetap ada di Kafka; event baru tetap
#    tercatat di outbox. Tidak ada kehilangan data.
docker compose exec -T redpanda rpk topic consume olion.domain.events.v1 \
  --brokers 127.0.0.1:9092 -n 5

# 5) Nyalakan kembali processor.
docker compose start analytics-processor

# 6) Buktikan event akhirnya masuk ke Analytics DB.
docker compose exec -T analytics-postgres psql -U olion_analytics_admin \
  -d olion_analytics -c \
  "SELECT event_type, count(*) FROM analytics.raw_events GROUP BY event_type ORDER BY 1;"
docker compose exec -T analytics-postgres psql -U olion_analytics_admin \
  -d olion_analytics -c \
  "SELECT action, count(*) FROM analytics.audit_trail GROUP BY action ORDER BY 1;"
```

Karena consumer memakai `enable-auto-commit: false` dan commit manual setelah
transaksi database selesai, event yang tertunda diproses ulang setelah
consumer hidup. `raw_events.event_id` dan `audit_trail.audit_id` yang unik
menjaga idempotensi bila terjadi duplikasi.

## 7. Pengujian otomatis

```bash
# Unit + Testcontainers (PostgreSQL & Kafka ephemeral)
cd analytics/processor && mvn -B clean test

# Unit API
cd analytics/api && mvn -B test

# Kontrak OpenAPI/JSON Schema/Kafka + compose config
python tests/contracts/validate_contracts.py
python tests/contracts/check_routes.py
python tests/contracts/check_env.py
```

Tes integrasi `AnalyticsPipelineIntegrationTest` memakai container PostgreSQL
sungguhan, memverifikasi penulisan `raw_events`, `processed_events`,
`daily_activity_metrics`, `audit_trail`, serta menolak `UPDATE` dan `DELETE`
pada tabel audit.

## 8. Utilitas DLQ

```bash
python -m pip install -r analytics/tools/requirements.txt
python analytics/tools/dlq_inspect.py --bootstrap localhost:19092 --limit 20
python analytics/tools/dlq_replay.py --bootstrap localhost:19092 --dry-run
python analytics/tools/dlq_replay.py --bootstrap localhost:19092 --state .dlq-replayed.json
```

Replay hanya menerima topic asal yang ada di allowlist, menyimpan `dlq_id` ke
state file secara atomik, dan menambahkan header `x-dlq-replay-id` agar pesan
hasil replay dapat dibedakan dari pesan asli.

## 9. Batasan yang diketahui

- Latihan tiga node pada satu mesin memakai `host.docker.internal` sebagai
  alamat Kafka yang diiklankan. Pada tiga mesin terpisah nilai itu wajib
  diganti IP LAN/Tailscale NODE 2.
- Screenshot pada laporan dibuat dari stack lokal satu mesin; bukti demo tiga
  laptop terpisah memerlukan pengambilan gambar tambahan di lingkungan
  laboratorium.
- `analytics/api` hanya menyediakan operasi baca. Tidak ada endpoint untuk
  mengubah atau menghapus audit trail.
