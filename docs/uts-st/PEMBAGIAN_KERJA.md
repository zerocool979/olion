# Pembagian Kerja — OLION UTS Sistem Terdistribusi

Pembagian mengikuti batas kepemilikan kode yang sudah berjalan di repository,
bukan pembagian dokumen. Setiap orang memiliki service, kontrak, dan bukti uji
yang berbeda sehingga pekerjaan dapat diverifikasi secara terpisah.

## Ringkasan

| Aspek | Person 1 | Person 2 | Person 3 |
| --- | --- | --- | --- |
| Fokus | Core API Go | Kafka, analytics, audit, 3-node | Web app |
| Bahasa | Go 1.27 | Java 21 (Spring Boot) + Python tools | Next.js 15 |
| Service | Gateway, Auth, Discussion, Moderation, Outbox Publisher | Analytics Processor, Analytics API, Redpanda, Analytics PostgreSQL | `apps/web` |
| Database | `olion_ops` (schema auth/discussion/moderation) | `olion_analytics` (schema analytics) | — |
| Kontrak | `contracts/openapi/public.v1.yaml`, `contracts/events/*` | `analytics.audit_trail`, topik DLQ, endpoint `/api/v1/analytics/*` | `NEXT_PUBLIC_API_URL`, halaman admin |

## Person 1 — Core API dan Outbox

**Berkas utama**

- `services/gateway`, `services/auth`, `services/discussion`,
  `services/moderation`, `services/outbox-publisher`
- `pkg/authn`, `pkg/httpx`, `pkg/outbox`, `pkg/logx`, `pkg/server`
- `db/operational/migrations/{auth,discussion,moderation}`
- `contracts/openapi/public.v1.yaml`, `contracts/events/*.schema.json`

**Tanggung jawab**

1. Menyediakan REST `/api/v1/auth/*`, `/api/v1/discussions/*`,
   `/api/v1/comments/*`, `/api/v1/reports/*`, dan rute admin melalui Gateway.
2. Menulis event domain ke `*.outbox_events` dalam transaksi yang sama dengan
   perubahan data (pola transactional outbox).
3. Menerbitkan `trace_id`/`request_id` pada respons HTTP dan pada envelope log
   (`pkg/logx`), lalu meneruskannya ke Outbox Publisher.
4. Menjaga idempotensi outbox: satu `event_id` hanya dipublikasikan sekali.

**Kriteria selesai**

- `go build ./...`, `go vet ./...`, `go test ./...` lulus.
- Rute Gateway sesuai `contracts/openapi/public.v1.yaml`
  (`python tests/contracts/check_routes.py`).

## Person 2 — Kafka, Analytics, Audit Trail, dan Topologi 3 Node

**Berkas utama**

- `analytics/processor` — consumer `olion.domain.events.v1` dan
  `olion.system.logs.v1`, penulis `analytics.*`, health probe `:8086`
- `analytics/api` — pembaca read-only, endpoint `/api/v1/analytics/*` dan
  `/healthz`
- `analytics/tools` — `dlq_inspect.py`, `dlq_replay.py`, `trace_transaction.py`
- `db/analytics/migrations/000001_init.*`, `000002_audit_trail.*`,
  `db/analytics/roles/roles.sql`
- `infra/multi-node/*` — tiga compose file, tiga `.env.node*.example`, README
- `docs/uts-st/*` — diagram 300 DPI, dokumen UTS

**Tanggung jawab**

1. **Append-only audit trail.** Tabel `analytics.audit_trail` dengan kolom
   `audit_id`, `occurred_at`, `actor_ref`, `source_service`,
   `source_ip_or_origin`, `action`, `target_type`, `target_id`,
   `before_state`, `after_state`, `result`, `trace_id`, `request_id`.
   Penolakan `UPDATE`/`DELETE`/`TRUNCATE` dilakukan dua lapis: `REVOKE` pada
   role `analytics_writer`/`analytics_reader` dan trigger
   `reject_audit_trail_mutation()`.
2. **Traceability.** `trace_id` dan `request_id` diteruskan dari header HTTP
   ke Kafka envelope, ke `analytics.raw_events`, `analytics.audit_trail`, dan
   baris log JSON processor/API. `trace_transaction.py` memverifikasi rantai
   Gateway → Go service → Outbox → Kafka → Processor → Analytics DB.
3. **Ketahanan.** Timeout eksplisit pada HikariCP, Kafka consumer/producer,
   dan HTTP server; retry exponential backoff hanya untuk operasi idempoten;
   `/healthz` benar-benar memeriksa PostgreSQL; consumer memakai manual
   acknowledgement dan DLQ untuk pesan rusak.
4. **Topologi 3 node.** Tiga compose file yang dapat dijalankan terpisah,
   dengan kontrak antar-node hanya Kafka dan HTTP.

**Kriteria selesai**

- `mvn -B clean test` di `analytics/processor` lulus, termasuk tes
  Testcontainers yang memverifikasi penulisan audit dan penolakan mutasi.
- `mvn -B test` di `analytics/api` lulus.
- `docker compose ps` menunjukkan seluruh service `healthy`.
- Lima bukti screenshot pada laporan dapat direproduksi dengan perintah di
  `docs/uts-st/README_UTS_ST.md`.

## Person 3 — Web App dan Dashboard Admin

**Berkas utama**

- `apps/web/pages`, `apps/web/components`, `apps/web/lib`
- `apps/web/e2e/*.spec.js`
- `apps/web/Dockerfile` (ditambahkan untuk NODE 3)

**Tanggung jawab**

1. Alur bisnis lengkap di browser: registrasi, login, membuat diskusi,
   komentar, vote, dan membuka tab Analytics di dashboard admin.
2. Semua panggilan API melalui Gateway (`NEXT_PUBLIC_API_URL`), bukan langsung
   ke service internal.
3. Menampilkan data analytics (overview, aktivitas harian, moderation, log,
   pipeline error) dari endpoint `/api/v1/analytics/*`.

**Kriteria selesai**

- `npm run build` lulus.
- E2E `login -> admin analytics` lulus (job `web-e2e` di CI).

## Titik integrasi yang disepakati

| Kontrak | Pemilik | Konsumen |
| --- | --- | --- |
| `olion.domain.events.v1` (envelope + 12 event type) | Person 1 | Person 2 (processor) |
| `olion.system.logs.v1` (envelope log `pkg/logx`) | Person 1 | Person 2 (log ingest) |
| `GET /api/v1/analytics/{overview,activity/daily,moderation/daily,logs,pipeline/errors,audit-trail}` | Person 2 | Person 3 |
| `X-Trace-Id` / `X-Request-Id` | Person 1 (menghasilkan) | Person 2 (meneruskan), Person 3 (opsional mengirim) |
| `NEXT_PUBLIC_API_URL` | Person 3 | NODE 3 compose |

## Pembagian bukti pada laporan

| Screenshot | Pemilik data | Isi |
| --- | --- | --- |
| 1 | Person 2 | Status container 3 node + health check + struktur folder |
| 2 | Person 3 | Alur bisnis web sampai tab Analytics |
| 3 | Person 1 + 2 | Satu `trace_id` lintas Gateway, outbox, Kafka, processor, DB |
| 4 | Person 2 | Isi `analytics.audit_trail` dan penolakan `UPDATE`/`DELETE` |
| 5 | Person 2 | Processor dimatikan, aplikasi tetap jalan, event masuk setelah restart |
