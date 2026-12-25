package apotek_test

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/gazali-arch/rme-kapuas-app/internal/modules/apotek"
	"github.com/gazali-arch/rme-kapuas-app/internal/modules/rajal"
	"github.com/gazali-arch/rme-kapuas-app/internal/platform/audit"
	"github.com/gazali-arch/rme-kapuas-app/internal/platform/auth"
)

// TestJejakTanpaIsiApotek mengunci kebijakan PR #308 pada alur Apotek (disperse, LPLPO, ekspor,
// distribusi Pustu, SBBK, koreksi SBBK, dan impor stok) tanpa mengubah format target persediaan stok.go.
func TestJejakTanpaIsiApotek(t *testing.T) {
	_, s, lk, mux, kfa := siapkanApotekHTTP(t)
	ctx := context.Background()
	now := s.Now()
	bulan := now.Format("2006-01")
	unit := auth.DemoPustuUnit
	desa := auth.DemoPustuDesa

	const (
		catatanUnitRahasia   = "CATATAN-APOTEK-RAHASIA-801"
		catatanGFKRahasia    = "CATATAN-GFK-RAHASIA-802"
		alasanKoreksiRahasia = "ALASAN-KOREKSI-RAHASIA-803"
		alasanOpnameRahasia  = "ALASAN-OPNAME-RAHASIA-804"
		namaPasienRahasia    = "Paulus Dummy"
		nikRahasia           = "9999000000000008"
		rmRahasia            = "RM-100008"
	)

	olehApo := audit.Pelaku{UserID: "u-apo", FacilityID: unit, Peran: "apoteker_unit"}
	olehGFK := audit.Pelaku{UserID: "u-gfk", FacilityID: apotek.UnitGFK, Peran: "gfk"}
	olehPustu := audit.Pelaku{UserID: "u-pustu", FacilityID: unit, Peran: "nakes_pustu"}

	b, err := s.Terima(ctx, apotek.PenerimaanStok{
		Unit: unit, KFA: kfa, Nama: "Obat Audit Apotek", Batch: "AUDAPO1", ED: now.AddDate(1, 0, 0), Jumlah: 400, Sumber: "GFK Kabupaten", OlehNama: "Apt",
	}, olehApo)
	if err != nil {
		t.Fatalf("Terima: %v", err)
	}
	if err := s.Koreksi(ctx, unit, b.ID, 390, apotek.JenisKoreksi, alasanOpnameRahasia, "Apt", olehApo); err != nil {
		t.Fatalf("Koreksi: %v", err)
	}
	if _, err := s.Serahkan(ctx, apotek.Permintaan{
		Unit: unit, VID: "V-APO-901", VisitedAt: now, Resep: []rajal.Resep{{Kfa: kfa, Nama: "Obat Audit Apotek", Jumlah: 350}},
		Telaah: []string{"administratif", "farmasetik", "klinis"}, Penerima: namaPasienRahasia + " " + rmRahasia,
		Catatan: "Catatan serah rahasia", OlehID: "u-apo", Nama: "Apt", Peran: "apoteker_unit",
	}, olehApo); err != nil {
		t.Fatalf("Serahkan: %v", err)
	}

	// Distribusi Pustu (kirim & terima).
	if _, err := s.Terima(ctx, apotek.PenerimaanStok{
		Unit: unit, KFA: kfa, Nama: "Obat Audit Apotek", Batch: "AUDPST1", ED: now.AddDate(1, 0, 0), Jumlah: 25, Sumber: "GFK Kabupaten", OlehNama: "Apt",
	}, olehApo); err != nil {
		t.Fatalf("Terima pustu batch: %v", err)
	}
	var batchPustuID int64
	for _, x := range s.Stok(unit) {
		if x.Batch == "AUDPST1" {
			batchPustuID = x.ID
		}
	}
	dist, err := s.Kirim(ctx, unit, desa, map[int64]int{batchPustuID: 10}, "Apt", olehApo)
	if err != nil {
		t.Fatalf("Kirim Pustu: %v", err)
	}
	if err := s.TerimaKiriman(ctx, unit, desa, dist.ID, "Nakes Pustu", olehPustu); err != nil {
		t.Fatalf("TerimaKiriman Pustu: %v", err)
	}

	// LPLPO pengajuan & persetujuan dengan catatan bebas.
	if _, err := s.AjukanLPLPO(ctx, unit, bulan, catatanUnitRahasia+" "+nikRahasia, "Apt", olehApo); err != nil {
		t.Fatalf("AjukanLPLPO: %v", err)
	}
	if _, err := s.SetujuiLPLPO(ctx, unit, bulan, map[string]int{kfa: 10}, catatanGFKRahasia, "GFK", olehGFK); err != nil {
		t.Fatalf("SetujuiLPLPO: %v", err)
	}

	// SBBK dan koreksi SBBK dengan alasan bebas.
	sb, err := s.KirimSBBK(ctx, apotek.PermintaanSBBK{Asal: apotek.UnitGFK, Tujuan: unit, Jumlah: map[string]int{kfa: 5}, OlehNama: "GFK"}, olehGFK)
	if err != nil {
		t.Fatalf("KirimSBBK: %v", err)
	}
	if _, err := s.KoreksiSBBK(ctx, sb.Nomor, alasanKoreksiRahasia, "GFK", olehGFK); err != nil {
		t.Fatalf("KoreksiSBBK: %v", err)
	}

	// Pratinjau impor Excel dan ekspor HTTP (LPLPO CSV/XLSX, peringatan stok XLSX).
	xlsx := buatXLSXUji(t, kolomTemplatUji, [][]string{
		{"Obat Audit Impor", kfa, "AUDIMP1", now.AddDate(1, 0, 0).Format("2006-01-02"), "5", "GFK Kabupaten", "DOK-AUD"},
	})
	if _, err := s.PratinjauImporStok(ctx, bytes.NewReader(xlsx), "audit-apotek.xlsx", unit, "Apt", now, olehApo); err != nil {
		t.Fatalf("PratinjauImporStok: %v", err)
	}
	sess := auth.Session{UserID: "u-apo", Nama: "Apt", Aktif: auth.Penugasan{Peran: "apoteker_unit", FacilityID: unit}}
	for _, path := range []string{
		"/rme/apotek/lplpo.csv?bulan=" + url.QueryEscape(bulan),
		"/rme/apotek/lplpo.xlsx?bulan=" + url.QueryEscape(bulan),
		"/rme/apotek/peringatan.xlsx",
	} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req = req.WithContext(auth.WithSession(req.Context(), sess))
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("GET %s = %d, want 200", path, w.Code)
		}
	}

	var entri []audit.Entri
	for _, fid := range []string{"", unit, apotek.UnitGFK} {
		entri = append(entri, lk.Jejak(fid, 200)...)
	}
	if len(entri) == 0 {
		t.Fatal("jejak audit kosong")
	}
	wajib := map[string]bool{
		"DISPENSE obat":               false,
		"DISTRIBUSI obat ke Pustu":    false,
		"TERIMA kiriman obat Pustu":   false,
		"pengajuan LPLPO":             false,
		"APPROVE pengajuan LPLPO":     false,
		"CREATE SBBK":                 false,
		"CREATE SBBK koreksi":         false,
		"EXPORT_DATA LPLPO":           false,
		"EXPORT_DATA peringatan stok": false,
		"IMPORT_EXCEL pratinjau stok": false,
	}
	terlarang := []string{
		catatanUnitRahasia, catatanGFKRahasia, alasanKoreksiRahasia, alasanOpnameRahasia,
		"Catatan serah rahasia", namaPasienRahasia, nikRahasia, rmRahasia, "B20",
	}
	for _, e := range entri {
		baris := e.Aksi + " | " + e.Target
		for _, larang := range terlarang {
			if strings.Contains(baris, larang) {
				t.Errorf("entri audit memuat isi terlarang %q: %s", larang, baris)
			}
		}
		for k := range wajib {
			if strings.Contains(e.Aksi, k) {
				wajib[k] = true
			}
		}
		if e.Aksi == "DISPENSE obat" && e.Target != "V-APO-901" {
			t.Errorf("DISPENSE obat target = %q, want V-APO-901", e.Target)
		}
		if e.Aksi == "CREATE SBBK" || e.Aksi == "CREATE SBBK koreksi" {
			samar := audit.SamarkanEntri(e)
			if !strings.Contains(samar.Target, sb.Nomor) {
				t.Errorf("audit.SamarkanEntri menyamarkan nomor SBBK pada %q -> %q", e.Target, samar.Target)
			}
			if e.Aksi == "CREATE SBBK koreksi" && !strings.Contains(samar.Target, "SBBK-KOR/GFK/") {
				t.Errorf("audit.SamarkanEntri menyamarkan nomor SBBK-KOR pada %q -> %q", e.Target, samar.Target)
			}
		}
	}
	for k, ada := range wajib {
		if !ada {
			t.Errorf("jejak audit tidak memuat aksi wajib %q", k)
		}
	}
}
