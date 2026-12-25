package labkesda

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/xuri/excelize/v2"

	"github.com/gazali-arch/rme-kapuas-app/internal/platform/audit"
	"github.com/gazali-arch/rme-kapuas-app/internal/platform/auth"
)

func TestAmanSelLabkesda(t *testing.T) {
	kasus := []struct{ in, want string }{
		{"", ""},
		{"Glukosa", "Glukosa"},
		{"=1+1", "'=1+1"},
		{" =1+1", "' =1+1"},
		{"\n=CMD", "'\n=CMD"},
		{"\r+1", "'\r+1"},
		{"\t=1", "'\t=1"},
		{"+SUM(A1)", "'+SUM(A1)"},
		{"@SUM(A1)", "'@SUM(A1)"},
		{"-2", "'-2"},
	}
	for _, k := range kasus {
		if got := amanSel(k.in); got != k.want {
			t.Errorf("amanSel(%q) = %q, want %q", k.in, got, k.want)
		}
	}
}

func TestRekapBulananDanXLSXLabkesda(t *testing.T) {
	b := siapkan(t)
	ctx := context.Background()
	lab := sesi(PeranLab, UnitLabkesda)
	pkm := sesi(PeranLab, "pkm-mantangai")
	olehLab := audit.Pelaku{UserID: "u-lab", Peran: PeranLab, FacilityID: UnitLabkesda}
	bulan := b.lk.Now().Format("2006-01")

	// 1. RBAC: analis Puskesmas ditolak 403.
	for _, path := range []string{"/labkesda/rekap", "/labkesda/rekap/ekspor.xlsx"} {
		if code, _ := b.get(path, pkm); code != http.StatusForbidden {
			t.Errorf("analis Puskesmas GET %s = %d, want 403", path, code)
		}
	}

	// 2. Siapkan 1 rujukan selesai (b.kode), 1 mandiri lunas (Rp40.000), 1 mandiri belum bayar (Rp15.000),
	//    dan 1 mandiri DITOLAK belum bayar (Rp15.000, tidak boleh masuk tagihan belum dibayar).
	if _, err := b.s.Terima(ctx, b.kode, "Analis", olehLab); err != nil {
		t.Fatal(err)
	}
	if _, err := b.s.IsiHasil(ctx, b.kode, map[string]string{"GDS": "110"}, "", "Analis", olehLab); err != nil {
		t.Fatal(err)
	}
	if _, err := b.s.Validasi(ctx, b.kode, "PJ", olehLab); err != nil {
		t.Fatal(err)
	}
	pas, _ := b.lk.PasienByID("P-0008")
	spLunas, err := b.s.Mandiri(ctx, pas, "", []string{"LK-01", "LK-21"}, "Loket", olehLab)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.s.Bayar(ctx, spLunas.Kode, "Kasir", olehLab); err != nil {
		t.Fatal(err)
	}
	if _, err := b.s.Mandiri(ctx, pas, "", []string{"LK-01"}, "Loket", olehLab); err != nil {
		t.Fatal(err)
	}
	spTolak, err := b.s.Mandiri(ctx, pas, "", []string{"LK-01"}, "Loket", olehLab)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.s.Tolak(ctx, spTolak.Kode, "Pasien batal periksa", "Analis", olehLab); err != nil {
		t.Fatal(err)
	}

	// 3. Halaman HTML /labkesda/rekap menampilkan ringkasan tepat tanpa data pasien.
	code, body := b.get("/labkesda/rekap?bulan="+bulan, lab)
	if code != http.StatusOK {
		t.Fatalf("GET /labkesda/rekap = %d, want 200", code)
	}
	for _, want := range []string{"Rp 40.000", "Rp 15.000", "Pasien mandiri", "Puskesmas Mantangai", "Daftar Keputusan #11", "90 hari terakhir"} {
		if !strings.Contains(body, want) {
			t.Errorf("rekap HTML kurang %q", want)
		}
	}
	for _, larang := range []string{"Paulus Dummy", "9999000000000008", "RM-100008", "P*** D***"} {
		if strings.Contains(body, larang) {
			t.Errorf("rekap HTML memuat data pasien %q", larang)
		}
	}

	// 4. Unduh & parse workbook .xlsx (3 sheet, angka persis, formula kosong, bebas data pasien).
	req := httptest.NewRequest(http.MethodGet, "/labkesda/rekap/ekspor.xlsx?bulan="+bulan, nil)
	req = req.WithContext(auth.WithSession(req.Context(), *lab))
	w := httptest.NewRecorder()
	b.mux.ServeHTTP(w, req)
	if w.Code != http.StatusOK || !strings.Contains(w.Header().Get("Content-Type"), "spreadsheetml.sheet") {
		t.Fatalf("GET ekspor.xlsx = %d ct=%q", w.Code, w.Header().Get("Content-Type"))
	}
	if w.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("Cache-Control = %q, want no-store", w.Header().Get("Cache-Control"))
	}
	wb, err := excelize.OpenReader(bytes.NewReader(w.Body.Bytes()))
	if err != nil {
		t.Fatalf("parse workbook: %v", err)
	}
	defer func() { _ = wb.Close() }()
	wantSheets := []string{"Ringkasan", "Per Asal", "Per Pemeriksaan"}
	if got := wb.GetSheetList(); strings.Join(got, "|") != strings.Join(wantSheets, "|") {
		t.Fatalf("sheets = %v, want %v", got, wantSheets)
	}
	for cell, want := range map[string]string{"B3": "4", "B4": "1", "B5": "3", "B9": "1", "B10": "1", "B11": "40000", "B12": "15000"} {
		if got, err := wb.GetCellValue("Ringkasan", cell); err != nil || got != want {
			t.Errorf("Ringkasan!%s = %q (err=%v), want %q", cell, got, err, want)
		}
	}
	var semua strings.Builder
	for _, sh := range wantSheets {
		rows, rerr := wb.GetRows(sh)
		if rerr != nil {
			t.Fatal(rerr)
		}
		for _, row := range rows {
			semua.WriteString(strings.Join(row, " | "))
			semua.WriteByte('\n')
		}
	}
	for _, larang := range []string{"Paulus Dummy", "9999000000000008", "RM-100008", "P*** D***"} {
		if strings.Contains(semua.String(), larang) {
			t.Errorf("rekap xlsx memuat data pasien %q", larang)
		}
	}

	// 5. Audit VIEW & EXPORT_DATA tercatat.
	jejak := b.jejak()
	for _, want := range []string{"VIEW rekap Labkesda " + bulan, "EXPORT_DATA rekap Labkesda " + bulan} {
		if !strings.Contains(jejak, want) {
			t.Errorf("audit tidak memuat %q", want)
		}
	}

	// 6. Uji langsung penetralan formula di buatRekapLabkesdaXLSX.
	dataAman, err := buatRekapLabkesdaXLSX(RekapBulanan{
		Bulan:          bulan,
		Status:         map[string]int{},
		PerAsal:        []RekapAsal{{ID: " =1+1", Nama: "\n=CMD", Total: 1}},
		PerPemeriksaan: []RekapTes{{Kode: "\r+1", Nama: "@test", Jumlah: 1}},
	})
	if err != nil {
		t.Fatal(err)
	}
	wb2, err := excelize.OpenReader(bytes.NewReader(dataAman))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = wb2.Close() }()
	for _, c := range []struct{ sh, sel, want string }{
		{"Per Asal", "B2", "' =1+1"},
		{"Per Asal", "C2", "'\n=CMD"},
		{"Per Pemeriksaan", "B2", "'\r+1"},
		{"Per Pemeriksaan", "C2", "'@test"},
	} {
		got, err := wb2.GetCellValue(c.sh, c.sel)
		if err != nil || got != c.want {
			t.Errorf("%s!%s = %q (err=%v), want %q", c.sh, c.sel, got, err, c.want)
		}
		if fm, ferr := wb2.GetCellFormula(c.sh, c.sel); ferr != nil || fm != "" {
			t.Errorf("%s!%s formula = %q (err=%v)", c.sh, c.sel, fm, ferr)
		}
	}
}
