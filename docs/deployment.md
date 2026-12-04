# Deployment (Person 1 Go backend)

## 1. Prasyarat

- Docker + Docker Compose plugin (untuk stack lokal).
- Go 1.27.4 (untuk build/test di luar kontainer).
- Secret values tidak boleh disimpan di repository. Salin `.env.example` ke
  `.env` dan isi semua variabel yang ditandai wajib.

Variabel wajib di `.env` untuk `docker compose up`:

| Variabel | Fungsi |
| --- | --- |
| `POSTGRES_PASSWORD` | Password superuser `olion_admin` |
| `AUTH_DB_PASSWORD` | Password `auth_svc` |
| `DISCUSSION_DB_PASSWORD` | Password `discussion_svc` |
| `MODERATION_DB_PASSWORD` | Password `moderation_svc` |
| `OUTBOX_DB_PASSWORD` | Password `outbox_pub` |
| `INTERNAL_API_KEY` | Kunci bersama Discussion ↔ Moderation, minimal 32 karakter |
| `JWT_PRIVATE_KEY_PEM` atau `JWT_PRIVATE_KEY_FILE` | Kunci privat RS256 untuk menandatangani access token |
| `ACTOR_REF_SECRET` atau `ACTOR_REF_SECRET_FILE` | Rahasia derivasi `actor_ref` |

Bila password mengandung karakter yang di-reserve dalam URL Postgres,
`URL-encode` terlebih dahulu. Daftar lengkap variabel opsional ada di
`.env.example`.

## 2. Stack lokal

```bash
cp .env.example .env
# isi variabel wajib di atas
docker compose up -d --build
docker compose ps
```

Urutan dependency compose:

1. `postgres` → sehat (`pg_isready`).
2. `db-bootstrap` → membuat peran dari `db/operational/roles/roles.sql`.
3. `migrate-auth` → `migrate-discussion` → `migrate-moderation`.
4. `db-seed` → hanya kategori dari `db/operational/seed/000001_categories.sql`.
5. `auth`, `discussion`, `moderation`, `outbox-publisher` → sehat via
   `HEALTHCHECK_URL`.
6. `gateway` → satu-satunya port host (default `${GATEWAY_PORT:-8080}`).

Redpanda lokal mengauto-create topic untuk development. Akses:

- API: `http://localhost:8080/api/v1/...`
- Health: `http://localhost:8080/healthz`
- Readiness: `http://localhost:8080/readyz`
- JWKS: `http://localhost:8080/.well-known/jwks.json`

`discussion:8092` **tidak** dipublish ke host. Moderation menjangkau melalui
`DISCUSSION_INTERNAL_URL=http://discussion:8092`. Gateway menolak semua
`/internal/*`, jadi jangan mencoba menjangkau API internal lewat port 8080.

Perintah berguna:

```bash
docker compose logs -f gateway auth discussion moderation outbox-publisher
docker compose exec postgres psql -U olion_admin -d olion_ops -c '\dt auth.*'
docker compose down          # data tetap di volume pgdata/redpanda-data
docker compose down -v       # menghapus data (hati-hati)
```

## 3. Build manual

Tiap service memiliki Dockerfile distroless non-root dengan probe mandiri
(`/usr/local/bin/healthcheck`), dibangun dari context repository root:

```bash
docker build -f services/gateway/Dockerfile -t olion-gateway:dev .
docker build -f services/auth/Dockerfile -t olion-auth:dev .
docker build -f services/discussion/Dockerfile -t olion-discussion:dev .
docker build -f services/moderation/Dockerfile -t olion-moderation:dev .
docker build -f services/outbox-publisher/Dockerfile -t olion-outbox-publisher:dev .
```

Atau langsung dengan Go:

```bash
go build ./services/gateway
go build ./services/auth
go build ./services/discussion
go build ./services/moderation
go build ./services/outbox-publisher
```

## 4. Konfigurasi penting

| Variabel | Default | Catatan |
| --- | --- | --- |
| `APP_ENV` / `ENVIRONMENT` | — | `development` mengubah `REFRESH_COOKIE_SECURE` menjadi false |
| `GATEWAY_HTTP_ADDR` | `:8080` | Port publik |
| `AUTH_URL` / `DISCUSSION_URL` / `MODERATION_URL` | `http://auth:8081`, `http://discussion:8082`, `http://moderation:8083` | Upstream gateway |
| `ANALYTICS_URL` | kosong | Bila kosong, rute Analytics menjawab 503 |
| `AUTH_JWKS_URL` | `http://auth:8081/.well-known/jwks.json` | Dipakai gateway, discussion, moderation |
| `JWT_ISSUER` / `JWT_AUDIENCE` / `JWT_KEY_ID` | `olion-auth` / `olion-api` / `olion-2026-11` | Harus konsisten lintas service |
| `JWT_ACCESS_TTL` / `REFRESH_TTL` | `15m` / `168h` | Access/refresh token |
| `PSEUDONYM_COOLDOWN` | `720h` | 30 hari |
| `REFRESH_COOKIE_*` | `olion_rt`, `/api/v1/auth`, `false` | Cookie refresh |
| `MAIL_TRANSPORT` / `SMTP_*` / `APP_BASE_URL` | `file` / kosong / `http://localhost:3000` | Production sebaiknya SMTP |
| `CORS_ALLOWED_ORIGINS` | `http://localhost:3000` | Daftar origin yang diizinkan gateway |
| `TRUST_PROXY` | `false` | Aktifkan hanya bila ada proxy terpercaya |
| `PROXY_TIMEOUT` | `15s` | Timeout gateway → upstream |
| `RATE_*` | lihat `.env.example` | Lima bucket: auth, email, write, search, read |
| `*_DATABASE_URL`, `*_DB_MAX_CONNS` | — | DSN dan pool per service |
| `DISCUSSION_INTERNAL_ADDR` | `:8092` | Listener internal, jangan dipublish |
| `DISCUSSION_TIMEOUT` | `5s` | Timeout internal call Moderation → Discussion |
| `KAFKA_BROKERS` | `redpanda:9092` | Broker Kafka |
| `KAFKA_TOPIC` | `olion.domain.events.v1` | Topic event domain |
| `KAFKA_LOG_TOPIC` | `olion.system.logs.v1` | Topic log |
| `OUTBOX_*` | lihat `.env.example` | Batch 100, poll 200 ms, backoff 200 ms–30 s |

## 5. Produksi

1. **Jalankan migrasi secara eksplisit** dengan urutan auth → discussion →
   moderation. Jangan menjalankan `db-seed` di produksi (khusus kategori lokal).
2. **Buat topic lebih dulu.** Auto-create dimatikan di produksi. Ikuti
   `contracts/kafka/topics.yaml`: 3 partisi untuk event dan log, 1 untuk DLQ;
   replication factor 3 dan `min.insync.replicas=2` bila penyedia mengizinkan.
3. **Siapkan ACL.** Hanya `outbox-publisher` yang WRITE ke
   `olion.domain.events.v1`; semua service WRITE ke log; `analytics-processor`
   READ keduanya dan WRITE ke kedua DLQ.
4. **Kunci dan rahasia** harus berasal dari secret manager. Jangan menaruh
   kunci privat JWT atau `INTERNAL_API_KEY` di image/env file ter-commit.
5. **TLS + autentikasi** di broker dan di edge. Gateway mengelola CORS dan
   header keamanan; upstream tidak boleh menggantinya.
6. **Jangan ekspos `:8092`** dan jangan meneruskan `X-Internal-Key` dari luar.
7. `ANALYTICS_URL` boleh dikosongkan sampai Person 2 siap; respons akan 503
   `UPSTREAM_UNAVAILABLE`, bukan data rekaan.
8. Pantau `/readyz` tiap service, lag konsumen, dan `publish_attempts` pada
   tabel outbox.

## 6. Verifikasi dasar

```bash
curl -fsS http://localhost:8080/healthz
curl -fsS http://localhost:8080/readyz
curl -fsS http://localhost:8080/.well-known/jwks.json
curl -fsS http://localhost:8080/api/v1/categories
curl -sS -o /dev/null -w '%{http_code}\n' http://localhost:8080/internal/v1/content/DISCUSSION/x
# expected: 404 dengan envelope NOT_FOUND
```

Kontrak dapat divalidasi ulang dengan `pyyaml`, `jsonschema`, dan
`openapi-spec-validator` terhadap file di `contracts/`. Perintah dan hasil
validation yang benar-benar dijalankan dicatat di `docs/testing-report.md`
oleh pemilik dokumen tersebut.

## 7. Rollback

Stack lokal dapat dihentikan dengan `docker compose down`; volume tetap ada.
Untuk kembali ke backend Node lama, pakai artefak di `legacy/backend-node`
dan skema Prisma yang sesuai — tetapi **tidak ada prosedur rollback produksi
yang dijalankan atau dijamin oleh dokumen ini**. Rencana cutover dan backfill
ada di `docs/migration-assessment.md`.
