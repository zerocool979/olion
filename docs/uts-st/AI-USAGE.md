# Catatan Penggunaan AI — UTS Sistem Terdistribusi OLION

Dokumen ini mencatat bagaimana alat bantu AI dipakai pada pekerjaan Person 2,
apa yang diverifikasi ulang secara manual, dan bagian mana yang tidak boleh
diserahkan ke AI. Tujuannya agar kontribusi dapat diaudit, bukan sekadar
diklaim.

## Alat yang dipakai

| Alat | Fungsi |
| --- | --- |
| Asisten coding berbasis model bahasa (agent) | Membaca repository, menulis diff, menjalankan perintah build/test, menyusun draf dokumen |
| Maven 3.9.9 + JDK 21 | Kompilasi dan tes `analytics/processor`, `analytics/api` |
| Docker Engine 28 + Compose v2 | Menjalankan stack, Testcontainers, pengambilan bukti |
| `psql`, `rpk`, `curl` | Verifikasi langsung terhadap database dan Kafka |
| Playwright + `mss` | Screenshot UI dan jendela terminal |

## Pembagian peran

**Dikerjakan AI**

- Membaca struktur repository, kontrak event, dan skema database yang sudah ada.
- Menulis migrasi `000002_audit_trail`, perubahan role, kelas Java
  (`AuditTrailMapper`, `TraceContext`, `JsonLogEncoder`, `RetryExecutor`,
  `HealthController`, filter korelasi), endpoint `/audit-trail`, dan utilitas
  Python di `analytics/tools`.
- Menyusun tiga compose file dan `.env.node*.example`.
- Menjalankan `mvn test`, `docker compose`, dan menulis draf laporan.

**Dikerjakan dan diputuskan manusia**

- Menentukan cakupan: audit trail terpisah dari `application_logs`,
  append-only di level database (bukan hanya kode), dan pemisahan tiga node.
- Memeriksa bahwa perubahan tidak memecah kontrak Person 1/Person 3: nama
  topik, envelope event, signature endpoint analytics, dan variabel
  `NEXT_PUBLIC_API_URL`.
- Menjalankan ulang seluruh perintah verifikasi di mesin sendiri dan membaca
  hasilnya.
- Menentukan bahwa endpoint analytics hanya baca dan tidak ada jalur mutasi
  audit dari HTTP.

## Batasan yang diterapkan pada AI

1. **Tidak mengarang angka.** Setiap versi paket, port, ukuran, jumlah baris,
   dan potongan output di laporan diambil dari log eksekusi nyata. Bila
   eksekusi belum dilakukan, laporan menyebutnya sebagai rencana atau tidak
   mencantumkan angka.
2. **Tidak menyentuh kredensial.** Tidak ada `.env` asli, token, atau password
   yang ditulis ke repository, laporan, atau screenshot. Nilai pada
   `.env.node*.example` adalah placeholder.
3. **Tidak mengubah kontrak tanpa alasan.** Nama event dan skema envelope
   mengikuti `contracts/events/*.schema.json`; endpoint baru ditambahkan tanpa
   mengubah signature endpoint lama.
4. **Tidak melakukan submit otomatis ke portal.** Pengumpulan tugas dilakukan
   manual oleh mahasiswa.
5. **Tidak mengambil screenshot saat gagal.** Screenshot hanya diambil setelah
   perintah selesai dengan exit code 0 dan output tervalidasi.

## Contoh prompt yang dipakai

- "Baca `pkg/outbox/outbox.go` dan `contracts/events/domain-events.schema.json`;
  buat pemetaan event domain ke baris `analytics.audit_trail` tanpa mengubah
  envelope."
- "Tambahkan endpoint baca `GET /api/v1/analytics/audit-trail` dengan filter
  actor/action/target/trace/time dan pagination yang sama dengan `/logs`."
- "Buat tiga compose file yang memisahkan NODE 1/2/3; jangan ubah Dockerfile
  Person 1 dan pastikan kontrak antar-node hanya Kafka `:19092` dan HTTP
  `:8084`."
- "Jalankan `mvn -B clean test` di `analytics/processor`; bila gagal, tunjukkan
  pesan error dan perbaiki penyebabnya, bukan menonaktifkan tes."

## Verifikasi yang dilakukan setelah keluaran AI

| Keluaran AI | Verifikasi |
| --- | --- |
| Migrasi audit trail | Dijalankan pada PostgreSQL 16 segar dan pada database yang sudah berisi tabel lama; `SELECT`, `INSERT`, `UPDATE`, `DELETE` diuji sebagai `analytics_writer` dan admin |
| Trigger append-only | Diuji lewat `psql` dan lewat `AnalyticsPipelineIntegrationTest` (Testcontainers) |
| Endpoint `/audit-trail` | `AnalyticsControllerAuditTrailTest` (pagination, filter tanggal terbalik, clamp limit) |
| `/healthz` | `HealthControllerTest` (DB hidup dan DB mati) |
| Timeout/retry | Konfigurasi HikariCP/Kafka dibaca ulang; retry hanya membungkus operasi baca/idempoten |
| Compose 3 node | `docker compose config` dan `docker compose up` per file |
| Screenshot | Diperiksa ulang secara visual: tidak ada traceback, teks terbaca, ukuran > 10 KB |

## Bagian yang rawan jika diserahkan penuh ke AI

- **Arti append-only.** AI cenderung cukup menghapus endpoint `DELETE` di kode.
  Di sini keputusan yang dipakai adalah menolak mutasi di database, karena
  klien SQL langsung tetap bisa menulis tanpa lewat API.
- **`before_state`/`after_state`.** Kontrak event OLION tidak membawa
  pre-image untuk semua aksi. Menampilkan `before_state` karangan akan membuat
  audit tidak dapat dipertanggungjawabkan; implementasi hanya mengisi
  `before_state` untuk event `*.deleted` dan `after_state` untuk event lainnya.
- **Idempotensi.** Replay DLQ dan redelivery Kafka menghasilkan event ganda.
  Kunci idempoten (`raw_events.event_id`, `audit_trail.audit_id`) harus
  deterministik, bukan `UUID.randomUUID()` per percobaan.
- **Alamat Kafka yang diiklankan.** Pada topologi multi-mesin, nilai
  `NODE2_ADVERTISED_HOST` menentukan apakah klien dapat reconnect. AI tidak
  dapat menebak IP laboratorium; nilai ini harus diisi manusia.

## Kesimpulan

AI mempercepat penulisan diff, dokumen, dan perintah verifikasi. Keputusan
arsitektur, validasi hasil, dan tanggung jawab atas kebenaran isi laporan tetap
berada pada mahasiswa. Tidak ada bagian laporan yang memuat output yang belum
benar-benar dijalankan di mesin lokal.
