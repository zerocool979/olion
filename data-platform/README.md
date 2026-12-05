# OLION Data Platform ? Pra-UTS Data Engineering (MITI.505)

Branch: `feat/de-pra-uts-lakehouse-airflow` (Person 2)

Komponen ini melengkapi pipeline *data engineering* OLION tanpa mengubah kode service Go/Java/Next.js yang sudah ada. Pipeline membaca event domain OLION dari topik Kafka `olion.domain.events.v1` (consumer group terpisah `olion-lakehouse-bronze`) lalu mendaratkan data ke MinIO bucket `lake` dengan pola *Medallion Architecture* (`bronze` / `silver` / `gold`) yang diorkestrasi Airflow.

## Arsitektur

- Sumber event: OLION Outbox Publisher -> Kafka/Redpanda topik `olion.domain.events.v1` (key = `aggregate_id`, JSON envelope sesuai `contracts/events/`).
- Consumer bronze: Python consumer (`data-platform/src/lakehouse.py`) group `olion-lakehouse-bronze` (tidak mengganggu `olion-analytics-events`).
- Data lake: MinIO bucket `lake` (S3-compatible).
  - `bronze/events/dt=YYYY-MM-DD/` : JSONL + Parquet mentah, kolom `_ingested_at`, `_source` (+ capture kafka offset). Disertakan data duplikat/rusak untuk uji pembersihan.
  - `silver/events/dt=YYYY-MM-DD/` : Parquet bersih, `occurred_at` tervalidasi (UTC), `event_type` tervalidasi (12 enum kontrak OLION), duplikat `event_id` dihapus (idempotent overwrite per partisi).
  - `gold/daily_activity_summary/dt=YYYY-MM-DD/` : agregasi aktivitas harian (diskusi/komentar/vote/report/moderasi/login).
  - `gold/moderation_summary/dt=YYYY-MM-DD/` : agregasi moderasi/penghapusan harian.
- Orkestrasi: Airflow DAG `olion_medallion_pipeline` (`bronze -> silver -> data_quality_check -> gold`), idempotent overwrite per partisi `dt`.
- Data quality (2 check otomatis, task gagal bila tidak lolos):
  1. Tidak ada `event_id` null/duplikat di silver.
  2. Semua `event_type` valid (12 enum kontrak OLION) dan `occurred_at` valid.

## Prasyarat

- Docker Desktop (Compose v2)
- Python 3.11+ (untuk menjalankan simulator/konsumer lokal & bukti idempotency)

## Menjalankan (lokal)

1. Salin env contoh (jangan commit `.env` asli):
   ```powershell
   Copy-Item data-platform/.env.example data-platform/.env
   ```
2. Nyalakan Kafka/Redpanda, MinIO, dan Airflow:
   ```powershell
   docker compose -f data-platform/docker-compose.yml up -d
   ```
   Layanan:
   - Redpanda/Kafka: `localhost:19092` (internal `redpanda:9092`)
   - MinIO API: `localhost:9000`, Console: `localhost:9001` (minioadmin/minioadmin)
   - Airflow UI: `localhost:8080` (airflow/airflow)

3. (Opsional, pengujian lokal) Produce event domain OLION yang realistis (sesuai JSON Schema OLION) ke topik `olion.domain.events.v1`:
   ```powershell
   $env:PYTHONPATH="data-platform/src"
   $env:KAFKA_BOOTSTRAP_SERVERS="localhost:19092"
   python -c "from lakehouse import produce_sample_events; print(produce_sample_events('2026-12-05'))"
   ```
   Simulator menyertakan beberapa record duplikat/rusak terpisah untuk uji pembersihan silver.

4. Trigger DAG Airflow (UI: DAG `olion_medallion_pipeline` klik Trigger, atau CLI):
   ```powershell
   docker compose -f data-platform/docker-compose.yml exec airflow airflow dags trigger olion_medallion_pipeline -r manual__prauts_20261205_1
   ```
   Jalankan sekali lagi untuk bukti idempotent:
   ```powershell
   docker compose -f data-platform/docker-compose.yml exec airflow airflow dags trigger olion_medallion_pipeline -r manual__prauts_20261205_2
   ```

5. Bukti idempotency (kueri pembanding gold run-1 vs run-2 harus identik):
   ```powershell
   $env:PYTHONPATH="data-platform/src"; $env:LOCAL_DATA_DIR="data-platform/.lake"
   $env:MINIO_ENDPOINT="localhost:9000"; $env:MINIO_ACCESS_KEY="minioadmin"; $env:MINIO_SECRET_KEY="minioadmin"; $env:MINIO_BUCKET="lake"
   python data-platform/scripts/prove_idempotency.py
   ```

6. Query Gold + grafik:
   ```powershell
   $env:PYTHONPATH="data-platform/src"; $env:LOCAL_DATA_DIR="data-platform/.lake"
   python data-platform/scripts/query_gold.py
   ```

## Struktur

```
data-platform/
  docker-compose.yml        # Redpanda/Kafka + MinIO + Airflow
  .env.example
  README.md
  diagram_alur_data.png
  dags/
    olion_medallion_pipeline.py
  src/
    config.py
    lakehouse.py            # consumer bronze, silver, dq, gold, idempotency
  scripts/
    produce_events.py
    prove_idempotency.py
    query_gold.py
  output/                   # bukti (dq, idempotency, chart)
```

## Catatan keamanan
- `.env` asli, credential, dan folder `.lake/`/log tidak di-commit (lihat `.gitignore`).
- Simulator lokal hanya untuk pengujian; sumber produksi tetap outbox OLION -> Kafka.
