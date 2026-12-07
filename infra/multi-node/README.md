# OLION — Topologi 3 Node (UTS Sistem Terdistribusi)

Folder ini memecah `docker-compose.yml` monolitik menjadi tiga unit deployment
yang masing-masing dapat dijalankan pada satu mesin terpisah. Pemisahan mengikuti
batas kegagalan yang berbeda, bukan sekadar pembagian folder:

| Node | Berkas compose | Isi | Batas kegagalan |
| --- | --- | --- | --- |
| NODE 1 | `docker-compose.node1-core.yml` | Gateway, Auth, Discussion, Moderation, Outbox Publisher, Operational PostgreSQL | Bila node ini mati, pengguna tidak dapat menulis data baru. Event yang sudah terlanjur masuk outbox tetap aman di PostgreSQL. |
| NODE 2 | `docker-compose.node2-analytics.yml` | Redpanda, Analytics PostgreSQL, Analytics Processor, Analytics API | Bila node ini mati, aplikasi inti tetap melayani pengguna. Event menumpuk di topic/outbox dan diproses setelah node hidup lagi. |
| NODE 3 | `docker-compose.node3-web.yml` | Next.js `apps/web` | Bila node ini mati, API tetap hidup; hanya antarmuka pengguna yang tidak tersedia. |

Kontrak antar-node hanya dua: HTTP Gateway (NODE 1) dan Kafka API (NODE 2).
Tidak ada service yang membuka koneksi langsung ke PostgreSQL node lain.

## 1. Alamat dan port yang harus dibuka

| Dari | Ke | Port | Protokol |
| --- | --- | --- | --- |
| Browser pengguna | NODE 3 | 3000 | HTTP |
| Browser pengguna | NODE 1 | 8080 | HTTP |
| NODE 1 (outbox-publisher) | NODE 2 | 19092 | Kafka |
| NODE 1 (gateway) | NODE 2 | 8084 | HTTP Analytics API |
| Operator | NODE 2 | 5433 | PostgreSQL (read-only troubleshooting) |

Port 8081–8083, 8086, 8092, dan 9092 tidak perlu dibuka ke LAN. Port tersebut
hanya dipakai di dalam jaringan Docker masing-masing node.

## 2. Menyiapkan alamat LAN atau Tailscale

Redpanda mengiklankan alamat yang dipakai klien untuk reconnect. Nilai default
`NODE2_ADVERTISED_HOST=host.docker.internal` hanya benar bila ketiga compose file
dijalankan pada satu mesin. Pada tiga mesin terpisah, alamat itu harus diganti.

Contoh dengan IP LAN:

```bash
# NODE 2
export NODE2_ADVERTISED_HOST=192.168.1.12
docker compose -f docker-compose.node2-analytics.yml up -d --build

# NODE 1
export NODE2_KAFKA_BROKERS=192.168.1.12:19092
export NODE2_ANALYTICS_URL=http://192.168.1.12:8084
docker compose -f docker-compose.node1-core.yml up -d --build

# NODE 3
export NODE1_GATEWAY_ORIGIN=http://192.168.1.11:8080
docker compose -f docker-compose.node3-web.yml up -d --build
```

Contoh dengan Tailscale (setiap mesin mendapat `100.x.y.z`):

```bash
tailscale ip -4          # catat IP tiap node
# NODE 2
export NODE2_ADVERTISED_HOST=100.101.102.12
# NODE 1
export NODE2_KAFKA_BROKERS=100.101.102.12:19092
export NODE2_ANALYTICS_URL=http://100.101.102.12:8084
# NODE 3
export NODE1_GATEWAY_ORIGIN=http://100.101.102.11:8080
```

`NODE1_GATEWAY_ORIGIN` juga harus tercantum pada `CORS_ALLOWED_ORIGINS` di NODE 1
dan pada `WEB_ORIGIN`, karena browser memanggil Gateway dari origin NODE 3.

Nilai `NEXT_PUBLIC_API_URL` dibekukan saat image web dibangun. Setelah mengubah
`NODE1_GATEWAY_ORIGIN`, jalankan ulang NODE 3 dengan `--build`.

## 3. Urutan menyalakan

```bash
# 1) NODE 2 lebih dulu agar topic dan Analytics DB siap.
docker compose -f docker-compose.node2-analytics.yml up -d --build

# 2) NODE 1 setelah NODE 2 sehat.
docker compose -f docker-compose.node1-core.yml up -d --build

# 3) NODE 3 terakhir.
docker compose -f docker-compose.node3-web.yml up -d --build
```

Verifikasi:

```bash
curl -fsS http://NODE1:8080/readyz
curl -fsS http://NODE2:8084/healthz
curl -fsS -o /dev/null -w '%{http_code}\n' http://NODE3:3000/
```

`/healthz` Analytics API mengembalikan 200 hanya bila `SELECT 1` ke Analytics
PostgreSQL berhasil; bila database mati, jawabannya 503 dan body memuat
`"database":"down"`.

## 4. Latihan satu mesin

Ketiga file dapat dijalankan pada satu mesin dengan nama project berbeda
(`olion-node1`, `olion-node2`, `olion-node3`) sehingga container tidak bentrok:

```bash
cd infra/multi-node
docker compose -f docker-compose.node2-analytics.yml up -d --build
docker compose -f docker-compose.node1-core.yml up -d --build
docker compose -f docker-compose.node3-web.yml up -d --build
docker compose -f docker-compose.node1-core.yml ps
docker compose -f docker-compose.node2-analytics.yml ps
docker compose -f docker-compose.node3-web.yml ps
```

Bila port 8080, 8084, 5433, atau 19092 sudah dipakai `docker-compose.yml` root,
matikan stack root terlebih dahulu (`docker compose down`) agar konflik port
tidak terjadi.

## 5. Menghentikan dan membersihkan

```bash
docker compose -f docker-compose.node3-web.yml down
docker compose -f docker-compose.node1-core.yml down
docker compose -f docker-compose.node2-analytics.yml down
# Hapus volume hanya bila data lokal boleh hilang:
# docker compose -f docker-compose.node2-analytics.yml down -v
```

Volume `pgdata`, `redpanda-data`, dan `analytics-pgdata` sengaja tidak dihapus
oleh `down` biasa. Menghapus `analytics-pgdata` berarti audit trail ikut hilang,
sesuatu yang justru ingin dicegah oleh desain append-only.

## 6. Catatan keamanan

- File `.env.node*.example` hanya berisi placeholder; `.env` tidak di-commit.
- NODE 2 tidak mengekspos port Kafka internal (9092) ke host; hanya listener
  eksternal 19092 yang dipublikasikan.
- Analytics API memakai role `analytics_reader` dan bersifat read-only; hanya
  Analytics Processor (`analytics_writer`) yang boleh menulis.
- `analytics.audit_trail` menolak `UPDATE`, `DELETE`, dan `TRUNCATE` lewat
  privilege PostgreSQL dan trigger, bukan hanya lewat kode aplikasi.
