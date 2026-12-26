package labkesda

import (
	"context"
	"errors"
	"strings"

	"github.com/gazali-arch/rme-kapuas-app/internal/platform/audit"
)

// Daftar periksa validasi hasil sebelum PJ Laboratorium menandatangani dengan PIN. Butirnya disusun dengan kata-kata
// sendiri dari tuntutan KMK HK.01.07/MENKES/2011/2022 tentang Standar Akreditasi Laboratorium Kesehatan (Standar MI 3,
// MI 4, dan PM 1: pemantauan paska analitik, laporan hasil, serta verifikasi dan validasi hasil oleh petugas terlatih).
// Versi diganti bila butirnya berubah.
const VersiCeklis = "ceklis-validasi 2026.1"

// ItemCeklis adalah satu butir daftar periksa.
type ItemCeklis struct{ Kode, Tahap, Teks string }

// CeklisValidasi adalah butir yang wajib dicentang seluruhnya sebelum validasi.
var CeklisValidasi = []ItemCeklis{
	{"pra1", "Pra-analitik", "Identitas pasien sesuai dengan label spesimen dan permintaan pemeriksaan."},
	{"pra2", "Pra-analitik", "Kondisi spesimen tercatat dan layak diperiksa."},
	{"pra3", "Pra-analitik", "Tanggal dan jam spesimen diterima tercatat."},
	{"ana1", "Analitik", "Reagen dan alat yang dipakai masih berlaku dan berfungsi baik."},
	{"ana2", "Analitik", "Bahan kontrol mutu pada hari pemeriksaan berada dalam batas yang dapat diterima."},
	{"ana3", "Analitik", "Bila ada pengenceran atau perhitungan manual, perhitungannya benar."},
	{"pas1", "Pasca-analitik", "Setiap pemeriksaan yang diminta ada hasilnya, dengan satuan yang benar."},
	{"pas2", "Pasca-analitik", "Nilai rujukan yang dipakai tercantum dan sesuai umur serta jenis kelamin."},
	{"pas3", "Pasca-analitik", "Nilai kritis, bila ada, sudah dikonfirmasi dan segera dilaporkan kepada pengirim atau dokter."},
	{"pas4", "Pasca-analitik", "Nama petugas pemeriksa dan validator tercatat jelas."},
}

// Galat daftar periksa dan atribut spesimen.
var (
	ErrCeklis  = errors.New("centang semua butir daftar periksa validasi sebelum menyerahkan hasil")
	ErrRujukan = errors.New("nilai rujukan hanya untuk pemeriksaan pasien mandiri dan paling banyak 40 huruf")
)

// TerimaKondisi mencatat spesimen diterima beserta kondisinya (mis. baik, hemolisis, volume kurang), maksimal 60 huruf.
// Kondisi kosong dicatat sebagai "tidak dicatat".
func (s *Store) TerimaKondisi(ctx context.Context, kode, kondisi, olehNama string, oleh audit.Pelaku) (Spesimen, error) {
	kondisi = strings.TrimSpace(kondisi)
	if r := []rune(kondisi); len(r) > 60 {
		kondisi = string(r[:60])
	}
	x, err := s.ubah(ctx, kode, func(x *Spesimen) error {
		if x.Status != StatusDikirim {
			return ErrStatus
		}
		if x.Mandiri && x.Bayar == nil {
			return ErrBelumBayar
		}
		x.Kondisi = kondisi
		cat := "kondisi spesimen: tidak dicatat"
		if kondisi != "" {
			cat = "kondisi spesimen: " + kondisi
		}
		s.langkah(x, StatusDiterima, olehNama, cat)
		return nil
	})
	if err == nil {
		s.rj.Lk.Catat(oleh, "UPDATE spesimen diterima", x.Kode)
	}
	return x, err
}

// AturRujukan menyimpan nilai rujukan yang dipakai analis untuk tiap pemeriksaan pasien mandiri (disalin dari formulir
// alat atau reagen). Pemeriksaan rujukan Puskesmas memakai nilai rujukan katalog dan tidak memakai fungsi ini.
func (s *Store) AturRujukan(ctx context.Context, kode string, rujukan map[string]string, oleh audit.Pelaku) (Spesimen, error) {
	s.validasiMu.Lock()
	defer s.validasiMu.Unlock()
	x, err := s.ubah(ctx, kode, func(x *Spesimen) error {
		if !x.Mandiri {
			return ErrRujukan
		}
		if x.Status != StatusDiterima && x.Status != StatusDiperiksa {
			return ErrStatus
		}
		baru := map[string]string{}
		for _, k := range x.Tes {
			v := strings.TrimSpace(rujukan[k])
			if len([]rune(v)) > 40 {
				return ErrRujukan
			}
			if v != "" {
				baru[k] = v
			}
		}
		x.Rujukan = baru
		return nil
	})
	if err == nil {
		s.rj.Lk.Catat(oleh, "UPDATE nilai rujukan spesimen", x.Kode)
	}
	return x, err
}

// ValidasiTerperiksa memvalidasi spesimen hanya bila seluruh butir CeklisValidasi dicentang (kunci butir pada dicentang).
// Urutan pemeriksaan: status dan kelengkapan hasil lebih dulu, lalu daftar periksa.
func (s *Store) ValidasiTerperiksa(ctx context.Context, kode string, dicentang map[string]bool, olehNama string, oleh audit.Pelaku) (Spesimen, error) {
	cur, ok := s.Ambil(kode)
	if !ok {
		return Spesimen{}, ErrTidakAda
	}
	if cur.Status != StatusDiperiksa {
		if cur.Status == StatusDiterima {
			return Spesimen{}, ErrBelumLengkap
		}
		return Spesimen{}, ErrStatus
	}
	for _, it := range CeklisValidasi {
		if !dicentang[it.Kode] {
			return Spesimen{}, ErrCeklis
		}
	}
	return s.validasi(ctx, cur.Kode, "daftar periksa validasi lengkap ("+VersiCeklis+")", olehNama, oleh)
}

// IsiHasilMandiri menyimpan hasil pemeriksaan, nilai rujukan, dan catatan pasien mandiri dalam satu perubahan atomik.
// Bila ada satu hasil atau nilai rujukan yang tidak sah, tidak ada perubahan status maupun data yang tersimpan.
func (s *Store) IsiHasilMandiri(ctx context.Context, kode string, nilai, rujukan map[string]string, catatan, olehNama string, oleh audit.Pelaku) (Spesimen, error) {
	s.validasiMu.Lock()
	defer s.validasiMu.Unlock()
	x, err := s.ubah(ctx, kode, func(x *Spesimen) error {
		if !x.Mandiri {
			return ErrBukanMandiri
		}
		if x.Status != StatusDiterima && x.Status != StatusDiperiksa {
			return ErrStatus
		}
		hasil := map[string]string{}
		rujBaru := map[string]string{}
		for _, k := range x.Tes {
			v := strings.TrimSpace(nilai[k])
			if v != "" {
				if _, ok := s.tarifByKode(k); !ok {
					return ErrTesTidak
				}
				if len([]rune(v)) > 60 {
					return ErrHasilPanjang
				}
				hasil[k] = v
			}
			rv := strings.TrimSpace(rujukan[k])
			if len([]rune(rv)) > 40 {
				return ErrRujukan
			}
			if rv != "" {
				rujBaru[k] = rv
			}
		}
		x.Hasil = hasil
		x.Rujukan = rujBaru
		if r := []rune(strings.TrimSpace(catatan)); len(r) > 500 {
			x.Catatan = string(r[:500])
		} else {
			x.Catatan = strings.TrimSpace(catatan)
		}
		lengkap := len(hasil) == len(x.Tes)
		switch {
		case lengkap && x.Status == StatusDiterima:
			s.langkah(x, StatusDiperiksa, olehNama, "")
		case !lengkap && x.Status == StatusDiperiksa:
			s.langkah(x, StatusDiterima, olehNama, "hasil dibuka kembali")
		}
		return nil
	})
	if err == nil {
		s.rj.Lk.Catat(oleh, "UPDATE hasil spesimen", x.Kode)
	}
	return x, err
}
