package labkesda

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/gazali-arch/rme-kapuas-app/internal/modules/loket"
	"github.com/gazali-arch/rme-kapuas-app/internal/platform/audit"
)

// Mandiri mendaftarkan pasien yang datang sendiri ke Labkesda (tanpa rujukan Puskesmas) untuk pemeriksaan menurut
// tarif Labkesda. Spesimen berstatus DIKIRIM (menunggu pembayaran dan pengambilan sampel). Dokter pengirim boleh kosong.
func (s *Store) Mandiri(ctx context.Context, p loket.Pasien, pengirim string, tes []string, olehNama string, oleh audit.Pelaku) (Spesimen, error) {
	if p.ID == "" {
		return Spesimen{}, ErrPasienMandiri
	}
	if len(tes) == 0 {
		return Spesimen{}, ErrTesKosong
	}
	pengirim = strings.TrimSpace(pengirim)
	if r := []rune(pengirim); len(r) > 100 {
		pengirim = string(r[:100])
	}
	now := s.now()
	s.mu.Lock()
	pilih := map[string]bool{}
	var urut []string
	total := 0
	for _, k := range tes {
		t, ok := s.tarifByKode(k)
		if !ok {
			s.mu.Unlock()
			return Spesimen{}, ErrTesTidak
		}
		if !pilih[k] {
			pilih[k] = true
			urut = append(urut, k)
			total += t.Tarif
		}
	}
	sort.Strings(urut)
	sp := Spesimen{UnitAsal: UnitLabkesda, NamaSamar: p.NamaSamar(), JK: p.JK, Umur: p.Umur(now), Tes: urut, Status: StatusDikirim, Dibuat: now,
		Mandiri: true, NoRM: p.NoRM, Pengirim: pengirim, Tagihan: total,
		Riwayat: []Langkah{{Status: StatusDikirim, Waktu: now, Oleh: olehNama, Catatan: "pasien mandiri terdaftar"}}}
	simpan := s.simpan
	if simpan == nil {
		tahun := now.In(loket.WIB).Year()
		s.urut[tahun]++
		sp.Kode = kodeSpesimen(tahun, s.urut[tahun])
		cp := sp.salin()
		s.data[sp.Kode] = &cp
		s.mu.Unlock()
		s.rj.Lk.Catat(oleh, "CREATE spesimen pasien mandiri", sp.Kode+" "+p.ID)
		return sp.salin(), nil
	}
	s.mu.Unlock()

	kode, err := simpan.Baru(ctx, sp)
	if err != nil {
		return Spesimen{}, fmt.Errorf("simpan spesimen mandiri: %w", err)
	}
	sp.Kode = kode
	cp := sp.salin()
	s.mu.Lock()
	s.data[sp.Kode] = &cp
	s.mu.Unlock()
	s.rj.Lk.Catat(oleh, "CREATE spesimen pasien mandiri", sp.Kode+" "+p.ID)
	return sp.salin(), nil
}

// Bayar mencatat penerimaan retribusi tunai pasien mandiri sebesar tagihan. Pengambilan sampel baru boleh setelah ini.
func (s *Store) Bayar(ctx context.Context, kode, olehNama string, oleh audit.Pelaku) (Spesimen, error) {
	x, err := s.ubah(ctx, kode, func(x *Spesimen) error {
		if !x.Mandiri {
			return ErrBukanMandiri
		}
		if x.Bayar != nil {
			return ErrSudahBayar
		}
		if x.Status != StatusDikirim {
			return ErrStatus
		}
		now := s.now()
		x.Bayar = &Pembayaran{Waktu: now, Oleh: olehNama, Jumlah: x.Tagihan}
		x.Riwayat = append(x.Riwayat, Langkah{Status: x.Status, Waktu: now, Oleh: olehNama, Catatan: fmt.Sprintf("retribusi Rp%d diterima tunai", x.Tagihan)})
		return nil
	})
	if err == nil {
		s.rj.Lk.Catat(oleh, "PAYMENT retribusi lab mandiri", x.Kode)
	}
	return x, err
}
