# Arsitektur Backend Go OLION (Person 1)

Dokumen ini menggambarkan sistem sebagaimana **benar-benar ada di kode** pada
branch `feat/person1-backend`. Kontrak HTTP berada di
`contracts/openapi/public.v1.yaml` dan `contracts/openapi/internal.v1.yaml`;
kontrak event di `contracts/events/`; kontrak Kafka di `contracts/kafka/topics.yaml`.

## 1. Batas kepemilikan

| Bagian | Pemilik | Status |
| --- | --- | --- |
| Gateway, Auth, Discussion, Moderation, outbox-publisher | Person 1 | Implementasi Go aktif |
| Schema `auth`, `discussion`, `moderation` + outbox | Person 1 | Migrasi SQL aktif |
| Analytics processor/API, tabel analytics, DLQ consumer | Person 2 | **Pending**; rute gateway sudah terdaftar tetapi tidak ada implementasi |
| Frontend `apps/web` | Person 3 | Di luar cakupan dokumen ini |
| Backend Node lama `legacy/backend-node` | Arsip | Tidak dijalankan; lihat `docs/migration-assessment.md` |

Enam rute `/api/v1/analytics/*` sengaja tetap muncul di OpenAPI publik dengan
`x-contract-owner: person-2` dan `x-status: pending` agar klien tidak mengira
jalur itu tidak terdaftar. Schema suksesnya tidak dibuat-buat.

## 2. Deployable dan port

| Proses | Port | Peran |
| --- | --- | --- |
| `gateway` | `:8080` (`GATEWAY_HTTP_ADDR`) | Satu-satunya entry point publik |
| `auth` | `:8081` (`AUTH_HTTP_ADDR`) | Akun, pseudonym, token, JWKS, outbox |
| `discussion` | `:8082` + `:8092` | HTTP publik dan listener internal terpisah |
| `moderation` | `:8083` | Laporan dan aksi; memanggil `:8092` |
| `outbox-publisher` | `:8085` | Satu-satunya producer `olion.domain.events.v1` |
| PostgreSQL 16 | `5432` (internal) | Satu instance, tiga schema aplikasi + `_ops` |
| Redpanda | `9092` (internal) | Kafka lokal untuk development |

Hanya gateway yang menerbitkan port ke host. Jaringan `olion` bersifat privat;
`8092` tidak pernah dipublish dan tidak pernah dirutekan gateway.

## 3. Alur permintaan publik

`services/gateway/gateway.go` merangkai middleware dalam urutan:

1. `httpx.EnsureContext` — membuat `X-Request-Id` (UUID) dan `X-Trace-Id`
   (32 hex) bila absen, serta menerima `Traceparent` W3C.
2. `httpx.Recovery` — panic menjadi `INTERNAL`, bukan crashes.
3. logging terstruktur.
4. `rejectInternal` — menolak `/internal` dan `/internal/*` **sebelum** CORS
   dan body handling.
5. `cors` — origin dari `CORS_ALLOWED_ORIGINS`, header keamanan, preflight
   `OPTIONS`, `Cache-Control: no-store` untuk `/api/v1/auth/*`.
6. `MaxBodyMiddleware` — batas 64 KB.
7. Per-route: rate limit → autentikasi/RBAC → `proxy` → timeout
   (`PROXY_TIMEOUT`, bawaan 15 s).

Mode autentikasi: `public`, `optional`, `user`, `moderator`, `admin`. Mode
`optional` tetap menolak token yang hadir tetapi tidak valid (tidak diam-diam
diturunkan menjadi guest). Moderator/admin memakai hierarki peran
`ADMIN > MODERATOR > EXPERT > USER`; `EXPERT` tidak memberi kapabilitas Core
tambahan.

Rate limit bawaan: auth 10/15 mnt, email 5/15 mnt, write 30/mnt per user,
search 30/mnt per IP, read 120/mnt per IP. Semua dapat diubah lewat `RATE_*`.

Reverse proxy melakukan rewrite:

- menghapus `X-Internal-Key` dan `X-Real-Ip` dari permintaan publik;
- menghapus/meneruskan header `Forwarded`/`X-Forwarded-*` hanya bila
  `TRUST_PROXY=true`;
- meneruskan `X-Request-Id`, `X-Trace-Id`, dan `Traceparent`;
- menghapus header CORS dari upstream dan mengembalikan header korelasi;
- bila upstream tidak terdaftar (mis. `ANALYTICS_URL` kosong), menjawab 503
  `UPSTREAM_UNAVAILABLE`.

Semua layanan memverifikasi JWT lagi secara lokal (D-05): check gateway
adalah early rejection, bukan satu-satunya gerbang keamanan.

## 4. Identitas dan pseudonym

- `auth.users` menyimpan email, hash bcrypt, peran, status, `token_version`,
  dan `actor_ref` (`^act_[a-z2-7]{26}$`).
- `auth.pseudonyms` menyimpan handle (`^[A-Za-z0-9_]{3,30}$`), bio, avatar,
  dan masa pensiun; tepat satu pseudonym aktif per user.
- Access token RS256 berisi `role`, `pid`, `pn`, `aref`, `sub`, `exp`, `iat`,
  `jti` — **tanpa** email atau data privat lain. Kunci publik tersedia di
  `GET /.well-known/jwks.json` dengan `Cache-Control: public, max-age=300`.
- Refresh token hanya berupa cookie HttpOnly `olion_rt` (`SameSite=Lax`,
  `Secure` di production). Rotate saat refresh; dicabut saat logout, reset
  password, dan ganti password.
- Ganti pseudonym memakai cooldown 30 hari (`PSEUDONYM_COOLDOWN`) dan
  mengembalikan `meta.refresh_required: true` agar klaim token disegarkan.

## 5. Data operasional

Tiga schema terpisah dalam satu cluster PostgreSQL. **Tidak ada foreign key
atau grant lintas schema**; identitas lintas layanan memakai UUID/`actor_ref`.

| Schema | Tabel utama |
| --- | --- |
| `auth` | `users`, `pseudonyms`, `auth_tokens`, `outbox_events` |
| `discussion` | `categories`, `discussions`, `comments`, `votes`, `outbox_events` |
| `moderation` | `reports`, `moderation_actions`, `outbox_events` |

Bootstrap peran (`db/operational/roles/roles.sql`) dan migrasi
(`db/operational/migrations/{auth,discussion,moderation}/000001_init.up.sql`)
dijalankan sekali oleh compose. Seed hanya kategori; tidak ada akun demo di
production.

Discussion menerapkan soft delete, skor vote `{-1,0,1}`, dan hierarki komentar
berdasarkan `parent_id`/`depth`. Konten yang `is_hidden` tetap ada tetapi
disaring dari pembaca biasa; moderator melihatnya lewat parameter
`visibility=hidden`.

## 6. Moderasi dan API internal

Alur `resolve`/`create action` (D-09):

Untuk `POST /api/v1/moderation/actions`, kunci idempotensi opsional diterima
dari field body `action_id` (UUID, diprioritaskan) atau header
`Idempotency-Key` (dipakai bila field body kosong). Sebelum memanggil
Discussion, layanan mencari kunci tersebut: replay dengan `action_type`/
`target_type`/`target_id` identik mengembalikan HTTP 201 berisi representasi
aksi yang sudah ada tanpa PUT ulang, baris audit baru, atau event outbox baru;
kunci sama dengan salah satu nilai itu berbeda menghasilkan HTTP 409
`CONFLICT`. Bila kunci tidak dikirim, layanan membuat UUID.

1. Moderation memanggil `GET /internal/v1/content/{target_type}/{target_id}`
   ke **`http://discussion:8092`** (`DISCUSSION_INTERNAL_URL`) untuk bukti
   konten dan `author_ref`.
2. Jika akan menyembunyikan, Moderation memanggil
   `PUT /internal/v1/content/{target_type}/{target_id}/visibility` dengan
   `hidden` dan `action_id` (UUID).
3. Hanya setelah PUT berhasil, Moderation menulis baris
   `moderation.moderation_actions`, memperbarui status laporan, dan menulis
   event ke `moderation.outbox_events`.

Listener internal diamankan dengan `X-Internal-Key` yang dibandingkan memakai
`subtle.ConstantTimeCompare`. JWT publik tidak berlaku di sini, dan gateway
menghapus header tersebut sehingga mustahil dipanggil dari klien publik.
Spesifikasi persisnya ada di `contracts/openapi/internal.v1.yaml` — **hanya
dua operasi**.

## 7. Event domain dan Kafka

Perubahan state menghasilkan tepat satu baris di `*.outbox_events` dalam
transaksi yang sama dengan perubahan domain. `outbox-publisher` adalah satu-
satunya yang membaca outbox dan mempublikasikan ke Kafka; ia tidak pernah
menghapus baris, hanya mengisi `published_at`, `publish_attempts`,
`last_error`.

Envelope dan 12 payload diskontrakkan ketat di `contracts/events/`:
`user.registered`, `user.login_succeeded`, `pseudonym.changed`,
`discussion.created`, `discussion.updated`, `discussion.deleted`,
`comment.created`, `comment.updated`, `comment.deleted`, `vote.cast`,
`report.submitted`, `moderation.action_recorded`. Daftar ini dibekukan dari
pemanggilan `outbox.Build` di kode yang berjalan; bila berbeda dari contoh di
PDF, kode yang menjadi acuan. Endpoint yang tidak mengubah state domain
(refresh, logout, verifikasi email, reset/ganti password, ubah profil) hanya
menghasilkan log, bukan event.

Empat topic Phase 0 (detail di `contracts/kafka/topics.yaml`):

| Topic | Producer | Consumer | Key |
| --- | --- | --- | --- |
| `olion.domain.events.v1` | outbox-publisher | `olion-analytics-events` (Person 2) | `aggregate_id` |
| `olion.system.logs.v1` | semua service | `olion-analytics-logs` (Person 2) | nama service |
| `olion.domain.events.dlq.v1` | analytics-processor (Person 2) | manual | key asal |
| `olion.system.logs.dlq.v1` | analytics-processor (Person 2) | manual | key asal |

Publisher memakai `acks=all`, idempotence, `lz4`, `linger.ms=20`, dan
`delivery.timeout.ms=120000`; header wajib `content-type`, `event_type`,
`schema_version`, `trace_id`, `event_id`. Envelope maksimal 16 KB. Urutan
dijamin per aggregate, tidak antar aggregate. Producer log bersifat
best-effort (`acks=1`, buffer 10.000, drop saat penuh) karena stdout tetap
menjadi sumber log utama.

## 8. Observability dan kontrak umum

- Setiap respons sukses memakai envelope `data`/`meta`; setiap kegagalan
  memakai `error` dengan kode tetap dari `pkg/httpx/envelope.go` dan pesan
  berbahasa Indonesia tanpa detail internal.
- `X-Request-Id` dan `X-Trace-Id` dikembalikan di header serta muncul di
  `meta.request_id` / `error.request_id` / `error.trace_id`.
- `/healthz` selalu `{"status":"ok"}` selama proses hidup. `/readyz` memeriksa
  DB (service) atau JWKS (gateway) dengan batas 3 detik dan menjawab
  `{"status":"ready"}` atau `{"status":"unavailable"}` (503). Keduanya
  **bukan** envelope API.
- Log diagnostik ditulis ke stdout dan (best-effort) ke
  `olion.system.logs.v1`.

## 9. Status verifikasi

Spesifikasi divalidasi secara statis: YAML/JSON ter-parse, JSON Schema lolos
meta-schema, `$ref` lokal (`envelope.schema.json`) dapat diselesaikan, dan
kedua dokumen OpenAPI lolos `openapi-spec-validator`. Jumlah operasi di
`public.v1.yaml` sama persis dengan rute yang terdaftar di gateway (43,
termasuk JWKS, health, readiness, dan catch-all Analytics yang pending);
`internal.v1.yaml` berisi tepat dua rute internal. Rincian perintah dan
hasilnya akan dicatat di `docs/testing-report.md` oleh pemiliknya.

Migrasi ke produksi **tidak dijalankan** oleh pekerjaan ini; tidak ada klaim
bahwa database produksi sudah berpindah.
