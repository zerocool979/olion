# Catatan Penggunaan AI (AI-USAGE.md)

Dokumen ini mencatat penggunaan bantuan AI pada pengerjaan UTS Data Engineering (MITI.505) untuk proyek OLION secara transparan.

## Alat AI yang digunakan
- **OpenCode (agent coding assistant)**: digunakan untuk membantu menyusun struktur folder `data-platform/`, menulis skrip pipeline (ingestion/transform/checks/dashboard/ML), menulis konfigurasi Docker Compose/Airflow, menyusun dokumentasi, dan merapikan perintah verifikasi.

## Bagian yang dibantu AI
- Boilerplate kode Python untuk consumer Kafka -> Bronze, transform Bronze->Silver->Gold (DuckDB/Pandas/PyArrow), 5 data quality checks, loader Gold -> PostgreSQL DWH (psycopg2 upsert/replace partisi), dashboard Streamlit, dan service ML IsolationForest.
- Draft konfigurasi `docker-compose.yml` (Redpanda, MinIO, Postgres DWH, Airflow, dashboard, ml-service) dan 3 file compose multi-node.
- Draft dokumentasi (`README.md`, `PEMBAGIAN_KERJA.md`, panduan multi-node) dan skrip pembuatan diagram arsitektur.

## Bagian yang diverifikasi/ditentukan manusia (Person 2)
- Kesesuaian desain dengan kontrak OLION (`contracts/events/domain-events.schema.json`, `contracts/events/log.v1.json`, `contracts/kafka/topics.yaml`) termasuk 12 `event_type`, topik Kafka, dan aturan privasi (tanpa email/IP/teks sensitif; `actor_ref` di-mask/hash).
- Keputusan arsitektur: consumer group terpisah `olion-uts-bronze-loader` agar tidak mengganggu Java Analytics Processor; idempotensi per partisi `dt=YYYY-MM-DD`; DQ gate memblokir Gold saat gagal.
- Eksekusi nyata pipeline, pemeriksaan output, uji sabotase DQ, uji idempotency 2x run, pengambilan screenshot bukti, dan review akhir sebelum commit/push.

## Batasan / catatan
- AI dapat menghasilkan kesalahan; seluruh konfigurasi, query, dan hasil akhir diverifikasi dengan menjalankan container dan memeriksa log/output nyata.
- Tidak ada kredensial/secret asli yang ditulis ke repository; hanya `.env.example`.
