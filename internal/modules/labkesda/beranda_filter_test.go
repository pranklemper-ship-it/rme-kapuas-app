package labkesda

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/gazali-arch/rme-kapuas-app/internal/platform/audit"
)

type mockPenyimpanFallback struct {
	data map[string]Spesimen
}

func (m mockPenyimpanFallback) Baru(_ context.Context, _ Spesimen) (string, error) {
	return "", ErrBerubah
}
func (m mockPenyimpanFallback) Ubah(_ context.Context, _ Spesimen, _ string) error {
	return ErrBerubah
}
func (m mockPenyimpanFallback) Muat(_ context.Context, _ time.Time) ([]Spesimen, error) {
	return nil, nil
}
func (m mockPenyimpanFallback) AmbilByKode(_ context.Context, kode string) (Spesimen, bool, error) {
	x, ok := m.data[kode]
	return x, ok, nil
}
func (m mockPenyimpanFallback) MuatPeriode(_ context.Context, dari, sampai time.Time) ([]Spesimen, error) {
	if m.data == nil {
		return nil, ErrBerubah
	}
	var out []Spesimen
	for _, x := range m.data {
		if !x.Dibuat.Before(dari) && x.Dibuat.Before(sampai) {
			out = append(out, x)
		}
	}
	return out, nil
}

func TestBerandaFilterAsalStatusDanPencarian(t *testing.T) {
	b := siapkan(t)
	ctx := context.Background()
	lab := sesi(PeranLab, UnitLabkesda)
	olehLab := audit.Pelaku{UserID: "u-lab", Peran: PeranLab, FacilityID: UnitLabkesda}
	unitB := b.lk.UnitByID("pkm-selat")
	olehB := audit.Pelaku{UserID: "u-b", Peran: PeranLab, FacilityID: unitB.ID}

	// Buat 1 spesimen ditolak di unitB dan 1 spesimen pasien mandiri.
	kB, err := b.lk.DaftarKunjungan(unitB, "P-0002", "UMUM", "dr. Contoh B", "UMUM", "Sakit", olehB)
	if err != nil {
		t.Fatal(err)
	}
	if err := b.s.rj.Simpan(kB.ID, "penunjang", nil, map[string][]string{"lab": {"GDS"}}, olehB); err != nil {
		t.Fatal(err)
	}
	spTolak, err := b.s.Rujuk(ctx, unitB.ID, kB.ID, []string{"GDS"}, "Analis B", olehB)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.s.Tolak(ctx, spTolak.Kode, "Hemolisis berat", "Analis", olehLab); err != nil {
		t.Fatal(err)
	}
	pas, _ := b.lk.PasienByID("P-0003")
	spMandiri, err := b.s.Mandiri(ctx, pas, "", []string{"LK-01"}, "Loket", olehLab)
	if err != nil {
		t.Fatal(err)
	}

	tautan := func(k string) string { return `href="/labkesda/spesimen/` + k + `"` }

	// 1. Tanpa filter menampilkan ketiga spesimen (total=3), subjudul diperbarui, dan tombol bantuan ?.
	code, body := b.get("/labkesda", lab)
	if code != http.StatusOK || !strings.Contains(body, "Semua (3)") || !strings.Contains(body, "Ditolak (1)") {
		t.Fatalf("beranda awal salah (code=%d)", code)
	}
	for _, want := range []string{"Rujukan spesimen Puskesmas &amp; pasien mandiri", "Panduan alur kerja Labkesda", "Bantuan ruang kerja Labkesda"} {
		if !strings.Contains(body, want) {
			t.Errorf("beranda awal kurang %q", want)
		}
	}
	lowBeranda := strings.ToLower(body)
	if strings.Contains(lowBeranda, "onclick=") || strings.Contains(lowBeranda, "style=") || strings.Contains(lowBeranda, "<style") || adaScriptInline(body) {
		t.Error("beranda tidak boleh memuat script/style/handler inline (CSP)")
	}
	for _, k := range []string{b.kode, spTolak.Kode, spMandiri.Kode} {
		if !strings.Contains(body, tautan(k)) {
			t.Errorf("beranda awal kurang %s", k)
		}
	}

	// 2. Filter status=DITOLAK hanya memuat spTolak beserta alasan penolakan.
	code, body = b.get("/labkesda?status=DITOLAK", lab)
	if code != http.StatusOK || !strings.Contains(body, tautan(spTolak.Kode)) || strings.Contains(body, tautan(b.kode)) || strings.Contains(body, tautan(spMandiri.Kode)) {
		t.Errorf("filter status=DITOLAK salah (code=%d)", code)
	}
	if !strings.Contains(body, "Alasan: Hemolisis berat") {
		t.Error("tab DITOLAK harus menampilkan alasan penolakan")
	}
	if !strings.Contains(body, "menampilkan 1 dari 3 spesimen") {
		t.Error("keterangan jumlah tersaring tidak tampil")
	}

	// 3. Status tidak dikenal jatuh kembali ke semua.
	code, body = b.get("/labkesda?status=NGAWUR", lab)
	if code != http.StatusOK || !strings.Contains(body, tautan(b.kode)) || !strings.Contains(body, tautan(spTolak.Kode)) || !strings.Contains(body, tautan(spMandiri.Kode)) {
		t.Errorf("status tidak dikenal seharusnya menampilkan semua (code=%d)", code)
	}

	// 4. Filter asal=mandiri, asal=rujukan, dan asal=pkm-selat.
	code, body = b.get("/labkesda?asal=mandiri", lab)
	if code != http.StatusOK || !strings.Contains(body, tautan(spMandiri.Kode)) || strings.Contains(body, tautan(b.kode)) || strings.Contains(body, tautan(spTolak.Kode)) {
		t.Errorf("filter asal=mandiri salah (code=%d)", code)
	}
	code, body = b.get("/labkesda?asal=rujukan", lab)
	if code != http.StatusOK || !strings.Contains(body, tautan(b.kode)) || !strings.Contains(body, tautan(spTolak.Kode)) || strings.Contains(body, tautan(spMandiri.Kode)) {
		t.Errorf("filter asal=rujukan salah (code=%d)", code)
	}
	code, body = b.get("/labkesda?asal="+url.QueryEscape(unitB.ID), lab)
	if code != http.StatusOK || !strings.Contains(body, tautan(spTolak.Kode)) || strings.Contains(body, tautan(b.kode)) || strings.Contains(body, tautan(spMandiri.Kode)) {
		t.Errorf("filter asal=%s salah (code=%d)", unitB.ID, code)
	}

	// 5. Pencarian q tidak dicatat ke audit_logs dan empty state memuat Reset filter.
	code, body = b.get("/labkesda?q="+url.QueryEscape(spMandiri.Kode), lab)
	if code != http.StatusOK || !strings.Contains(body, tautan(spMandiri.Kode)) || strings.Contains(body, tautan(b.kode)) {
		t.Errorf("pencarian kode salah (code=%d)", code)
	}
	code, body = b.get("/labkesda?q=KODE-TIDAK-ADA-XYZ", lab)
	if code != http.StatusOK || !strings.Contains(body, "Reset filter") {
		t.Errorf("empty state kurang tautan Reset filter (code=%d)", code)
	}
	if strings.Contains(b.jejak(), "KODE-TIDAK-ADA-XYZ") {
		t.Error("kata kunci pencarian q tidak boleh tercatat di audit_logs")
	}
}

func TestAmbilFallbackDatabaseLama(t *testing.T) {
	b := siapkan(t)
	kodeLama := "LAB-2024-0099"
	spLama := Spesimen{Kode: kodeLama, UnitAsal: "pkm-mantangai", Status: StatusSelesai, Tes: []string{"GDS"}}
	b.s.simpan = mockPenyimpanFallback{data: map[string]Spesimen{kodeLama: spLama}}

	got, ok := b.s.Ambil(" " + strings.ToLower(kodeLama) + " ")
	if !ok || got.Kode != kodeLama || got.Status != StatusSelesai {
		t.Fatalf("fallback Ambil(%s) = %+v ok=%v, want ditemukan", kodeLama, got, ok)
	}
	// Pastikan hasil fallback tidak mencemari cache memori 90 hari / TotalSpesimen beranda.
	if len(b.s.Daftar("")) != 1 {
		t.Fatalf("fallback tidak boleh menambah isi Daftar memori: len=%d, want 1", len(b.s.Daftar("")))
	}
	if _, ok := b.s.Ambil("LAB-1999-0001"); ok {
		t.Error("kode yang tidak ada di memori maupun DB harus mengembalikan false")
	}
	if _, ok := b.s.Ambil("   "); ok {
		t.Error("kode kosong harus mengembalikan false")
	}
	// Pastikan halaman detail HTTP juga dapat membuka spesimen lama via fallback.
	if code, body := b.get("/labkesda/spesimen/"+kodeLama, sesi(PeranLab, UnitLabkesda)); code != http.StatusOK || !strings.Contains(body, kodeLama) {
		t.Errorf("GET detail spesimen fallback = %d, want 200", code)
	}
}

func TestDaftarPeriodeMemoriDanFallbackDB(t *testing.T) {
	b := siapkan(t)
	ctx := context.Background()
	now := b.lk.Now()

	// Mode memori: menyaring [dari, sampai) dengan dariDB=false.
	memList, dariDB, err := b.s.DaftarPeriode(ctx, now.Add(-time.Hour), now.Add(time.Hour))
	if err != nil || dariDB || len(memList) != 1 || memList[0].Kode != b.kode {
		t.Fatalf("DaftarPeriode memori = len=%d dariDB=%v err=%v", len(memList), dariDB, err)
	}
	kosong, dariDB, err := b.s.DaftarPeriode(ctx, now.AddDate(0, -6, 0), now.AddDate(0, -5, 0))
	if err != nil || dariDB || len(kosong) != 0 {
		t.Fatalf("DaftarPeriode memori kosong = len=%d dariDB=%v err=%v", len(kosong), dariDB, err)
	}

	// Mode DB (melampaui 90 hari): membaca langsung lewat MuatPeriode dengan dariDB=true.
	lama := now.AddDate(0, -7, 0)
	spLama := Spesimen{Kode: "LAB-2025-0777", UnitAsal: "pkm-mantangai", Status: StatusSelesai, Dibuat: lama}
	spBatas := Spesimen{Kode: "LAB-2025-0778", UnitAsal: "pkm-mantangai", Status: StatusSelesai, Dibuat: lama.Add(time.Hour)}
	b.s.simpan = mockPenyimpanFallback{data: map[string]Spesimen{
		spLama.Kode:  spLama,
		spBatas.Kode: spBatas,
	}}
	dbList, dariDB, err := b.s.DaftarPeriode(ctx, lama, lama.Add(time.Hour))
	if err != nil || !dariDB || len(dbList) != 1 || dbList[0].Kode != spLama.Kode {
		t.Fatalf("DaftarPeriode DB = %+v dariDB=%v err=%v, want hanya %s", dbList, dariDB, err, spLama.Kode)
	}

	// Galat DB dikembalikan terbungkus.
	b.s.simpan = mockPenyimpanFallback{data: nil}
	if _, _, err := b.s.DaftarPeriode(ctx, lama, lama.Add(time.Hour)); err == nil {
		t.Error("galat MuatPeriode harus dikembalikan")
	}
}
