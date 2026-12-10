# OLION — Anonymous Discussion Platform

![Olion Logo](images/olion.png)

Backend Core Phase 0 ditulis dalam **Go** dan berjalan di balik satu API
Gateway. Frontend berada di `apps/web` (Person 3); backend Node lama
diarsipkan di `legacy/backend-node`.

## Status

| Komponen | Pemilik | Status |
| --- | --- | --- |
| Gateway, Auth, Discussion, Moderation, outbox-publisher | Person 1 | Implementasi Go |
| Kontrak OpenAPI/JSON Schema/Kafka | Person 1 | Tersedia di `contracts/` |
| Analytics processor & API | Person 2 | Pending (rute sudah terdaftar, service belum ada) |
| Frontend `apps/web` | Person 3 | Di luar cakupan backend ini |

## Mulai cepat (lokal)

```bash
cp .env.example .env
# isi POSTGRES_PASSWORD, *_DB_PASSWORD, INTERNAL_API_KEY,
# JWT_PRIVATE_KEY_PEM / JWT_PRIVATE_KEY_FILE, ACTOR_REF_SECRET
docker compose up -d --build
curl -fsS http://localhost:8080/healthz
curl -fsS http://localhost:8080/readyz
```

Hanya gateway yang diekspos ke host (default `http://localhost:8080`).
Layanan lain berada di jaringan Docker privat. API internal Discussion
(`:8092`) **tidak** dirutekan melalui gateway.

## Peta repository

```
services/
  gateway/            # entry point publik: CORS, RBAC, rate limit, proxy
  auth/               # akun, pseudonym, JWT/JWKS, refresh token
  discussion/         # kategori, diskusi, komentar, vote + listener internal
  moderation/         # laporan, aksi, resolusi (memanggil API internal)
  outbox-publisher/   # satu-satunya producer olion.domain.events.v1
pkg/                  # authn, httpx (envelope/error/paginasi), outbox, logx, server
db/operational/       # peran, migrasi, seed kategori
contracts/
  openapi/public.v1.yaml
  openapi/internal.v1.yaml
  events/*.schema.json
  kafka/topics.yaml
docs/
  architecture.md
  migration-assessment.md
  deployment.md
  testing-report.md   # bukti PASS/FAIL aktual, bukan klaim deployment
tests/database/       # tes migrasi/permission/outbox
```

## Kontrak API

- Publik: `contracts/openapi/public.v1.yaml` — rute yang benar-benar
  terdaftar di gateway, termasuk JWKS dan health/readiness. Enam rute
  Analytics ditandai `x-contract-owner: person-2` / `x-status: pending`.
- Internal: `contracts/openapi/internal.v1.yaml` — tepat dua endpoint
  Discussion yang dipakai Moderation, diamankan `X-Internal-Key`.
- Event: `contracts/events/envelope.schema.json` dan
  `domain-events.schema.json` (12 tipe dari `outbox.Build`).
- Kafka: `contracts/kafka/topics.yaml` (4 topic Phase 0).

Semua respons sukses memakai `{"data":...,"meta":{...}}`; kegagalan memakai
`{"error":{...}}` dengan kode tetap dan pesan berbahasa Indonesia. Header
korelasi: `X-Request-Id`, `X-Trace-Id`, `Traceparent`.

## Dokumentasi

- [Arsitektur](docs/architecture.md)
- [Penilaian migrasi](docs/migration-assessment.md)
- [Deployment](docs/deployment.md)
- [Laporan pengujian](docs/testing-report.md)

## Pengujian

```bash
# Go: gofmt, build, vet, unit + integration (wajib semua TEST_*_DATABASE_URL)
docker run --rm --network olion-net \
  -v "$PWD":/src -v olion-gomod:/go/pkg/mod -v olion-gocache:/root/.cache/go-build \
  -w /src golang:1.27.4-alpine sh tests/run-all.sh

Sebelum perintah Go, ekspor lima DSN pengujian (`TEST_ADMIN_DATABASE_URL`,
`TEST_AUTH_DATABASE_URL`, `TEST_DISCUSSION_DATABASE_URL`,
`TEST_MODERATION_DATABASE_URL`, dan `TEST_OUTBOX_DATABASE_URL`) ke database
pengujian yang terisolasi. Skrip sengaja gagal bila salah satunya tidak tersedia.

# Kontrak, route, dan .env.example
python -m pip install -r tests/contracts/requirements.txt
python tests/contracts/validate_contracts.py
python tests/contracts/check_routes.py
python tests/contracts/check_env.py
```

Hasil aktual dan batasannya ada di [docs/testing-report.md](docs/testing-report.md).

> Migrasi produksi **tidak dijalankan** dalam pekerjaan ini. Tidak ada akun
> demo yang boleh digunakan atau di-seed di production.

## Data Platform (UTS Data Engineering)

Dokumentasi pipeline data (Kafka ingestion, Medallion Bronze/Silver/Gold, Airflow, DQ, DWH, Dashboard, ML) ada di:
- [data-platform/README.md](data-platform/README.md)
