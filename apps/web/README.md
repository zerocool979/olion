# OLION — Frontend (`apps/web`)

Antarmuka web OLION. **Next.js 15** (Pages Router), **React 18**, **Axios**, dan **Tailwind CSS**, dibangun untuk berbicara dengan **Go gateway** di `http://localhost:8080/api/v1`.

## Prasyarat

| Tool | Versi |
|---|---|
| Node.js | 20+ (CI memakai 22) |
| npm | 9+ |
| Backend | Go gateway + PostgreSQL + Redpanda via `docker compose` di root repo |

## Setup

```bash
cd apps/web
npm ci

# Arahkan ke gateway. Default di kode: http://localhost:8080/api/v1
export NEXT_PUBLIC_API_URL=http://localhost:8080/api/v1

npm run dev          # http://localhost:3000
```

Dari root repo, backend dijalankan dengan:

```bash
docker compose up -d
curl -fsS http://localhost:8080/readyz
```

## Variabel lingkungan

| Variabel | Default | Keterangan |
|---|---|---|
| `NEXT_PUBLIC_API_URL` | `http://localhost:8080/api/v1` | Base URL gateway Go |
| `NEXT_PUBLIC_API_BASE_URL` | — | Fallback lama untuk base URL |
| `E2E_BASE_URL` | `http://localhost:3000` | Target Playwright |
| `E2E_ADMIN_EMAIL` / `E2E_ADMIN_PASSWORD` | — | Akun ADMIN terverifikasi untuk E2E |
| `E2E_USER_EMAIL` / `E2E_USER_PASSWORD` | — | Akun USER terverifikasi untuk E2E |
| `E2E_TARGET` | — | Set `production` untuk smoke test ke lingkungan live |
| `PLAYWRIGHT_CHANNEL` | — | Mis. `msedge` untuk memakai browser terpasang di Windows |

## Script

| Perintah | Keterangan |
|---|---|
| `npm run dev` | Development server (`localhost:3000`) |
| `npm run build` | Build production |
| `npm start` | Jalankan build production |
| `npm run test:e2e` | Playwright E2E (membutuhkan stack + akun E2E) |

## Arsitektur singkat

- **`lib/api.js`** — instance Axios. Access token disimpan **di memori** dan dilampirkan sebagai `Authorization: Bearer`. Refresh token ada di cookie `HttpOnly` (`/api/v1/auth`), dipakai otomatis saat 401. Response interceptor membuka envelope `{data, meta}`.
- **`context/AuthContext.js`** — hidrasi sesi lewat `/auth/refresh` + `/users/me`, menyimpan `user`/`token` global.
- **`lib/olionApi.js`** — **adapter** antara DTO Go (snake_case: `author.handle`, `score`, `comment_count`, `my_vote`, `created_at`) dan bentuk view-model lama yang dipakai komponen (`user.profile.username`, `_count.votes`, `_count.comments`, `userVote`, `createdAt`, komentar bersarang `replies`). Semua pemetaan ada di satu tempat ini.
- **`hooks/useDiscussion.js`** — memuat diskusi (`GET /discussions/{id}`) + komentar (`GET /discussions/{id}/comments`), lalu memakai endpoint Go yang benar: `PUT /discussions/{id}/vote`, `PUT /comments/{id}/vote`, `POST /discussions/{id}/comments` (`parent_id` untuk balasan), `PATCH`/`DELETE`.

### Catatan kontrak API

`GET /api/v1/discussions/{id}/comments` saat ini mengabaikan `{id}` di path dan mengembalikan feed komentar global (baru→lama, maksimum 50). Adapter memfilter berdasarkan `discussion_id` di klien. Diskusi lama yang komentarnya berada di luar halaman pertama akan tampil tanpa komentar sampai backend menambahkan filter `discussion_id`.

Endpoint lama yang **belum** ada di gateway Go (UI-nya belum berfungsi penuh dan tidak dicakup E2E): `POST /votes`, `GET /search`, `GET /votes?userId`, `GET /users`, `GET /users/{id}`, `GET /users/by-username`, `POST/DELETE /users/{id}/follow`, `/notifications`, `/bookmarks`, `/leaderboard`, `/admin/*`, `/reports?take=...`. Vote di feed/profil sudah diarahkan ke `PUT /discussions/{id}/vote`; tombol bookmark menampilkan pesan "belum tersedia".

`GET /discussions` hanya menerima `q`, `category` (slug), `sort` (`recent`/`top`), `pseudonym_id`, `visibility`, `limit`, `cursor` (keyset). Parameter lama `userId`, `feed=following`, `subcategory`, `role`, dan nomor `page` diabaikan/tidak didukung, sehingga halaman profil, "Mengikuti", dan pencarian hanya menampilkan subset sampai backend menambah filter tersebut. `sort=votes` diganti `sort=top` agar tidak 422.

## Browser E2E (Playwright)

E2E hanya menguji layanan nyata (bukan mock). Siapkan stack Compose + dua akun terverifikasi:

```bash
# 1. Backend dari root repo
docker compose up -d
curl -fsS http://localhost:8080/readyz

# 2. Daftarkan + verifikasi akun (contoh; CI melakukannya otomatis)
curl -fsS -X POST http://localhost:8080/api/v1/auth/register \
  -H 'Content-Type: application/json' \
  -d '{"email":"e2e-user@example.com","password":"Password123!"}'
docker compose exec -T postgres psql -U olion_admin -d olion_ops \
  -c "UPDATE auth.users SET email_verified_at=now() WHERE email='e2e-user@example.com';"

# 3. Build + jalankan E2E
cd apps/web
NEXT_PUBLIC_API_URL=http://localhost:8080/api/v1 npm run build
E2E_USER_EMAIL=e2e-user@example.com E2E_USER_PASSWORD='Password123!' \
E2E_ADMIN_EMAIL=e2e-admin@example.com E2E_ADMIN_PASSWORD='Password123!' \
npx playwright install chromium && npm run test:e2e
```

Spec yang tersedia:

| File | Cakupan |
|---|---|
| `e2e/admin-analytics.spec.js` | Login ADMIN → `/admin/dashboard` → tab Analytics → response `/analytics/overview` + kartu metrik |
| `e2e/auth-flow.spec.js` | Login kredensial salah → pesan gateway; register → `/guest/verify-email` |
| `e2e/categories.spec.js` | `/categories` merender kategori hasil seed dari gateway (regresi double-unwrap envelope) |
| `e2e/discussion-flow.spec.js` | USER terverifikasi: buat diskusi → detail menampilkan judul/penulis → komentar → upvote (round-trip ke gateway) |
| `e2e/production-smoke.spec.js` | Smoke test lingkungan live; hanya jalan dengan `E2E_TARGET=production` |

Smoke test produksi (tanpa menjalankan server lokal):

```bash
E2E_TARGET=production E2E_BASE_URL=https://olion.example.com \
  npx playwright test e2e/production-smoke.spec.js
```
