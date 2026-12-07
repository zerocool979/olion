# OLION Person 1 — Laporan Pengujian

Tanggal: 2026-11-30  
Cakupan: Go API Gateway, Auth, Discussion, Moderation, outbox-publisher,
migrasi/role PostgreSQL, kontrak, dan artefak lokal CI/Docker.  
Tidak termasuk: Person 2 (analytics Java) dan Person 3 (Next.js).

Status akhir: **PASS** untuk semua pemeriksaan yang benar-benar dijalankan dan
dicantumkan di bawah. Keterbatasan yang tidak diuji dicantumkan secara eksplisit
di bagian [Batasan](#batasan-dan-hal-yang-tidak-dilakukan).

## Ringkasan hasil

| Pemeriksaan | Hasil | Bukti |
| --- | --- | --- |
| `gofmt`, `go build ./...`, `go vet ./...` | PASS | `tests/run-all.sh` di `golang:1.24-alpine` |
| Unit test (`go test -count=1 ./...`) | PASS | semua paket `ok` / tanpa test |
| Integration test (`go test -tags=integration -count=1 ./...`) | PASS | semua paket `ok` / tanpa test |
| Isolasi role PostgreSQL & `REVOKE ALL FROM PUBLIC` | PASS | `tests/database/permissions_test.go` |
| Atomicitas outbox-transaksi | PASS | `tests/database/outbox_transaction_test.go` |
| Kompatibilitas hash bcryptjs 2.4.3 | PASS | `services/auth/bcrypt_compat_test.go` |
| Migrasi `up` → `down 1` → `up` (golang-migrate v4.18.3) | PASS | DB `olion_migrate_test` |
| Validasi OpenAPI/JSON Schema/local `$ref` | PASS | `tests/contracts/validate_contracts.py` |
| Sinkronisasi route ↔ OpenAPI | PASS | 43/43 publik, 2/2 internal |
| Sinkronisasi key konfigurasi ↔ `.env.example` | PASS | 63 key ditemukan, tidak ada yang hilang |
| Docker Compose config / Docker build / CI YAML | PASS | `config --quiet`, gateway image build, buildx checks, `yaml.safe_load` |

## Perintah utama

Go dijalankan lewat Docker karena Go natif diblokir Smart App Control di mesin
ini. Volume `olion-gomod` dan `olion-gocache` dipakai agar modul dan build cache
bertahan antar proses.

```powershell
docker run --rm --network olion-net `
  -v C:\Users\denve\olion:/src `
  -v olion-gomod:/go/pkg/mod `
  -v olion-gocache:/root/.cache/go-build `
  -e TEST_ADMIN_DATABASE_URL='postgres://postgres:postgres@olion-postgres:5432/olion_ops?sslmode=disable' `
  -e TEST_AUTH_DATABASE_URL='postgres://auth_svc:authpass@olion-postgres:5432/olion_ops?sslmode=disable' `
  -e TEST_DISCUSSION_DATABASE_URL='postgres://discussion_svc:discpass@olion-postgres:5432/olion_ops?sslmode=disable' `
  -e TEST_MODERATION_DATABASE_URL='postgres://moderation_svc:modpass@olion-postgres:5432/olion_ops?sslmode=disable' `
  -e TEST_OUTBOX_DATABASE_URL='postgres://outbox_pub:outboxpass@olion-postgres:5432/olion_ops?sslmode=disable' `
  -w /src golang:1.24-alpine sh tests/run-all.sh
```

Hasil akhir: `PASS: all Go checks completed`. `tests/run-all.sh` menjalankan,
berurutan:

1. `gofmt -l pkg services tests` harus kosong;
2. `go build ./...`;
3. `go vet ./...`;
4. `go test -count=1 ./...`;
5. `go test -tags=integration -count=1 ./...`.

Paket yang diuji meliputi `pkg/authn`, `pkg/httpx`, `pkg/outbox`,
`services/auth`, `services/gateway`, `services/discussion`,
`services/moderation`, `services/outbox-publisher`, dan `tests/database`.

## Detail pengujian

### Auth

`services/auth/integration_test.go` dan `services/auth/bcrypt_compat_test.go`
mencakup:

- registrasi → verifikasi email → login;
- JWT RS256 15 menit dan JWKS;
- refresh cookie `olion_rt` berputar pada setiap refresh, cookie lama menyebabkan
  pencabutan token keluarga dan ditolak (401);
- logout mencabut refresh token;
- `GET /api/v1/users/me`, profil, pseudonim, ketersediaan handle;
- cooldown pseudonim menghasilkan 409 `PSEUDONYM_COOLDOWN` dengan detail;
- validasi handle menghasilkan 422 `VALIDATION_FAILED`;
- hash bcryptjs 2.4.3 cost 10 dan cost 12 (termasuk sandi Unicode) dapat
  diverifikasi oleh `golang.org/x/crypto/bcrypt`.

Hash bcryptjs dibuat dengan:

```powershell
$env:NODE_PATH='C:\Users\denve\AppData\Local\Temp\opencode\bcryptjs-check\node_modules'
node -e "const b=require('bcryptjs'); console.log(b.hashSync('Password123!',12))"
```

Hasil: `ok github.com/zerocool979/olion/services/auth` untuk unit dan integrasi.

### Discussion

`services/discussion/integration_test.go` mencakup:

- CRUD kategori/diskusi, pencarian, cursor pagination, dan visibilitas;
- komentar tingkat 1, balasan tingkat 2, dan perataan balasan tingkat 3 ke
  induk tingkat 1;
- kepemilikan komentar (pembaruan oleh pengguna lain ditolak 403);
- vote deterministik (UUID v5), retraction, dan idempotensi;
- konten tersembunyi tidak membocorkan isi kepada pengguna biasa;
- dua endpoint internal dengan `X-Internal-Key`;
- penulisan `comment.created`, `vote.cast`, dan event lainnya ke outbox dalam
  transaksi yang sama.

Hasil: `ok github.com/zerocool979/olion/services/discussion`.

### Moderation

`services/moderation/integration_test.go` mencakup:

- laporan dengan reason code valid dan invalid;
- queue/detail hanya untuk MODERATOR/ADMIN, USER ditolak;
- hide/unhide memanggil Discussion internal REST terlebih dahulu; audit hanya
  ditulis setelah PUT berhasil;
- resolve/dismiss laporan;
- idempotensi `action_id` (body) / `Idempotency-Key` (header): replay
  mengembalikan aksi yang sama dengan HTTP 201 tanpa baris audit/event kedua;
  reuse untuk aksi berbeda menghasilkan 409 `CONFLICT`;
- constraint unik DB tetap berlaku sebagai pertahanan kedua.

Hasil: `ok github.com/zerocool979/olion/services/moderation`.
Sebelum perbaikan, `TestModerationIntegrationActionIdempotencyByActionID`
gagal karena dua baris audit dan dua event dibuat. Perbaikan ada di
`services/moderation/service.go` dan `handlers.go`.

### Outbox publisher

`services/outbox-publisher/integration_test.go` memakai `pgxStore` sungguhan
dengan role `outbox_pub` dan `Producer` palsu. Diuji:

- klaim/publish baris di ketiga schema (`auth`, `discussion`, `moderation`);
- `topic`, key `aggregate_id`, dan header wajib yang diterima producer;
- `published_at`, `publish_attempts`, dan `last_error` saat producer gagal;
- retry/backoff;
- `outbox_pub` tidak dapat `SELECT` tabel domain (SQLSTATE 42501).

Hasil: `ok github.com/zerocool979/olion/services/outbox-publisher`.
Sebelum perbaikan, klaim selalu gagal dengan
`can't scan into dest[12] (col: pg_advisory_xact_lock): strconv.ParseInt: parsing "": invalid syntax`.
`pg_advisory_xact_lock()` bertipe `void` dan tidak bisa di-scan ke `int64`.
Perbaikan memindahkan lock ke klausa `WHERE` dan menghapus kolom dari `SELECT`.

### Gateway

`services/gateway/gateway_test.go` menguji routing ke service, CORS, penolakan
rute internal, RBAC lebih awal di gateway, dan rate limit dengan `Retry-After`.
Rute analytics tetap terdaftar tetapi mengembalikan 503
`UPSTREAM_UNAVAILABLE` bila `ANALYTICS_URL` belum disetel.

### Database

`tests/database/permissions_test.go` membuktikan:

- `auth_svc`, `discussion_svc`, dan `moderation_svc` hanya bisa membaca schema
  miliknya sendiri;
- `outbox_pub` hanya bisa menyentuh tiga kolom yang diizinkan pada ketiga
  tabel outbox dan tidak bisa menghapus/ mengubah payload;
- `PUBLIC` tidak memiliki `USAGE` pada ketiga schema.

`tests/database/outbox_transaction_test.go` membuktikan baris outbox ikut
rollback ketika transaksi domain gagal dan ikut commit ketika transaksi
berhasil.

### Migrasi

`golang-migrate` v4.18.3 dipasang dengan `-tags postgres` karena binary default
tidak menyertakan driver PostgreSQL:

```powershell
docker run --rm -v olion-gomod:/go/pkg/mod -v olion-gocache:/root/.cache/go-build `
  -v olion-bin:/out -w /tmp -e GOBIN=/out `
  golang:1.24-alpine go install -tags postgres `
  github.com/golang-migrate/migrate/v4/cmd/migrate@v4.18.3
```

Migrasi dijalankan sebagai owner/admin, bukan role layanan, dengan tabel
terpisah per schema (`auth_schema_migrations`, `discussion_schema_migrations`,
`moderation_schema_migrations`) pada DB `olion_migrate_test`:

```text
auth: migrate up      -> 1/u init (173.191907ms)
discussion: migrate up -> 1/u init (197.893516ms)
moderation: migrate up -> 1/u init (116.908929ms)
PASS: golang-migrate up untuk auth, discussion, moderation

auth: migrate down    -> 1/d init (53.650766ms)
discussion: migrate down -> 1/d init (67.279307ms)
moderation: migrate down -> 1/d init (50.96879ms)
PASS: golang-migrate down untuk auth, discussion, moderation
```

`up` dijalankan lagi setelah `down` dan PASS. `roles.sql` juga diterapkan ke DB
isolasi tersebut sebelum migrasi.

### Kontrak

Validator disimpan di `tests/contracts/` dan dijalankan di
`python:3.12-alpine` dengan `tests/contracts/requirements.txt`:

```bash
python -m pip install -r tests/contracts/requirements.txt
python tests/contracts/validate_contracts.py
python tests/contracts/check_routes.py
python tests/contracts/check_env.py
```

Hasil:

```text
YAML PARSE OK: kafka/topics.yaml (dict)
YAML PARSE OK: openapi/internal.v1.yaml (dict)
YAML PARSE OK: openapi/public.v1.yaml (dict)
JSON SCHEMA META OK: events/domain-events.schema.json
JSON SCHEMA META OK: events/envelope.schema.json
LOCAL $REF REGISTRY OK: domain-events.schema.json (id=domain-events.schema.json)
LOCAL $REF REGISTRY OK: envelope.schema.json (id=envelope.schema.json)
OPENAPI VALID: openapi/internal.v1.yaml
OPENAPI VALID: openapi/public.v1.yaml
ALL CONTRACT VALIDATIONS PASSED

registered public routes: 43
documented public operations: 43
MISSING FROM SPEC: none
EXTRA IN SPEC: none
INTERNAL MATCH: True
ROUTE/CONTRACT SYNC PASSED

config keys found: 63
.env.example keys: 78
MISSING IN .env.example: none
UNCLASSIFIED EXTRA: none
ENV EXAMPLE SYNC PASSED
```

## Kegagalan yang ditemukan dan diperbaiki

| Gejala | Penyebab | Perbaikan | Verifikasi |
| --- | --- | --- | --- |
| `column "sort_order" does not exist` di seed test | test mengira ada kolom urutan | query test memakai `slug` | integration Discussion PASS |
| `top-level comment depth/parent = 1/<nil>` | ekspektasi test memakai 0-based depth | test disesuaikan ke kontrak 1-based | integration Discussion PASS |
| `cannot scan NULL into *bool` pada `deleted_at` | `timestamptz` di-scan ke bool | query memakai `deleted_at IS NOT NULL` | integration Discussion PASS |
| `hidden_at ... expression is of type text` | parameter `time.Time` tidak di-cast | `$4::timestamptz` | integration Discussion PASS |
| outbox claim gagal scan `pg_advisory_xact_lock` | tipe `void` di-scan ke `int64` | lock dipindah ke `WHERE ... IS NOT NULL` | integration publisher PASS |
| replay aksi moderation membuat 2 audit/2 event | tidak ada `action_id` di API | `action_id` / `Idempotency-Key`, cek existing, handling unique violation | integration Moderation PASS |
| `unknown driver postgres` pada golang-migrate | binary dibangun tanpa tag | `go install -tags postgres ...` | up/down/up PASS |
| `permission denied for schema public` saat migrate | role layanan tidak boleh membuat tabel migrasi | migrasi memakai admin + tabel per schema | up/down/up PASS |
| migrate `down` menanyakan konfirmasi | perintah `down` tanpa batas | `down 1` | down PASS |

## Infrastruktur Docker/CI

Artefak yang dibuat: lima Dockerfile (gateway, auth, discussion, moderation,
outbox-publisher), `docker-compose.yml`, `.dockerignore`, `.gitignore`, dan
`.github/workflows/ci.yml`. Semua image memakai builder `golang:1.24-alpine`,
`CGO_ENABLED=0`, runtime `gcr.io/distroless/static-debian12:nonroot`, serta
probe healthcheck berupa binary Go kecil (tanpa curl/wget di image final).

Validasi lokal:

```powershell
docker compose --env-file <temp>/olion-compose-ci.env -f docker-compose.yml config --quiet
docker build --progress=plain -f services/gateway/Dockerfile -t olion-gateway:verify .
docker buildx build --check -f services/auth/Dockerfile .
docker buildx build --check -f services/discussion/Dockerfile .
docker buildx build --check -f services/moderation/Dockerfile .
docker buildx build --check -f services/outbox-publisher/Dockerfile .
```

Hasil:

- `docker compose config --quiet`: exit 0, tanpa output, memakai nilai
  placeholder bukan secret.
- Build gateway: `naming to docker.io/library/olion-gateway:verify done`.
  `docker image inspect olion-gateway:verify` menghasilkan
  `65532:65532 | ["CMD","/usr/local/bin/healthcheck"] | {"8080/tcp":{}}`.
- Empat Dockerfile lain: `Check complete, no warnings found.` untuk setiap
  `docker buildx build --check`.
- `yaml.safe_load('.github/workflows/ci.yml')`: PASS.
- `go install -tags postgres github.com/golang-migrate/migrate/v4/cmd/migrate@v4.18.3`:
  PASS; query versi migrasi pada PostgreSQL lokal mengembalikan `1`, tanpa
  `unknown driver postgres`.
- Stack lokal dibersihkan dengan `docker compose ... down -v --remove-orphans`
  (PASS); tidak ada image yang di-push ke registry.

Compose hanya mempublikasikan `${GATEWAY_PORT:-8080}:8080` ke host. Port
internal Discussion `8092` hanya berada di `expose` jaringan Docker dan tidak
dirutekan gateway. Migration/role/seed berjalan sebagai service one-shot sebelum
service Go. Redpanda dipakai hanya sebagai broker lokal; nama topic tidak diubah.

CI memiliki tiga job: `go-checks` (gofmt/build/vet/test), `integration`
(PostgreSQL + roles + migrate up/down/up + seed + tagged tests), dan
`contracts / compose config` (validator di `tests/contracts/` + compose config).
Tidak ada klaim `golangci-lint`: workflow hanya memakai `go vet` sebagai static
check dan menyatakan demikian di komentar.

> Catatan lingkungan: saat verifikasi akhir, `olion-postgres` sempat dalam
> keadaan `Exited (255)` sehingga container uji gagal resolving
> `olion-postgres` (`no such host`). Ini bukan kegagalan kode; container
> di-start kembali, `pg_isready` PASS, dan `tests/run-all.sh` lalu PASS penuh.

## Batasan dan hal yang tidak dilakukan

- **Kafka sungguhan tidak dijalankan.** Perilaku producer diverifikasi dengan
  `Producer` palsu dan konfigurasi franz-go (`acks=all`, lz4, linger 20ms,
  timeout 120s, header wajib). Tidak ada klaim integrasi broker produksi.
- **Deployment produksi tidak dilakukan.** Artefak bersifat lokal/test saja.
- **GitHub push/gh tidak tersedia.** Tidak ada `gh`, kredensial, atau remote
  terautentikasi; perubahan tetap berada di branch `feat/person1-backend` dan
  belum di-commit/di-push. Workflow CI belum dijalankan di GitHub Actions;
  yang diverifikasi adalah YAML workflow, validator lokal, dan compose config.
- **Go natif diblokir Smart App Control.** Semua perintah Go dijalankan di
  container `golang:1.24-alpine`.
- Docker Desktop sesekali berhenti; perlu di-restart sebelum menjalankan container:

  ```powershell
  Start-Process -FilePath 'C:\Users\denve\AppData\Local\Programs\Docker Desktop.exe' -WindowStyle Hidden
  ```

- Person 2 dan Person 3 berada di luar cakupan. Rute analytics sengaja
  mengembalikan 503 sampai `ANALYTICS_URL` tersedia; `apps/web/` dan
  `legacy/backend-node/` tidak diubah.
- Satu PostgreSQL dipakai untuk pengujian dengan tiga schema. Tidak ada
  cross-schema FK/grant, dan `REVOKE ALL FROM PUBLIC` diuji.

---

## Sesi eksekusi master prompt (2026-12-02, workspace AE)

### Yang diimplementasikan pada sesi ini

- **Person 2 / Analytics DB**: `db/analytics/migrations/000001_init.{up,down}.sql`, `db/analytics/roles/roles.sql`, `db/analytics/migrate.sh`. Tabel: `raw_events`, `processed_events`, `daily_activity_metrics`, `moderation_metrics`, `application_logs`, `pipeline_errors`.
- **Person 2 / Kafka infra**: `infra/kafka/topics.sh`, `infra/kafka/README.md`, service `kafka-init` di compose.
- **Person 2 / Analytics Processor (Java 21, Spring Boot)**: `analytics/processor/*` dengan Kafka consumer domain+log, validasi JSON Schema envelope+domain, dedup `raw_events.event_id` ON CONFLICT DO NOTHING, transform ke `processed_events`, agregasi harian, pencatatan `pipeline_errors`, DLQ publisher.
- **Person 2 / Analytics API (Java 21, Spring Boot, read-only)**: `analytics/api/*` dengan endpoint `/api/v1/analytics/overview`, `/activity/daily`, `/moderation/daily`, `/pipeline/errors`, `/logs`.
- **Compose/env**: `docker-compose.yml` diperluas dengan `analytics-postgres`, `analytics-migrate`, `analytics-processor`, `analytics-api`, `kafka-init`; gateway default `ANALYTICS_URL=http://analytics-api:8084`. `.env.example` diperluas dengan variabel analytics.
- **Person 3 / Frontend integration**: `apps/web/lib/api.js` diubah ke gateway base URL (`NEXT_PUBLIC_API_URL` default `http://localhost:8080/api/v1`), `withCredentials`, in-memory access token, unwrap envelope, refresh retry pada 401. `AuthContext.js` memakai refresh cookie flow, tidak lagi menyimpan token di localStorage. `lib/auth.js`, `guest/login.js`, `guest/register.js` disesuaikan ke `access_token`.
- **Person 3 / Analytics dashboard**: tab Analytics ditambahkan ke `apps/web/pages/admin/dashboard.js`, mengambil data nyata dari Analytics API melalui gateway; menampilkan loading/error/empty states.

### Verifikasi yang dijalankan

| Pemeriksaan | Hasil | Bukti |
|---|---|---|
| `docker compose --env-file <temp> config --quiet` | PASS | exit 0 |
| `go build ./...` (golang:1.24-alpine, volume mod/cache) | PASS | no output / exit 0 |
| `go test -count=1 ./...` (golang:1.24-alpine) | PASS | pkg/authn, pkg/httpx, pkg/outbox, services/auth, services/gateway, services/outbox-publisher ok |
| `mvn -q -DskipTests package` analytics-processor (maven:3.9-eclipse-temurin-21) | PASS | `analytics-processor-0.1.0.jar` (37860841 bytes) |
| `mvn -q -DskipTests package` analytics-api (maven:3.9-eclipse-temurin-21) | PASS | `analytics-api-0.1.0.jar` built |

### Batasan / belum diverifikasi

- **Kafka E2E nyata belum dijalankan**: tidak ada tes produce->consume->analytics DB->dashboard end-to-end terhadap broker berjalan.
- **Java unit/integration tests belum ditulis/dijalankan**.
- **Frontend build/E2E belum dijalankan** pada sesi ini.
- **Migrasi analytics DB belum dijalankan terhadap database nyata** di sesi ini (hanya SQL/compose disiapkan).
- **Deployment cloud tidak dilakukan** (tidak ada kredensial/approval). Tidak ada klaim production.
- **Non-core features belum diimplementasikan**: AI moderation, LIA chatbot, real-time chat, WebRTC, recommendation engine, follow, bookmark, badge - ditandai sebagai belum selesai/butuh scope & persetujuan terpisah.
- **Seluruh halaman legacy frontend belum dimigrasikan** ke kontrak gateway baru; perubahan difokuskan pada API client/auth/analytics dashboard.
- **GitHub push tidak dilakukan** (tidak ada gh/kredensial/remote auth).

---

## Sesi lanjutan eksekusi/validasi (2026-12-02, workspace AE, branch `feat/person1-backend`)

### Perubahan kode sesi ini

| File | Perubahan | Alasan |
|---|---|---|
| `pkg/config/config.go` | Normalisasi literal `\n` pada `ReadFileOrEnv` | Env-file PEM/secret dengan `\n` literal menyebabkan startup auth gagal. |
| `analytics/processor/src/main/java/com/olion/analytics/processor/EventSchemaValidator.java` | Normalisasi `$id` relatif ke absolut; `schemaLoaders(...schemas...)` | `InvalidSchemaException` / `Illegal character in scheme name` saat validasi event. |
| `analytics/processor/Dockerfile` | `eclipse-temurin:21-jre-alpine` -> `eclipse-temurin:21-jre` | Snappy native lib gagal di musl (`ld-linux-x86-64.so.2`). |
| `analytics/api/src/main/java/com/olion/analytics/api/ApiResponse.java` | `page()` pakai `HashMap` mutable | 500 `UnsupportedOperationException` pada `/analytics/pipeline/errors` dan `/analytics/logs`. |
| `analytics/api/Dockerfile` | Base image debian JRE | Konsistensi runtime; rebuild terverifikasi. |
| `services/moderation/service.go` | Idempotency `action_id`: payload berbeda -> 409 `CONFLICT`; replay payload sama -> 201 original | Mencegah reuse `action_id` untuk aksi berbeda. |

### Hasil verifikasi yang dijalankan

| Pemeriksaan | Status | Bukti |
|---|---|---|
| `docker compose --env-file $env:TEMP\olion-e2e.env config --quiet` | PASS | exit 0. |
| `go build ./...` | PASS | exit 0. |
| `go vet ./...` | PASS | exit 0. |
| `go test -count=1 ./...` (host Windows) | BLOCKED (env) | Windows Application Control memblokir `go tool asm` / test binary; bukan kegagalan kode. |
| `go test -count=1 ./...` (docker `golang:1.24-alpine`, `CGO_ENABLED=0`) | PASS | pkg/authn, pkg/httpx, pkg/outbox, services/auth, services/gateway, services/outbox-publisher `ok`; paket tanpa test ditandai `[no test files]`. |
| `go test -tags=integration -count=1 ./services/auth ./services/discussion ./services/moderation ./services/outbox-publisher` (docker network `olion-local_olion`, DSN compose) | PASS | auth ok, discussion ok, moderation ok, outbox-publisher ok. |
| `apps/web` `npm install --no-audit --no-fund` | PASS | dependencies terpasang. |
| `apps/web` `npm run build` | PASS | Next.js 15.5.29, 44 halaman static. |
| Java unit tests analytics-processor | PASS | `EventSchemaValidatorTest` 4/4, `EventProcessingServiceTest` 4/4 (docker `maven:3.9-eclipse-temurin-21`). |
| Java unit tests analytics-api | PASS | `ApiResponseTest` 2/2. |
| Java Testcontainers integration test (ditambahkan) | BLOCKED (env) / COMPILE PASS | `AnalyticsPipelineIntegrationTest` ditambahkan (Postgres+Kafka Testcontainers, valid/invalid/duplicate/DLQ/idempotency). `mvn -Dtest=AnalyticsPipelineIntegrationTest test` di container `maven:3.9-eclipse-temurin-21` dengan docker socket mount: kompilasi lulus, tetapi 4 test **SKIPPED** karena Testcontainers tidak menemukan Docker environment valid di Docker Desktop Windows (`docker-machine not found`, BadRequestException npipe label). Bukan kegagalan logika test; env Docker-in-Docker Windows. |
| Analytics pipeline integration smoke (compose) | PASS | `tests/analytics-pipeline-integration.ps1` dijalankan 2026-12-02: valid event processed, duplicate event_id not double stored/counted, invalid event creates pipeline error, DLQ has message, consumer group described. |
| Frontend API contract smoke | PASS | `tests/frontend-api-contract.mjs` dijalankan 2026-12-02 melawan gateway live (proxy 18080): login 200 + access_token + request_id, categories 200, discussions list 200, create discussion 201, analytics overview/activity/moderation/pipeline-errors/logs 200 dengan shape data terverifikasi. |
| Compose up/build analytics-processor (debian) | PASS | image rebuilt; container healthy/running; consumer joined, `TOTAL-LAG 0`. |
| Compose up/build analytics-api (debian) | PASS | image rebuilt; gateway smoke `/api/v1/analytics/overview|pipeline/errors|logs` = 200. |

### Bukti E2E integrasi (Gateway/API, docker network)

Rantai: **Discussion Service → Outbox → Kafka/Publisher → Java Processor → Analytics PostgreSQL → Analytics API → Gateway**.

- Register 201, verify email 200, login 200, create discussion 201, comment 201, vote 200, report 201, moderation HIDE 201.
- `discussion.outbox_events` berisi `discussion.created`, `comment.created`, `vote.cast` dengan `published_at` terisi.
- `moderation.outbox_events` berisi `report.submitted`, `moderation.action_recorded` dengan `published_at` terisi.
- `processed_events` berisi event domain termasuk `discussion.created`, `comment.created`, `vote.cast`, `report.submitted`, `moderation.action_recorded`, `user.registered`, `user.login_succeeded`.
- Analytics API via gateway (ADMIN): `/overview` 200, `/activity/daily` 200, `/moderation/daily` 200, `/pipeline/errors` 200, `/logs` 200.
- Dashboard live `apps/web` (Playwright, login admin, tab Analytics): menampilkan metrik aktual (`Pengguna Baru 2, Diskusi Baru 4, Komentar Baru 4, Vote 3, Laporan 1, Pipeline Error 8`) dan tabel aktivitas/moderasi harian. Screenshot: `docs/evidence-admin-analytics-dashboard.png`.

### Fault injection / recovery

| Skenario | Status | Bukti |
|---|---|---|
| Invalid event Kafka | PASS | `not-a-json-event` diproduce ke `olion.domain.events.v1`; `pipeline_errors` naik 7→8; processor tetap up. |
| Duplicate event (`event_id` sama) | PASS | Event `01a23461-4342-7c67-9aa7-083756b8e400` dipublish ulang; `processed_events` total 13, count untuk event_id itu tetap 1. |
| Kafka unavailable saat create discussion | PASS | Redpanda stop; `POST /discussions` 201; outbox row `published_at NULL`; setelah redpanda start, `published_at` terisi. |
| Consumer restart / snappy crash recovery | PASS | Processor crash snappy musl; Dockerfile diperbaiki ke debian; rebuild/restart; stuck event `01a23464-a96a-7f1a-bd97-7285feed541a` terkonsumsi; consumer group `TOTAL-LAG 0`. |
| Analytics DB unavailable saat event masuk | PASS (recovery observed) | `analytics-postgres` stop; valid event diproduce; consumer lag naik 1 pada partition 4; setelah DB up lagi, lag kembali 0 dan event `061cdeae-489b-4c17-a600-11968aa92676` ada di `processed_events` (`2026-12-02 03:39:33.039056+00`). Catatan: saat DB down, `recordLoadFailure` juga tidak bisa menulis ke DB; perilaku teramati adalah retry/block sampai DB pulih. |
| Moderation action_id replay/mismatch | PASS | Replay payload sama 201 respons sama; payload berbeda 409 `CONFLICT`. |

### Belum dijalankan / diblokir

| Item | Status | Catatan |
|---|---|---|
| Java integration Testcontainers (Kafka+Postgres) - eksekusi | BLOCKED (env) | File `analytics/processor/src/test/java/com/olion/analytics/processor/AnalyticsPipelineIntegrationTest.java` ditambahkan dan kompilasi lulus. Eksekusi terblokir: Testcontainers tidak menemukan Docker environment valid dari dalam container Maven di Docker Desktop Windows (4 skipped). Smoke integrasi compose setara dijalankan PASS via `tests/analytics-pipeline-integration.ps1`. |
| Go integration full matrix di semua skenario fault | NOT RUN | Paket integration yang ada PASS; skenario DB unavailable/reconnect terkontrol belum ditulis sebagai Go tests terpisah. |
| Frontend E2E browser otomatis CI | PARTIAL | `tests/frontend-api-contract.mjs` PASS (kontrak API live). Verifikasi Playwright manual dashboard Analytics PASS dengan screenshot. Belum ada suite browser E2E otomatis/CI yang stabil. |
| DLQ/retry/backoff penuh dengan DB-down write failure | PARTIAL | Invalid event masuk `pipeline_errors`+DLQ. DB-down recovery teramati (lag naik lalu 0 setelah DB pulih, event diproses). Saat DB down, `recordLoadFailure` tidak bisa persist ke DB target yang sama; perilaku teramati retry/block tanpa ack - tidak ada kehilangan yang teramati, tetapi persistence error saat DB down belum dibuktikan penuh. |
| Deployment cloud | BLOCKED | Tidak ada kredensial/target/approval. |
| GitHub push | BLOCKED | Tidak ada `gh`/kredensial/remote auth. |

### Kendala lingkungan

- Docker Desktop sempat berhenti berulang; perlu restart manual/otomatis sebelum melanjutkan.
- Host `localhost:8080` terpakai Burp Suite (PID 16816) selama verifikasi; E2E HTTP memakai docker-network atau proxy CORS sementara.
- Windows Application Control memblokir Go test binaries/tools di host; workaround: jalankan Go test di container `golang:1.24-alpine`.

---

## Sesi lanjutan 2026-12-03/04 - Testcontainers, fault matrix, DB-down recovery, browser E2E

### Perubahan kode/infrastruktur

| File | Perubahan | Alasan |
|---|---|---|
| `analytics/processor/pom.xml` | Pin `<docker.api.version>1.44</docker.api.version>` dan teruskan sebagai system property Surefire | docker-java 3.4.0 memakai API default yang ditolak Docker Engine 29+ dengan HTTP 400; `1.44` diterima engine saat ini |
| `analytics/processor/src/test/resources/testcontainers.properties` | Dihapus | Workaround lama tidak menyelesaikan masalah dan tidak diperlukan setelah pin API version |
| `analytics/processor/src/main/java/com/olion/analytics/processor/DomainEventConsumer.java` | Saat `recordLoadFailure` gagal (DB masih down), panggil `ack.nack(Duration.ofSeconds(2))` alih-alih `return` tanpa ack | Tanpa nack, posisi consumer sudah maju; record hanya ter-retry setelah rebalance/restart. Nack membuat retry in-process sampai DB pulih |
| `analytics/processor/src/test/java/com/olion/analytics/processor/DomainEventConsumerTest.java` | 4 unit test baru (nack saat DB down, ack saat failure tercatat, accepted, rejected/DLQ) | Mengunci perilaku retry/ack di CI tanpa membutuhkan Docker |
| `services/outbox-publisher/fault_integration_test.go` | Fault matrix: DB unavailable, koneksi diputus lalu pulih, concurrent claims tanpa duplikasi | Menguji jalur outbox kritis dengan PostgreSQL nyata |
| `tests/analytics-db-down-recovery.ps1` | Skenario DB-down/recovery end-to-end; flag panjang; scan DLQ dibatasi `timeout` | Membuktikan no-loss, retry, exactly-once, dan DLQ setelah DB pulih |
| `apps/web/playwright.config.js`, `apps/web/e2e/admin-analytics.spec.js` | Browser E2E login -> `/admin/dashboard` -> tab Analytics -> `/api/v1/analytics/overview` + kartu metrik | Menggantikan verifikasi manual dengan suite otomatis |
| `apps/web/package.json`, `apps/web/package-lock.json` | `@playwright/test@1.65.2` dan script `test:e2e` | Menjalankan E2E lokal/CI |
| `.github/workflows/ci.yml` | Job `analytics-processor` (unit + Testcontainers + guard), job `web-e2e`, env password analytics pada `config-validation` | Menjalankan bukti yang sama di CI |
| `tests/ci/assert_testcontainers_ran.py` | Guard: gagal jika 4 test integrasi tidak berjalan atau ada yang skipped | Mencegah build hijau palsu saat Docker tidak tersedia |
| `.gitignore` | Abaikan `**/test-results/` dan `**/playwright-report/` | Artefak Playwright tidak ikut tracked |

### Hasil verifikasi yang dijalankan

| Pemeriksaan | Status | Bukti |
|---|---|---|
| `mvn clean test` di `analytics/processor` (container Maven + Docker socket) | PASS | 16 test, 0 failures, 0 errors, 0 skipped. `AnalyticsPipelineIntegrationTest` 4/4: `validEventIsProcessedAndAggregated`, `invalidEventGoesToPipelineErrorAndDlq`, `duplicateEventIdIsIdempotentNoDoubleCount`, `schemaInvalidEventGoesToDlqAndPipelineError`. Unit: `DomainEventConsumerTest` 4/4, `EventProcessingServiceTest` 4/4, `EventSchemaValidatorTest` 4/4 |
| Guard Testcontainers | PASS | `integration tests=4 skipped=0 failures=0 errors=0`, exit 0 |
| Diagnosa API Docker | PASS | `/info` tanpa versi 200, `v1.32` 400, `v1.44` 200; pin `1.44` menyelesaikan `BadRequestException` Testcontainers |
| Go fault matrix `go test -tags=integration ./services/outbox-publisher` di `golang:1.24-alpine`, network `olion-local_olion` | PASS | 15/15 test PASS (6 integration + 9 unit), run terakhir `ok ... 0.348s`; dua run sebelumnya juga PASS berturut-turut. Termasuk `TestOutboxIntegrationDBUnavailable`, `TestOutboxIntegrationConnectionInterruptedThenRecovered`, `TestOutboxIntegrationConcurrentClaimsNoDuplicateDelivery` |
| `tests/analytics-db-down-recovery.ps1` | PASS | Baseline `pipeline_errors=30`, lag `0`; DB stop -> lag `2` (pesan tidak di-ack); DB start -> event valid `33d719bb-8176-4bec-896a-edda4f8446e4` diproses tepat sekali, `pipeline_errors=31`, lag `0`, invalid marker `not-a-json-event-2a92d60b-d106-4cc3-80e0-37d8b35c3de5` ada di `pipeline_errors` dan DLQ. Semua assertion `PASS`, exit 0 |
| Browser E2E lokal (`PLAYWRIGHT_CHANNEL=msedge`, gateway `18080`) | PASS | 1 test PASS (29.5s): login admin, redirect `/admin/dashboard`, tab Analytics, response `/api/v1/analytics/overview` 200, kartu "Pengguna Baru"/"Diskusi Baru" tampil tanpa fallback error |
| Build Next.js untuk E2E | PASS | `NEXT_PUBLIC_API_URL=http://localhost:18080/api/v1 npm run build`; build sukses setelah `.next` lama dihapus |
| YAML CI | PASS | `yaml.safe_load`: 5 job (`go-checks`, `analytics-processor`, `integration`, `config-validation`, `web-e2e`) |
| Compose config | PASS | `docker compose --env-file <temp> config --quiet`, exit 0 |
| GitHub Actions execution | NOT RUN | Tidak ada push/remote terautentikasi; job CI belum dieksekusi di GitHub |
| Commit/push/deploy | NOT RUN | Semua perubahan tetap uncommitted/unpushed; tidak ada deployment |

### Fault injection / recovery

| Skenario | Status | Bukti |
|---|---|---|
| Outbox publisher: DB unavailable | PASS | `PublishOnce` mengembalikan error; tidak ada baris yang dipublikasikan |
| Outbox publisher: koneksi DB diputus di tengah transaksi | PASS | Baris tetap `published_at NULL`; setelah backend pulih, retry mempublikasikan tepat sekali (`publish_attempts=0`) |
| Outbox publisher: 4 worker klaim bersamaan | PASS | Batch kecil + drain loop; setiap event diproduksi tepat sekali dan ditandai published |
| Analytics: DB down saat event masuk | PASS | Lag naik `0 -> 2`; consumer tidak meng-ack; tidak ada kehilangan pesan |
| Analytics: DB pulih | PASS | Retry in-process (nack 2 detik) berhasil; event valid tepat sekali; invalid masuk `pipeline_errors` + DLQ; lag kembali `0` |
| Analytics: perilaku sebelum fix | FAIL (ditemukan) | Run pertama setelah DB pulih tidak memproses event karena posisi consumer sudah maju dan tidak ada rebalance. Diperbaiki dengan `ack.nack`; run berikutnya PASS |

### Batasan sesi ini

- **Docker Desktop tidak stabil.** Daemon berhenti beberapa kali di tengah run (Engine 29.7.2); setiap kali harus direstart dan stack dipastikan healthy sebelum mengulang. Ini penyebab retry, bukan kegagalan kode.
- **GitHub Actions belum dijalankan.** YAML dan guard diverifikasi lokal; status CI sebenarnya tetap NOT RUN sampai ada push.
- **Cloud deployment belum dilakukan.** Tidak ada kredensial/target/approval.
- **OneDrive reparse point.** File E2E sempat tidak ditemukan Playwright karena atribut reparse point; dinormalisasi dengan copy/delete/move. Build Next juga sempat gagal `readlink ... .next/diagnostics/framework.json`; workaround lokal: hapus `.next` lalu build ulang. CI tidak terpengaruh.
- **Host port 8080.** Burp Suite memakai port tersebut; E2E lokal memakai gateway `18080`. CI memakai `8080`.
- **Go di host diblokir Windows Application Control.** Semua Go test dijalankan di container.

### Status yang diperbarui (menggantikan klaim sebelumnya)

| Item lama | Status baru |
|---|---|
| Testcontainers integration SKIPPED/BLOCKED | PASS (4/4, 0 skipped) setelah pin Docker API 1.44 |
| Go fault matrix NOT RUN | PASS (15/15, termasuk DB down/interrupted/concurrent) |
| Browser E2E otomatis PARTIAL | PASS lokal 1/1; job CI `web-e2e` ditambahkan tetapi belum dijalankan di GitHub |
| DLQ/retry DB-down PARTIAL | PASS setelah perbaikan `nack`; bukti IDs, lag, dan pipeline_errors tercatat di atas |

---

## Pembaruan — Integrasi frontend Go + perluasan browser E2E

Sesi ini mengerjakan Person 3 (Frontend): menyambungkan UI ke kontrak gateway Go yang sebenarnya dan memperluas cakupan E2E di luar Admin Analytics.

### Temuan utama

- Frontend sebelumnya menargetkan API Node/Prisma lama. Banyak halaman memanggil endpoint yang tidak ada di gateway Go, dan komponen membaca bentuk data lama (`_count.votes`, `userVote`, `user.profile.username`, `d.comments`) sementara gateway mengirim DTO snake_case (`score`, `comment_count`, `my_vote`, `author.handle`, `created_at`).
- `GET /discussions/{id}` tidak menyertakan komentar; komentar diambil dari endpoint terpisah. `GET /discussions/{id}/comments` juga **mengabaikan** `{id}` path dan mengembalikan feed global (baru→lama, maks 50), sehingga adapter memfilter `discussion_id` di klien.
- `/categories` melakukan double-unwrap envelope sehingga grid kategori selalu kosong meski endpoint mengembalikan data.
- `POST /discussions` memakai payload camelCase (`categoryId`, `tags`) dan tidak mewajibkan kategori, padahal gateway membutuhkan `category_id`, `mode`, dan `discipline` yang valid.
- Halaman detail memakai `categoryId` + `sort=votes` untuk "diskusi terkait", keduanya ditolak gateway (harus `category` slug + `sort=top`).

### Perubahan kode

| File | Perubahan | Alasan |
|---|---|---|
| `apps/web/lib/olionApi.js` | Baru: adapter DTO Go → view-model lama (`adaptDiscussion`, `adaptComment`, `buildCommentTree`, `updateCommentInTree`, `appendReply`, `removeCommentFromTree`, `extractCommentVotes`, `normaliseVote`, `asList`) | Satu titik pemetaan; komponen tidak perlu ditulis ulang |
| `apps/web/hooks/useDiscussion.js` | Muat diskusi + komentar terpisah lewat adapter; vote diskusi/komentar pindah ke `PUT /discussions/{id}/vote` dan `PUT /comments/{id}/vote`; komentar/balasan memakai `parent_id`; update lokal dari response (`score`, `value`) tanpa refetch; bookmark 404 ditangani | Endpoint lama `POST /votes` dan refetch detail tidak ada/ tidak membawa komentar di gateway |
| `apps/web/pages/user/create.js` | Kirim `category_id`/`mode`/`discipline` (snake_case), hapus `tags`; validasi kategori wajib | Gateway menolak payload lama dengan 422 |
| `apps/web/pages/categories.js` | Perbaiki unwrap envelope | Grid kategori sebelumnya selalu kosong |
| `apps/web/pages/user/discussions/[id].js` | "Terkait" memakai `category=<slug>&sort=top` + adaptasi DTO | `categoryId`/`sort=votes` ditolak 422 |
| `apps/web/pages/user/{index,profile,profile/[username],following,experts,discussions}.js` | Tombol like di feed/profil memakai `PUT /discussions/{id}/vote` bukan `POST /votes` | `POST /votes` tidak ada di gateway (404) |
| `apps/web/pages/user/{experts,discussions}.js` | `sort=votes` → `sort=top`; buang `role=expert` dari query diskusi | Gateway hanya menerima `sort=recent|top` (lainnya 422) |
| `apps/web/e2e/auth-flow.spec.js` | Baru: login salah + register → verify-email | Cakupan auth |
| `apps/web/e2e/categories.spec.js` | Baru: `/categories` merender kategori seed dari gateway | Regresi double-unwrap |
| `apps/web/e2e/discussion-flow.spec.js` | Baru: USER buat diskusi → detail (judul, penulis dari `author.handle`) → komentar → upvote, dengan assert round-trip response POST/PUT | Integrasi adapter end-to-end |
| `apps/web/e2e/production-smoke.spec.js` | Baru: smoke landing/login/kategori, gated `E2E_TARGET=production` | Verifikasi deploy |
| `apps/web/playwright.config.js` | `webServer` dimatikan saat `E2E_TARGET=production` | Smoke test memakai `E2E_BASE_URL`, bukan server lokal |
| `.github/workflows/ci.yml` | Job `web-e2e` menambah akun USER terverifikasi (`E2E_USER_*`) dan ganti nama job | `discussion-flow` butuh akun non-admin |
| `apps/web/README.md` | Ditulis ulang: stack Next 15, gateway `:8080`, auth in-memory + refresh cookie, adapter, env E2E, spec, smoke produksi, gap backend | Dokumentasi lama menyebut Next 14/port 4000/localStorage |

### Verifikasi yang dijalankan

| Pemeriksaan | Status | Bukti |
|---|---|---|
| `npm ci` di `apps/web` | PASS | 93 paket terpasang |
| `NEXT_PUBLIC_API_URL=http://localhost:8080/api/v1 npm run build` | PASS | Next 15 build sukses, seluruh route ter-compile |
| Unit harness adapter (Node `data:` import) | PASS | Semua assertion lolos: mapping diskusi/komentar, tree, vote, reply, prune, orphan, `asList` |
| `npx playwright test --list` | PASS | 6 test di 5 file terdeteksi |
| Harness browser route-mock (`/tmp/opencode/mock_e2e.mjs`) | BLOCKED | Chromium headless gagal launch: library sistem `libnspr4` tidak ada; `playwright install-deps` butuh sudo (tidak tersedia) |
| E2E penuh terhadap stack Compose | NOT RUN | Docker daemon di host ini menolak akses tanpa password (`permission denied` / `sudo` butuh password) |
| CI GitHub Actions | NOT RUN | Perubahan belum di-push; job belum dieksekusi |

### Batasan

- Komentar untuk diskusi lama bisa kosong sampai backend menambahkan filter `discussion_id` pada `GET /discussions/{id}/comments`.
- Endpoint lama yang belum ada di gateway: `POST /votes` (sudah diganti `PUT /discussions/{id}/vote` di frontend), `GET /search`, `GET /votes?userId`, `GET /users`, `GET /users/{id}`, `GET /users/by-username`, `POST/DELETE /users/{id}/follow`, `/notifications`, `/bookmarks`, `/leaderboard`, `/admin/*`. Halaman pencarian, profil-by-username, dan "Mengikuti" belum berfungsi penuh.
- `GET /discussions` hanya mendukung `q`, `category` (slug), `sort` (`recent`/`top`), `pseudonym_id`, `visibility`, `limit`, `cursor`; parameter lama `userId`, `feed=following`, `subcategory`, `role`, dan `page` diabaikan sehingga daftar per-profil/per-following menampilkan subset/global sampai backend menambahkan filter.
- E2E membutuhkan `docker compose up -d` + akun terverifikasi; di lingkungan ini tidak dapat dijalankan karena Docker tidak dapat diakses tanpa kredensial sudo.
