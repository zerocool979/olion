# Pembagian Kerja Tim OLION (UTS)

Project: OLION (Anonymous Discussion Platform + Data Platform)  
Mata kuliah: Data Engineering (MITI.505) / Sistem Terdistribusi (terintegrasi)

## Person 1 - Backend / Operational System (ST source + kontrak)
- Menjaga dan mengembangkan microservices OLION (Go): `auth-service`, `discussion-service`, `moderation-service`, `outbox-publisher`, `gateway`.
- Menjaga kontrak event/API (`contracts/events/*.json`, `contracts/openapi/*.yaml`, `contracts/kafka/topics.yaml`) sebagai sumber kebenaran.
- Menyediakan data operasional/sumber event (outbox -> Kafka `olion.domain.events.v1`, log terstruktur `olion.system.logs.v1`).
- Menyediakan Node 1 (operational stack) untuk demo 3 komputer: `multi-node/docker-compose.node1-operational.yml`.

## Person 2 - Data Platform / Pipeline (Data Engineering UTS)
- Membangun `data-platform/` end-to-end: ingestion multi-jalur Kafka -> Bronze, transform Bronze->Silver->Gold, DQ checks, Airflow DAG, DWH load, dashboard, ML anomaly service.
- Implementasi Bronze/Silver/Gold di MinIO (`lake`) dengan metadata wajib (`_ingested_at`, `_source`, `_batch_id`) dan partisi `dt=YYYY-MM-DD`.
- Implementasi 5 DQ checks + uji sabotase (DQ FAILED => Gold terblokir) dan bukti idempotency (2x run hasil identik).
- Membangun PostgreSQL DWH (`olion_dwh.gold`) untuk load Gold idempotent.
- Menyediakan Node 2 compose: `multi-node/docker-compose.node2-data-platform.yml`.

## Person 3 - Frontend / Serving / Demo Integration
- Integrasi tampilan frontend OLION (`apps/web`) dengan layanan backend/gateway.
- Menyiapkan Node 3 serving stack (Dashboard + ML UI, opsional frontend): `multi-node/docker-compose.node3-serving-ml.yml`.
- Menyiapkan skenario demo 3 laptop (Node 1 operasional, Node 2 data platform, Node 3 dashboard/ML/frontend) dan dokumentasi akses IP/Tailscale.
- Validasi pengalaman pengguna dashboard/ML UI untuk menjawab pertanyaan bisnis.

## Integrasi End-to-End
- Node 1 menghasilkan transaksi/event OLION -> Kafka.
- Node 2 mengonsumsi Kafka (consumer group terpisah), membangun Bronze/Silver/Gold, menjalankan DQ & ML scoring, memuat Gold ke DWH.
- Node 3 menampilkan Dashboard (8501) dan ML Anomaly UI (8502) dari Gold/DWH.
