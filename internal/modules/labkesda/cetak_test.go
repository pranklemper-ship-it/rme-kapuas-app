package labkesda

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/gazali-arch/rme-kapuas-app/internal/platform/audit"
)

func TestCetakOperasionalLabkesda(t *testing.T) {
	b := siapkan(t)
	ctx := context.Background()
	lab := sesi(PeranLab, UnitLabkesda)
	pkm := sesi(PeranLab, "pkm-mantangai")
	olehLab := audit.Pelaku{UserID: "u-lab", Peran: PeranLab, FacilityID: UnitLabkesda}

	// 1. RBAC: analis Puskesmas ditolak 403 di seluruh rute cetak Labkesda.
	for _, path := range []string{
		"/labkesda/spesimen/" + b.kode + "/cetak",
		"/labkesda/spesimen/" + b.kode + "/label",
		"/labkesda/spesimen/" + b.kode + "/kuitansi",
	} {
		if code, _ := b.get(path, pkm); code != http.StatusForbidden {
			t.Errorf("analis Puskesmas GET %s = %d, want 403", path, code)
		}
	}

	// 2. Kode tidak ada -> 404.
	for _, suf := range []string{"/cetak", "/label", "/kuitansi"} {
		if code, _ := b.get("/labkesda/spesimen/LAB-1999-0001"+suf, lab); code != http.StatusNotFound {
			t.Errorf("GET fiktif %s = %d, want 404", suf, code)
		}
	}

	// 3. Rujukan belum selesai: label boleh 200, cetak hasil & kuitansi ditolak 422.
	if code, body := b.get("/labkesda/spesimen/"+b.kode+"/label", lab); code != http.StatusOK || !strings.Contains(body, b.kode) || !strings.Contains(body, "data-print") {
		t.Errorf("label rujukan = %d", code)
	}
	if code, _ := b.get("/labkesda/spesimen/"+b.kode+"/cetak", lab); code != http.StatusUnprocessableEntity {
		t.Errorf("cetak hasil sebelum SELESAI = %d, want 422", code)
	}
	if code, _ := b.get("/labkesda/spesimen/"+b.kode+"/kuitansi", lab); code != http.StatusUnprocessableEntity {
		t.Errorf("kuitansi pada rujukan Puskesmas = %d, want 422", code)
	}

	// 4. Rujukan sensitif (AHIV) selesai -> lembar cetak hasil menampilkan peringatan Pasal 33 UU PDP.
	unit := b.lk.UnitByID("pkm-mantangai")
	pelDok := audit.Pelaku{UserID: "u-dok", Peran: "dokter", FacilityID: unit.ID}
	k, err := b.lk.DaftarKunjungan(unit, "P-0002", "UMUM", "dr. Contoh A", "UMUM", "Sakit", pelDok)
	if err != nil {
		t.Fatal(err)
	}
	if err := b.s.rj.Simpan(k.ID, "penunjang", nil, map[string][]string{"lab": {"AHIV"}}, pelDok); err != nil {
		t.Fatal(err)
	}
	spSens, err := b.s.Rujuk(ctx, unit.ID, k.ID, []string{"AHIV"}, "Analis", pelDok)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.s.Terima(ctx, spSens.Kode, "Analis", olehLab); err != nil {
		t.Fatal(err)
	}
	if _, err := b.s.IsiHasil(ctx, spSens.Kode, map[string]string{"AHIV": "Reaktif"}, "", "Analis", olehLab); err != nil {
		t.Fatal(err)
	}
	if _, err := b.s.Validasi(ctx, spSens.Kode, "PJ Uji", olehLab); err != nil {
		t.Fatal(err)
	}
	code, bodySens := b.get("/labkesda/spesimen/"+spSens.Kode+"/cetak", lab)
	if code != http.StatusOK || !strings.Contains(bodySens, "Pasal 33 UU PDP") || !strings.Contains(bodySens, "PJ Uji") {
		t.Errorf("cetak hasil sensitif rujukan salah (code=%d)", code)
	}

	// 5. Spesimen mandiri: kuitansi 422 sebelum bayar, 200 setelah bayar; cetak hasil sensitif HBsAg memuat peringatan.
	pas, _ := b.lk.PasienByID("P-0001")
	spM, err := b.s.Mandiri(ctx, pas, "dr. Swasta", []string{"LK-01", "LK-21"}, "Loket", olehLab)
	if err != nil {
		t.Fatal(err)
	}
	if code, _ := b.get("/labkesda/spesimen/"+spM.Kode+"/kuitansi", lab); code != http.StatusUnprocessableEntity {
		t.Errorf("kuitansi sebelum bayar = %d, want 422", code)
	}
	if _, err := b.s.Bayar(ctx, spM.Kode, "Kasir Uji", olehLab); err != nil {
		t.Fatal(err)
	}
	code, bodyKuit := b.get("/labkesda/spesimen/"+spM.Kode+"/kuitansi", lab)
	if code != http.StatusOK || !strings.Contains(bodyKuit, "Rp 40.000") || !strings.Contains(bodyKuit, "Kasir Uji") {
		t.Errorf("cetak kuitansi mandiri salah (code=%d)", code)
	}
	if _, err := b.s.Terima(ctx, spM.Kode, "Analis", olehLab); err != nil {
		t.Fatal(err)
	}
	if _, err := b.s.IsiHasil(ctx, spM.Kode, map[string]string{"LK-01": "90 mg/dL", "LK-21": "Non reaktif"}, "Puasa 8 jam", "Analis", olehLab); err != nil {
		t.Fatal(err)
	}
	if _, err := b.s.Validasi(ctx, spM.Kode, "PJ Mandiri", olehLab); err != nil {
		t.Fatal(err)
	}
	code, bodyHasilM := b.get("/labkesda/spesimen/"+spM.Kode+"/cetak", lab)
	if code != http.StatusOK || !strings.Contains(bodyHasilM, "Pasal 33 UU PDP") || !strings.Contains(bodyHasilM, "90 mg/dL") || !strings.Contains(bodyHasilM, "Puasa 8 jam") {
		t.Errorf("cetak hasil mandiri salah (code=%d)", code)
	}
	for _, body := range []string{bodySens, bodyKuit, bodyHasilM} {
		if strings.Contains(body, "onclick=") || strings.Contains(body, "style=") {
			t.Error("halaman cetak tidak boleh memuat handler/style inline (CSP)")
		}
	}

	// 6. Spesimen ditolak -> label 422.
	if _, err := b.s.Tolak(ctx, b.kode, "Volume sampel kurang", "Analis", olehLab); err != nil {
		t.Fatal(err)
	}
	if code, _ := b.get("/labkesda/spesimen/"+b.kode+"/label", lab); code != http.StatusUnprocessableEntity {
		t.Errorf("label spesimen ditolak = %d, want 422", code)
	}

	// 7. Pastikan audit PRINT tercatat.
	jejak := b.jejak()
	for _, want := range []string{"PRINT label spesimen " + b.kode, "PRINT hasil spesimen " + spSens.Kode, "PRINT kuitansi lab mandiri " + spM.Kode} {
		if !strings.Contains(jejak, want) {
			t.Errorf("audit tidak memuat %q", want)
		}
	}
}
