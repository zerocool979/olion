# Penilaian Migrasi Backend Node → Go (Person 1)

## Status penilaian

Dokumen ini adalah **penilaian statis berdasarkan kode sumber**, bukan laporan
eksekusi migrasi. **Migrasi produksi tidak dijalankan** oleh pekerjaan ini. Tidak
ada data produksi yang dipindahkan, tidak ada database produksi yang diubah,
dan tidak ada klaim bahwa layanan lama sudah dimatikan.

Objek perbandingan:

- Legacy: `legacy/backend-node/src/routes.js` dan modul di bawahnya (Express +
  Prisma), beserta `legacy/backend-node/prisma/schema.prisma`.
- Target: `services/`, `pkg/`, dan migrasi di `db/operational/migrations/`.

## 1. Cakupan yang sudah dipindahkan ke Go

| Domain | Legacy | Go / Phase 0 | Keterangan |
| --- | --- | --- | --- |
| Register/login | `POST /auth/register`, `/auth/login` | `POST /api/v1/auth/register`, `/login` | Password bcrypt; anti-enumerasi; JWT RS256 + JWKS |
| Refresh/logout | token di body | `POST /api/v1/auth/refresh`, `/logout` | Refresh cookie HttpOnly, rotasi, pencabutan family |
| Verifikasi email | `verify-email/*` | `verify-email/request`, `verify-email/confirm` | Token sekali pakai; transport `file`/SMTP |
| Reset/ubah password | `password/forgot`, `/reset`, `PATCH /auth/password` | padanan `/api/v1/auth/password/*` | Cookie refresh dicabut setelah perubahan |
| Profil & pseudonym | `PATCH /users/me/profile`, `GET /auth/me` | `GET /api/v1/users/me`, `PATCH /users/me/profile`, `/users/me/pseudonyms`, `/pseudonyms/*` | Handle unik + cooldown 30 hari; `actor_ref` stabil |
| Kategori & diskusi | `/categories`, `/discussions`, `/discussions/:id/view` | `/api/v1/categories`, `/api/v1/discussions*` | Pohon kategori, cursor pagination, soft delete; view counter **tidak** dibawa |
| Komentar | `/discussions/:id/comments`, `/comments` | padanan `/api/v1/...` | `parent_id`/`depth`, soft delete |
| Vote | `POST /votes`, `/comments/:id/votes` | `PUT /api/v1/discussions/{id}/vote`, `PUT /api/v1/comments/{id}/vote` | Nilai `{ -1, 0, 1 }`, idempoten per pasangan pengguna-target |
| Laporan | `POST /reports`, `GET /reports`, `PUT /reports/:id` | `/api/v1/reports`, `/api/v1/moderation/reports*`, `/moderation/actions` | Status `PENDING/RESOLVED/DISMISSED`; aksi `HIDE/UNHIDE` |
| Moderasi konten | `PATCH /moderator/.../hide\|unhide` | aksi moderasi + API internal `:8092` | Visibilitas diterapkan sebelum aksi/event ditulis (D-09); replay idempoten pada `POST /api/v1/moderation/actions` tidak menulis ulang keduanya |
| Rate limit & keamanan | express-rate-limit, middleware role | gateway: 5 bucket `RATE_*`, CORS, RBAC ganda | Header korelasi dan envelope terstandardisasi |
| Event/Kafka | tidak ada | transactional outbox + publisher | 12 event domain, 4 topic, DLQ |

## 2. Perubahan kontrak yang wajib disesuaikan klien

1. **Envelope.** Response lama umumnya JSON langsung. Semua sukses sekarang
   `{"data":...,"meta":{...}}`; semua gagal `{"error":{code,message,details?,request_id,trace_id}}`.
2. **Path.** `/auth/me` → `/api/v1/users/me`; `/votes` → vote per target;
   `/reports/:id` → `/api/v1/moderation/reports/{id}/resolve`;
   pseudonym publik → `/api/v1/pseudonyms/{handle}`.
3. **Metode.** Vote dan resolusi memakai `PUT`/`POST` dengan body, bukan
   `POST /votes` + `DELETE /votes` terpisah.
4. **Autentikasi.** Access token RS256 dengan klaim `pid`/`pn`/`aref`;
   refresh lewat cookie. Klien tidak boleh mengirim `X-Internal-Key`.
5. **Paginasi.** `limit` (1–50, default 20) + `cursor` opak; `meta.page`
   menggantikan pendekatan offset lama.
6. **Waktu.** UTC dengan milidetik dan akhiran `Z` (mis.
   `2026-11-30T10:15:30.000Z`).

Penyesuaian frontend berada di luar cakupan Person 1 dan menjadi tanggung
jawab Person 3 (`apps/web`).

## 3. Domain yang **tidak** ikut bermigrasi ke Core Go

Fitur berikut masih ada di `legacy/backend-node`, tetapi **tidak** memiliki
endpoint di gateway Phase 0 dan tidak boleh dianggap sudah tersedia:

- Google OAuth (`/auth/google`, `/auth/google/link`);
- follow/unfollow, daftar follower/following;
- badge, expert application, admin user/role/ban/verification;
- bookmark, notifikasi, trending, leaderboard, statistik publik;
- chat/WebSocket, upload Cloudinary;
- LIA/RAG (`/lia`, `/ingest/*`) beserta embedding dan LLM;
- penghitung view diskusi.

Sebagian besar masuk ke ruang lingkup Person 2 (analytics/LIA) atau Phase
sesudahnya. Untuk Analytics, gateway sudah mendaftarkan enam rute
`/api/v1/analytics/*` tetapi service belum ada: kontrak ditandai
`x-contract-owner: person-2` dan `x-status: pending`, tanpa schema sukses
rekaan. Bila `ANALYTICS_URL` kosong, rute tersebut menjawab 503
`UPSTREAM_UNAVAILABLE`.

## 4. Pemetaan data

| Legacy (Prisma) | Target (SQL) | Catatan |
| --- | --- | --- |
| `User`, `Account`, `Session` | `auth.users`, `auth.auth_tokens` | Password hash dipertahankan kompatibel bcrypt; token disimpan sebagai hash |
| `Profile`/`Pseudonym` | `auth.pseudonyms` | Satu aktif per user; `actor_ref` menggantikan email sebagai referensi lintas layanan |
| `Category` | `discussion.categories` | Seed kategori disediakan; tidak ada data user |
| `Discussion`, `Comment`, `Vote` | `discussion.discussions`, `comments`, `votes` | FK hanya di dalam schema yang sama |
| `Report`, `ModerationAction` | `moderation.reports`, `moderation.moderation_actions` | `hidden_by_action_id` menyimpan jejak aksi |
| (baru) | `*.outbox_events` | Event ditulis dalam transaksi yang sama dengan perubahan domain |

Tidak ada foreign key atau grant lintas schema. Mariadb/Postgres lama tidak
disentuh; migrasi memakai file SQL berurutan di
`db/operational/migrations/<schema>/000001_init.up.sql`.

## 5. Risiko dan prasyarat sebelum migrasi produksi

1. **Belum ada backfill data produksi.** Penilaian ini tidak memindahkan baris.
   Diperlukan proses ekstraksi Prisma → SQL dengan pemetaan ID dan verifikasi
   hash password sebelum cutover.
2. **Kompatibilitas klien.** Tanpa adaptasi Person 3, frontend lama akan
   gagal membaca envelope dan path baru.
3. **Kunci RSA.** `JWT_PRIVATE_KEY_PEM`/`JWT_PRIVATE_KEY_FILE` dan
   `ACTOR_REF_SECRET` harus diisi dari secret manager; tanpa kunci, Auth tidak
   dapat menerbitkan token.
4. **Kontrol akses DB.** Peran `auth_svc`, `discussion_svc`,
   `moderation_svc`, dan `outbox_pub` harus dibuat lewat `roles.sql`; grant
   sengaja dibatasi per schema.
5. **Kafka.** Topic harus dibuat lebih dulu karena auto-create dimatikan di
   produksi; ACL principal harus mengikuti `contracts/kafka/topics.yaml`.
6. **Internal API key.** `INTERNAL_API_KEY` minimal 32 karakter dan harus
   identik di Discussion dan Moderation; listener `:8092` tidak boleh
   terekspos.
7. **Fitur yang tertinggal.** Google OAuth, notifikasi, chat, dan LIA
   memerlukan keputusan produk terpisah sebelum pengguna produksi
   dimigrasikan sepenuhnya.

## 6. Kesimpulan

Core Go Phase 0 siap sebagai kontrak dan implementasi untuk Auth, Discussion,
Moderation, dan event pipeline sisi produser. **Kesiapan ini bersifat statis**:
validasi kontrak dan tes kode sudah dijelaskan di tempat lain, tetapi tidak ada
eksekusi migrasi produksi dan tidak ada pengalihan traffic dalam pekerjaan ini.
Cutover sebaiknya dilakukan bertahap setelah enam item prasyarat di atas
terpenuhi dan klien diperbarui.
