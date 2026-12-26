# Catatan Labkesda Ronde 5

Dokumentasi pelaksanaan **Labkesda Ronde 5** di atas `origin/main` (`a53e2cd`), melanjutkan penuntasan Ronde 3 (`#344`–`#347`), Ronde 4 (`#349`–`#352`), dan perbaikan batas waktu CI (`#355`).

## 1. Kondisi Awal & Kepatuhan Wilayah

- **Basis:** `origin/main` = `a53e2cd`. Seluruh PR Labkesda Ronde 3–4 dan PR `#355` (`-timeout 20m`) sudah **`MERGED`**.
- **PR terbuka lain saat mulai:** hanya `#357` (`README.md`, `docs/prototipe.md`, `docs/uji-alur-puskesmas.md`) — **0 tumpang tindih** dengan wilayah Labkesda.
- **Kepatuhan wilayah berkas:** seluruh perubahan Ronde 5 100% di dalam wilayah Labkesda:
  - `internal/modules/labkesda/*` (`handlers.go`, `jejak_tanpa_isi_test.go`, `store.go`, `ceklis.go`, `mandiri.go`, `db_io_konkurensi_test.go`, `cetak.go`, `cetak_test.go`, `beranda_filter_test.go`)
  - `templates/layouts/labkesda.html`, `templates/pages/labkesda_beranda.html`, `templates/pages/labkesda_cetak_hasil.html`
  - `cmd/server/labkesda_e2e_test.go`
  - `docs/catatan-labkesda-ronde5.md`
- Tidak ada migrasi baru, tidak ada dependensi baru, tidak menyentuh modul di luar izin.

## 2. Daftar 4 PR Labkesda Ronde 5

| # | Cabang | Commit | Penanda Risiko | Ringkasan & Berkas Utama | Verifikasi Lokal | Peninjau Independen |
|---|---|---|---|---|---|---|
| 1 | `fix/labkesda-audit-denied-pola-rute` | `c905280` | **PERUBAHAN BERISIKO** (keamanan audit PR `#308`) | `Handler.labkesda` mencatat pola rute `r.Pattern` (fallback `r.Method + " " + Awalan`, tanpa `r.URL.Path` mentah) sehingga parameter `{kode}` yang berisi NIK/teks sensitif tidak bocor ke `audit_logs`. Ditambah `TestAuditDeniedPakaiPolaRuteTanpaIsi`. | `gofmt`, `go vet`, `golangci-lint` (`0 issues`), `gosec`, `go test -race` (`labkesda 155.825s`) | **SETUJU** |
| 2 | `fix/labkesda-ubah-normalisasi-dan-fallback-db` | `6728bfa` | **PERUBAHAN BERISIKO** (konsistensi mutasi & fallback DB >90 hari) | `Store.ubah` menormalisasi `kode` (`strings.ToUpper(strings.TrimSpace(kode))`), mendukung fallback `AmbilByKode` di luar `s.mu` tanpa mencemari cache 90 hari saat gagal, dan memakai `defer` + flag `sukses` (panic-safe). Jalur audit `TerimaKondisi`, `AturRujukan`, `IsiHasilMandiri`, `Bayar`, `Tolak`, dan `IsiHasil` mencatat `x.Kode` kanonik. Ditambah `TestUbahNormalisasiKodeDanFallbackDB`. | `gofmt`, `go vet`, `golangci-lint` (`0 issues`), `gosec`, `go test -race` (`labkesda 150.877s`) | **SETUJU** |
| 3 | `feat/labkesda-bantuan-cetak-dan-beranda-ditolak` | `91cac75` | **PERUBAHAN BERISIKO** (tampilan ruang kerja & lembar cetak) | Tombol bantuan kontekstual `?` di `templates/layouts/labkesda.html` (CSS-only CSP-clean mengikuti pola `logistics.html`), subjudul & `AlasanTolak` di tab `Ditolak` beranda, serta nilai rujukan, tanda abnormal/kritis (`rajal.Kritis` + `teksTandaCetak` bebas import cycle), banner nilai kritis, tautan `Unduh PDF ber-QR`, dan pembaruan catatan kaki pada `labkesda_cetak_hasil.html`. | `gofmt`, `go vet`, `golangci-lint` (`0 issues`), `gosec`, `go test -race` (`labkesda 148.195s`, `cmd/server 21.719s`) | **SETUJU** |
| 4 | `docs/catatan-labkesda-ronde5` | (cabang ini) | Dokumentasi saja | `docs/catatan-labkesda-ronde5.md` | Tidak ada perubahan kode | — |

Tautan compare siap klik (buka PR berurutan; tandai **PR 1–3** dengan **`PERUBAHAN BERISIKO`** di awal badan PR):
1. https://github.com/gazali-arch/rme-kapuas-app/compare/main...pranklemper-ship-it:fix/labkesda-audit-denied-pola-rute?expand=1
2. https://github.com/gazali-arch/rme-kapuas-app/compare/main...pranklemper-ship-it:fix/labkesda-ubah-normalisasi-dan-fallback-db?expand=1
3. https://github.com/gazali-arch/rme-kapuas-app/compare/main...pranklemper-ship-it:feat/labkesda-bantuan-cetak-dan-beranda-ditolak?expand=1
4. https://github.com/gazali-arch/rme-kapuas-app/compare/main...pranklemper-ship-it:docs/catatan-labkesda-ronde5?expand=1

## 3. Verifikasi Gabungan Nol-Konflik & Uji Staging HTTP Nyata

Dijalankan pada cabang sementara `tmp/uji-staging-labkesda-r5` dari `origin/main` (`a53e2cd`, cabang sementara sudah dihapus):
- **Merge berurutan PR 1 → PR 2 → PR 3:** **0 konflik** (`ZERO_CONFLICTS_OK`; `internal/modules/labkesda/handlers.go` auto-merge bersih).
- **Pemeriksaan kode gabungan:**
  - `gofmt -l .` → bersih (`GOFMT_OK`)
  - `go vet ./...` → lulus (`GOVET_OK`)
  - `golangci-lint run ./internal/modules/labkesda/... ./cmd/server/...` → `0 issues` (`LINT_OK`)
  - `gosec -quiet ./internal/modules/labkesda/... ./cmd/server/...` → lulus (`GOSEC_OK`)
  - `go test -race -count=1 ./internal/modules/labkesda/...` → `ok` (`157.676s`)
  - `go test -race -count=1 -run TestLabkesda ./cmd/server/...` → `ok` (`21.176s`)
  - `go build -o /tmp/rme-labkesda-r5-staging ./cmd/server` → `COMBINED_BUILD_OK`
- **Uji staging HTTP nyata (`127.0.0.1:18080`, `APP_ENV=staging APP_SATUSEHAT=mati`, tanpa `DATABASE_URL`, sandi & PIN uji hanya di memori):**
  - `rbac_7_akun_dan_denied_pr308=OK` (6 akun non-Labkesda `403` pada `/labkesda`; `lab1` `403` pada `/labkesda/spesimen/RAHASIA-NIK-9999000000000008`; `/rme/admin/jejak` tidak membocorkan nilai rahasia path)
  - `beranda_bantuan_dan_csp=OK` (tombol bantuan `?`, subjudul baru, bersih dari `<script>`/`<style>`/`style=`/`on*=`/`javascript:`)
  - `beranda_ditolak_alasan=OK` (spesimen rujukan `P-0008` yang ditolak menampilkan `Alasan: Sampel hemolisis staging` di `/labkesda?status=DITOLAK`)
  - `cetak_kritis_rujukan_dan_pdf_link=OK` (spesimen rujukan `P-0007` GDS `450` divalidasi lalu `/cetak` menampilkan nilai rujukan `70`–`139`, `(Kritis tinggi)`, `Terdapat nilai kritis`, tautan `Unduh PDF ber-QR`, tanpa teks usang `menyusul`, bersih CSP)
  - Server dimatikan bersih (`port_18080_after=CLOSED`), biner sementara dihapus (`bin_removed=YES`).

## 4. Pemisahan Jujur: Sudah Diuji vs Belum Terverifikasi

- **Sudah diuji di VM ini:**
  - `gofmt`, `go vet`, `golangci-lint` (`0 issues`), `gosec`, `go test -race` untuk masing-masing PR 1–3 serta gabungan nol-konflik.
  - Uji HTTP staging nyata lintas 7 akun di `127.0.0.1:18080` (`CLOSED`, biner dihapus).
  - Tinjauan independen sub-agen `research`: **PR 1–3 seluruhnya `SETUJU`**.
- **Belum terverifikasi:**
  - CI GitHub Actions untuk 4 PR Ronde 5 (baru berjalan setelah PR dibuka dari tautan compare).
  - Uji PostgreSQL langsung (`DATABASE_URL_UJI`) untuk alur fallback `Store.ubah` (berjalan otomatis pada job `migrasi` di CI GitHub Actions).
  - Kompilasi PDF fisik `typst` nyata pada mesin ini (biner `typst` tidak terpasang di VM; sudah teruji pada CI PR `#351`).
  - `gazali-arch/rme-kapuas-referensi`: masih belum diperiksa ulang di ronde ini apakah sudah dapat diakses akun `pranklemper-ship-it`.

## 5. Temuan di Luar Wilayah & Catatan Non-Blocking

1. **Temuan keamanan di luar wilayah Labkesda (dari peninjau PR 1):** `internal/platform/auth/middleware.go` (baris `102`, `117`, `129`) masih mencatat `r.Method+" "+r.URL.Path` untuk `DENIED` di lapisan middleware (sebelum `http.ServeMux` mengisi `r.Pattern`). Tidak disentuh di ronde ini; disarankan ditangani lewat PR terpisah di wilayah `platform/auth`.
2. **Catatan non-blocking PR 2:** bila spesimen >90 hari yang masih berstatus aktif diubah lewat fallback DB, spesimen tersebut disimpan ke cache memori `s.data` agar terlihat di antrean. Bila ingin cache 90 hari tetap ketat untuk spesimen final lama, promosi ke `s.data` kelak dapat dibatasi hanya bila `!x.Final()`.
3. **Catatan non-blocking PR 3:** pada `isiDetailCetak`, bila suatu kode tes sudah tidak ada di katalog/daftar tarif, barisnya dilewati (mengikuti perilaku lama `p.Tes`), berbeda dengan `dokumen/labkesda.go` yang tetap mencetak kode mentah dengan default `Sensitif: true`.

## 6. Menunggu Keputusan Zali

1. **`LK-26` (`TBC/BTA`) di `data/tarif/tarif-labkesda.csv`:** apakah perlu ditandai `sensitif=ya` agar ditahan dari verifikasi QR publik lapis kedua.
2. **Daftar Keputusan `#8`:** nilai rujukan alat Labkesda per pemeriksaan dari PJ Laboratorium.
3. **Daftar Keputusan `#11`:** alur setor retribusi pasien mandiri ke kas daerah & snapshot tarif kuitansi.
4. **Daftar Keputusan `#12`:** apakah konsultasi dokter umum di Labkesda dicatat dalam aplikasi.
5. **Tindak lanjut temuan `internal/platform/auth/middleware.go:102,117,129`:** apakah perlu dibuatkan PR terpisah oleh agen/sesi yang memegang `internal/platform/auth`.
