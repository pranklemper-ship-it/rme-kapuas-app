package gfk

import (
	"bytes"
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/gazali-arch/rme-kapuas-app/internal/modules/apotek"
	"github.com/gazali-arch/rme-kapuas-app/internal/modules/rajal"
	"github.com/gazali-arch/rme-kapuas-app/internal/platform/audit"
)

// TestJejakTanpaIsiGFK mengunci kebijakan PR #308 pada seluruh alur GFK:
// catatan LPLPO, alasan koreksi SBBK, dan identitas pasien tidak pernah masuk ke audit_logs,
// serta nomor dokumen SBBK/SBBK-KOR tetap utuh saat melewati audit.SamarkanEntri.
func TestJejakTanpaIsiGFK(t *testing.T) {
	b := siapkan(t)
	ctx := context.Background()
	now := b.s.Now()
	bulan := now.Format("2006-01")
	unit := b.lk.Units[0].ID

	const (
		catatanUnitRahasia   = "CATATAN-UNIT-RAHASIA-901"
		catatanGFKRahasia    = "CATATAN-GFK-RAHASIA-902"
		alasanKoreksiRahasia = "ALASAN-KOREKSI-RAHASIA-903"
		namaPasienRahasia    = "Paulus Dummy"
		nikRahasia           = "9999000000000008"
		rmRahasia            = "RM-100008"
	)

	olehApo := audit.Pelaku{UserID: "u-apo", FacilityID: unit, Peran: "apoteker_unit"}
	if _, err := b.s.Terima(ctx, apotek.PenerimaanStok{
		Unit: unit, KFA: b.kfa, Nama: "Obat Audit GFK", Batch: "AUDGFK1", ED: now.AddDate(1, 0, 0), Jumlah: 100, Sumber: "GFK Kabupaten", OlehNama: "Apt",
	}, olehApo); err != nil {
		t.Fatalf("Terima: %v", err)
	}
	if _, err := b.s.Serahkan(ctx, apotek.Permintaan{
		Unit: unit, VID: "V-AUD-1", VisitedAt: now, Resep: []rajal.Resep{{Kfa: b.kfa, Nama: "Obat Audit GFK", Jumlah: 350}},
		Telaah: []string{"administratif", "farmasetik", "klinis"}, Penerima: namaPasienRahasia + " " + rmRahasia, OlehID: "u-apo", Nama: "Apt", Peran: "apoteker_unit",
	}, olehApo); err != nil {
		t.Fatalf("Serahkan: %v", err)
	}
	if _, err := b.s.AjukanLPLPO(ctx, unit, bulan, catatanUnitRahasia+" "+nikRahasia, "Apt", olehApo); err != nil {
		t.Fatalf("AjukanLPLPO: %v", err)
	}

	// Setujui LPLPO via HTTP GFK dengan catatan bebas.
	if code, _, _ := b.post(t, "/gfk/lplpo/"+unit+"/setujui", url.Values{
		"bulan":           {bulan},
		"setuju_" + b.kfa: {"10"},
		"catatan_gfk":     {catatanGFKRahasia},
	}); code != http.StatusSeeOther {
		t.Fatalf("POST setujui LPLPO = %d, want 303", code)
	}

	// Buka halaman GFK utama, cetak SBBK, ekspor rekap, dan koreksi SBBK via HTTP.
	for _, path := range []string{
		"/gfk",
		"/gfk/stok",
		"/gfk/lplpo?bulan=" + bulan,
		"/gfk/lplpo/" + unit + "?bulan=" + bulan,
		"/gfk/sbbk?tujuan=" + unit + "&bulan=" + bulan,
		"/gfk/rekap-pengajuan?bulan=" + bulan,
		"/gfk/rekap-pengajuan/ekspor.xlsx?bulan=" + bulan,
	} {
		if code, _, _ := b.get(t, path); code != http.StatusOK {
			t.Fatalf("GET %s = %d, want 200", path, code)
		}
	}
	code, _, hdr := b.post(t, "/gfk/sbbk", url.Values{"tujuan": {unit}, "j_" + b.kfa: {"10"}})
	if code != http.StatusSeeOther {
		t.Fatalf("POST /gfk/sbbk = %d, want 303", code)
	}
	uCetak, err := url.Parse(hdr.Get("Location"))
	if err != nil {
		t.Fatalf("parse lokasi cetak: %v", err)
	}
	nomorSBBK := uCetak.Query().Get("nomor")
	if nomorSBBK == "" {
		t.Fatalf("nomor SBBK kosong: %q", hdr.Get("Location"))
	}
	if code, _, _ := b.get(t, "/gfk/sbbk/cetak?nomor="+url.QueryEscape(nomorSBBK)); code != http.StatusOK {
		t.Fatalf("GET cetak SBBK = %d, want 200", code)
	}
	if code, _, _ := b.post(t, "/gfk/sbbk/koreksi", url.Values{"nomor": {nomorSBBK}, "alasan": {alasanKoreksiRahasia}}); code != http.StatusSeeOther {
		t.Fatalf("POST koreksi SBBK = %d, want 303", code)
	}

	// Unduh template dan pastikan pratinjau impor Excel tidak membawa isi bebas/identitas.
	if code, _, _ := b.get(t, "/gfk/stok/template.xlsx"); code != http.StatusOK {
		t.Fatalf("GET template.xlsx = %d, want 200", code)
	}
	olehGFK := audit.Pelaku{UserID: "u-gfk", FacilityID: apotek.UnitGFK, Peran: "gfk"}
	if _, err := b.s.PratinjauImporStok(ctx, bytes.NewReader(buatXLSXGFK(t, [][]string{
		{"Obat Audit Impor", b.kfa, "IMPAUD1", now.AddDate(1, 0, 0).Format("2006-01-02"), "5", "GFK Kabupaten", "DOK-AUD"},
	})), "audit-gfk.xlsx", apotek.UnitGFK, "GFK", now, olehGFK); err != nil {
		t.Fatalf("PratinjauImporStok: %v", err)
	}

	var entri []audit.Entri
	for _, fid := range []string{"", unit, apotek.UnitGFK} {
		entri = append(entri, b.lk.Jejak(fid, 200)...)
	}
	if len(entri) == 0 {
		t.Fatal("jejak audit kosong")
	}
	wajib := map[string]bool{
		"APPROVE pengajuan LPLPO":       false,
		"EXPORT_DATA rekap pengajuan":   false,
		"PRINT SBBK":                    false,
		"CREATE SBBK":                   false,
		"CREATE SBBK koreksi":           false,
		"IMPORT_EXCEL pratinjau stok":   false,
		"VIEW rekap pengajuan obat GFK": false,
	}
	terlarang := []string{catatanUnitRahasia, catatanGFKRahasia, alasanKoreksiRahasia, namaPasienRahasia, nikRahasia, rmRahasia, "B20"}

	for _, e := range entri {
		baris := e.Aksi + " | " + e.Target
		for _, s := range terlarang {
			if strings.Contains(baris, s) {
				t.Errorf("entri audit memuat isi terlarang %q: %s", s, baris)
			}
		}
		for k := range wajib {
			if strings.Contains(e.Aksi, k) {
				wajib[k] = true
			}
		}
		if e.Aksi == "CREATE SBBK" || e.Aksi == "PRINT SBBK" || e.Aksi == "CREATE SBBK koreksi" {
			samar := audit.SamarkanEntri(e)
			if !strings.Contains(samar.Target, nomorSBBK) {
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
