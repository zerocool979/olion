# OLION Data Platform — UTS Data Engineering (MITI.505)

Branch kerja: `feat/de-uts-olion-lakehouse-dashboard-ml` (Person 2, Data Platform)  
Basis: melanjutkan fondasi Pra-UTS (`data-platform/` + kontrak OLION) pada repo `zerocool979/olion`.

Platform ini membangun pipeline *data engineering* end-to-end untuk OLION (Anonymous Discussion Platform) tanpa mengubah service Go (`services/`), analytics Java (`analytics/`), frontend Next.js (`apps/web/`), kontrak (`contracts/`), atau workflow GitHub Actions. Sumber data berasal dari event/log aplikasi OLION (kontrak `contracts/events/*.json` dan `contracts/kafka/topics.yaml`).

## 1. Arsitektur

Diagram: `diagram_arsitektur_uts_de.png` (render via `scripts/render_architecture_diagram.py`, 300 DPI).

Alur utama:
1. **Sumber operasional OLION (Node 1)**: transaksi user/diskusi/komentar/vote/report/moderasi menghasilkan outbox event dan log terstruktur.
2. **Kafka/Redpanda** (multi-topik):
   - `olion.domain.events.v1` (12 event domain, sesuai kontrak OLION)
   - `olion.system.logs.v1` (log/audit trail terstruktur)
   - `olion.cdc.audit.v1` (snapshot/audit operasional CDC-style, jalur ingestion ke-3)
3. **Ingestion (`ingestion/`)**: consumer Python dengan consumer group terpisah **`olion-uts-bronze-loader`** (tidak mengganggu Java Analytics Processor) mendaratkan payload mentah ke MinIO bucket `lake` lapis Bronze.
4. **Bronze/Silver/Gold (MinIO, Medallion/Lakehouse)**.
5. **Data Quality (`checks/`)**: 5 uji wajib pada Silver; jika gagal pipeline berhenti (Gold tidak dibangun).
6. **PostgreSQL DWH (bonus)**: load tabel Gold idempotent (replace partisi `dt`).
7. **Airflow (`dags/olion_uts_medallion_dag.py`)**: orkestrasi harian.
8. **Dashboard (8501) + ML Anomaly UI (8502)**: membaca Gold/DWH.

## 2. Struktur Folder

```text
data-platform/
├── README.md
├── docker-compose.yml            # 1 perintah menyalakan stack lokal lengkap
├── .env.example                  # TANPA password/rahasia asli
├── AI-USAGE.md                   # Catatan transparan penggunaan AI
├── PEMBAGIAN_KERJA.md            # Pembagian kerja Person 1,2,3
├── diagram_arsitektur_uts_de.png # Diagram arsitektur (300 DPI)
├── ingestion/                    # producer simulator + bronze loader multi-topik
├── transform/                    # bronze->silver, silver->gold, gold->DWH
├── dags/                         # Airflow DAG terjadwal & idempotent
├── checks/                       # 5 DQ checks + uji sabotase
├── dashboard/                    # Streamlit dashboard (>= 3 pertanyaan bisnis)
├── ml/                           # Bonus: IsolationForest + UI + CLI scoring
├── multi-node/                   # 3 compose node + .env example + panduan
├── scripts/                      # render diagram, helper pra-UTS
├── src/                          # config, lakehouse engine, path_safety
└── output/                       # bukti eksekusi / log / screenshot helper
```

## 3. Medallion Data Model

### Bronze (raw, append/overwrite per partisi dt)
- `bronze/domain_events/dt=YYYY-MM-DD/` (dari `olion.domain.events.v1`)
- `bronze/system_logs/dt=YYYY-MM-DD/` (dari `olion.system.logs.v1`)
- `bronze/cdc_audit/dt=YYYY-MM-DD/` (dari `olion.cdc.audit.v1`)
- Metadata wajib tiap record/file batch: **`_ingested_at`**, **`_source`**, **`_batch_id`** (+ metadata Kafka offset pada capture).

### Silver (clean/typed/standardized/masked)
- `silver/events/dt=YYYY-MM-DD/events.parquet`
- `silver/logs/dt=YYYY-MM-DD/logs.parquet`
- `silver/cdc_audit/dt=YYYY-MM-DD/cdc_audit.parquet`
- Aturan: validasi tipe/timestamp, deduplikasi `event_id`/`log_id`/`cdc_id`, standarisasi `event_type`/`level`/`reason_code`/`action_type`/`service`, cast UTC timestamp, range check.
- Privasi: `actor_ref` di-*hash* (`acthash_*`), field teks sensitif tidak disimpan mentah (pesan log dimask `[REDACTED len=...]`), kolom sensitif dibuang dari payload.

### Gold (analytics/star schema + ML features) — grain eksplisit
- `gold/dim_category/` — **grain:** 1 baris per `category_slug`.
- `gold/dim_event_type/` — **grain:** 1 baris per `event_type`.
- `gold/fact_daily_activity/` — **grain:** 1 baris per `dt` (UTC) x `category_slug`.
- `gold/fact_moderation_daily/` — **grain:** 1 baris per `dt` (UTC) x `action_type` x `reason_code` x `target_type`.
- `gold/fact_service_health_audit/` — **grain:** 1 baris per `dt` (UTC) x `service` x `level` (metrik log + sinyal audit mencurigakan).
- `gold/actor_behavior_features/` — **grain:** 1 baris per `dt` (UTC) x `actor_ref` (fitur ML).
- `gold/ml_actor_anomaly_scores/` — output skor anomali batch.

## 4. Data Quality (5 uji) + Gate
`checks/dq_checks.py` (dipanggil task Airflow `run_data_quality_checks`) memvalidasi Silver:
1. **Null check**: `event_id`, `event_type`, `occurred_at`, `producer` tidak boleh null/kosong.
2. **Duplicate check**: tidak ada duplikat `event_id` (events) dan `log_id` (logs).
3. **Value range check**: `title_length`/`content_length` >= 0, `vote_value` dalam {-1,0,1}, `duration_ms` >= 0.
4. **Referential/domain integrity**: `event_type` harus dalam 12 enum kontrak OLION, `producer` valid (`auth-service`,`discussion-service`,`moderation-service`), `level`/`service` log valid.
5. **Freshness check**: timestamp terbaru event/log masih dalam ambang (<= 48 jam untuk batch demo lokal) terhadap waktu eksekusi.

**Gate:** task Airflow `run_data_quality_checks` gagal (`AssertionError`) saat ada pelanggaran; task `build_gold_tables` otomatis tidak jalan (`UPSTREAM_FAILED`/`SKIPPED`).

**Uji sabotase:** `checks/test_dq_sabotage.py` membuat partisi Silver terisolasi yang disuntik data buruk (null/invalid enum/out-of-range), menjalankan DQ (harus FAIL), dan membuktikan Gold partisi sabotase tidak terbentuk.

## 5. Orkestrasi Airflow (Idempotent)
DAG: `dags/olion_uts_medallion_dag.py` (`olion_uts_medallion_dag`, schedule `@daily`, `catchup=false`).

Urutan task:
`ingest_to_bronze >> transform_bronze_to_silver >> run_data_quality_checks >> build_gold_tables >> load_gold_to_dwh >> run_ml_anomaly_scoring`

Idempotensi: semua task menulis ulang *partition* `dt=YYYY-MM-DD` (overwrite file parquet/jsonl lokal + mirror MinIO; load DWH pakai `DELETE WHERE dt=...` lalu `INSERT` dalam transaksi). Dua run untuk `dt` yang sama menghasilkan jumlah baris/agregasi Gold & DWH identik.

## 6. Dashboard & Pertanyaan Bisnis
Dashboard Streamlit (`dashboard/app.py`, port **8501**) membaca Gold (Parquet/DuckDB atau DWH) dan menjawab minimal 3 pertanyaan bisnis:
1. **Tren aktivitas & kategori terpopuler:** volume diskusi/komentar/vote/user baru per hari dan kategori terpopuler.
2. **Efektivitas moderasi:** laporan masuk vs tindakan (HIDE/UNHIDE/RESOLVE/DISMISS), rasio HIDE/UNHIDE, alasan pelanggaran terbanyak.
3. **Kesehatan layanan & audit mencurigakan:** service dengan error/latency p95 tertinggi, serta aktor dengan pola aktivitas mencurigakan (fitur perilaku).

## 7. Bonus (+10%)
- **PostgreSQL DWH**: `postgres-dwh` (db `olion_dwh`, schema `gold`) + loader idempotent `transform/load_gold_to_dwh.py`.
- **ML Anomaly Service + UI sendiri** (`ml/`, port **8502**): IsolationForest pada `actor_behavior_features` (skor anomali, visualisasi, form prediksi real-time). CLI batch: `ml/train_score.py`.

## 8. Menjalankan Lokal (1 perintah stack)

Prasyarat: Docker Desktop (Compose v2).

```powershell
Copy-Item data-platform/.env.example data-platform/.env
docker compose -f data-platform/docker-compose.yml up -d --build
```

Layanan:
- Redpanda/Kafka: `localhost:19092` (internal `redpanda:9092`)
- MinIO API/Console: `localhost:9000` / `localhost:9001` (minioadmin/minioadmin)
- Airflow UI: `http://localhost:8085` (airflow/airflow)
- PostgreSQL DWH: `localhost:5434` (`olion_dwh`/`olion_dwh`)
- Dashboard: `http://localhost:8501`
- ML UI: `http://localhost:8502`

### Menjalankan pipeline (demo)
1. Produce sample multi-stream (domain+logs+cdc) ke Kafka:
   ```powershell
   $env:PYTHONPATH="data-platform/src"; $env:KAFKA_BOOTSTRAP_SERVERS="localhost:19092"
   python data-platform/ingestion/produce_streams.py --dt 2026-12-05
   ```
2. Trigger DAG via Airflow UI (`olion_uts_medallion_dag`) atau CLI:
   ```powershell
   docker compose -f data-platform/docker-compose.yml exec airflow airflow dags trigger olion_uts_medallion_dag --conf '{"dt":"2026-12-05"}'
   ```
3. (Idempotency proof) trigger ulang untuk dt yang sama, lalu cek Gold/DWH count tidak berubah.
4. (DQ sabotage proof) jalankan:
   ```powershell
   $env:PYTHONPATH="data-platform/src"; $env:LOCAL_DATA_DIR="data-platform/.lake"
   $env:MINIO_ENDPOINT="localhost:9000"; $env:MINIO_ACCESS_KEY="minioadmin"; $env:MINIO_SECRET_KEY="minioadmin"; $env:MINIO_BUCKET="lake"
   python data-platform/checks/test_dq_sabotage.py --dt 2026-12-05
   ```

## 9. Multi-Node (3 Komputer)
Lihat `multi-node/README.md` dan file:
- `multi-node/docker-compose.node1-operational.yml` (+ `.env.node1.example`)
- `multi-node/docker-compose.node2-data-platform.yml` (+ `.env.node2.example`)
- `multi-node/docker-compose.node3-serving-ml.yml` (+ `.env.node3.example`)

## 10. Keamanan & Catatan
- `.env` asli tidak di-commit (hanya `.env.example`).
- `actor_ref` di-hash di Silver/Gold; tidak menyimpan email/IP/password/token/teks sensitif mentah.
- DuckDB menggunakan API `con.read_parquet(path)` / parameter binding (tanpa *string interpolation* SQL untuk path).
- Consumer group ingestion terpisah (`olion-uts-bronze-loader`) agar tidak mengganggu `olion-analytics-events`.
