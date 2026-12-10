# Panduan Multi-Node (3 Komputer) - OLION UTS

Tujuan: menjalankan demo OLION terdistribusi 3 node (1 node = 1 komputer) dengan koneksi LAN/Tailscale.

## Pembagian Node
- **Node 1 (Person 1 / Operational):** OLION microservices + PostgreSQL operasional + Kafka/Redpanda + outbox publisher.
- **Node 2 (Person 2 / Data Platform):** ingestion consumer (multi-topic), MinIO (Bronze/Silver/Gold), Airflow DAG, PostgreSQL DWH, DQ + ML scoring.
- **Node 3 (Person 3 / Serving & ML):** Dashboard analytics UI (8501), ML anomaly UI (8502), opsional frontend OLION.

## Prasyarat Jaringan
- Semua node terhubung LAN yang sama atau Tailscale.
- Catat IP/Tailscale masing-masing node:
  - `NODE1_IP` (Kafka/OLION gateway)
  - `NODE2_IP` (MinIO/DWH/Airflow)
  - `NODE3_IP` (Dashboard/ML UI)
- Port yang perlu bisa diakses antar-node (minimal):
  - Node 1: `19092` (Kafka external), `8080` (gateway)
  - Node 2: `9000/9001` (MinIO), `5434` (DWH), `8085` (Airflow, opsional)
  - Node 3: `8501` (dashboard), `8502` (ML UI)

## Node 1 (Operational)
1. Salin env: `cp .env.node1.example .env.node1`
2. Isi password/secret (jangan commit `.env.node1`).
3. Jalankan:
   ```bash
   docker compose -f docker-compose.node1-operational.yml --env-file .env.node1 up -d
   ```
4. Pastikan Kafka advertise address memakai IP Node 1 (`NODE1_HOST`/`KAFKA_ADVERTISED_HOST` sesuai env).

## Node 2 (Data Platform)
1. Salin env: `cp .env.node2.example .env.node2`
2. Set `KAFKA_BOOTSTRAP_SERVERS=<NODE1_IP>:19092`.
3. Jalankan:
   ```bash
   docker compose -f docker-compose.node2-data-platform.yml --env-file .env.node2 up -d
   ```
4. Buka Airflow `http://<NODE2_IP>:8085` (user/pass dari env), trigger DAG `olion_uts_medallion_dag`.
5. Pastikan consumer group data platform: `olion-uts-bronze-loader` (tidak bentrok dengan Java analytics).

## Node 3 (Dashboard + ML)
1. Salin env: `cp .env.node3.example .env.node3`
2. Set `MINIO_ENDPOINT=<NODE2_IP>:9000` dan `DWH_HOST=<NODE2_IP>`.
3. Jalankan:
   ```bash
   docker compose -f docker-compose.node3-serving-ml.yml --env-file .env.node3 up -d
   ```
4. Buka:
   - Dashboard: `http://<NODE3_IP>:8501`
   - ML UI: `http://<NODE3_IP>:8502`

## Urutan Demo Live (3 Laptop)
1. Node 1 nyalakan OLION + Kafka (operasional).
2. Node 2 nyalakan ingestion+Airflow+MinIO+DWH.
3. Trigger/biarkan DAG berjalan: Kafka -> Bronze -> Silver -> DQ -> Gold -> DWH -> ML scoring.
4. Node 3 buka Dashboard & ML UI.
5. Buat transaksi baru di OLION (Node 1), jalankan ulang DAG untuk tanggal partisi terkait, lalu refresh Node 3 untuk melihat perubahan Gold.
6. (Bukti DQ) jalankan skenario sabotase di Node 2 (DQ gagal, Gold tidak berubah).

## Catatan Keamanan
- Gunakan hanya `.env.*.example` di repo; file `.env` asli jangan di-commit.
- Batasi port ke jaringan Tailscale/LAN internal.
- Jangan expose MinIO/DWH ke internet publik.
