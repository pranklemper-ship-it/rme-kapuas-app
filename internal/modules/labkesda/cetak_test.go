package labkesda

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	rmekapuas "github.com/gazali-arch/rme-kapuas-app"
	"github.com/gazali-arch/rme-kapuas-app/internal/config"
	"github.com/gazali-arch/rme-kapuas-app/internal/modules/laporan"
	"github.com/gazali-arch/rme-kapuas-app/internal/modules/loket"
	"github.com/gazali-arch/rme-kapuas-app/internal/modules/manajemen"
	"github.com/gazali-arch/rme-kapuas-app/internal/modules/publicportal"
	"github.com/gazali-arch/rme-kapuas-app/internal/modules/rajal"
	"github.com/gazali-arch/rme-kapuas-app/internal/modules/ranap"
	"github.com/gazali-arch/rme-kapuas-app/internal/modules/workspace"
	"github.com/gazali-arch/rme-kapuas-app/internal/platform/audit"
	"github.com/gazali-arch/rme-kapuas-app/internal/platform/auth"
	"github.com/gazali-arch/rme-kapuas-app/internal/platform/web"
)

var reScriptTagCetak = regexp.MustCompile(`(?i)<script\b[^>]*>`)

func adaScriptInline(body string) bool {
	for _, tag := range reScriptTagCetak.FindAllString(body, -1) {
		if !strings.Contains(strings.ToLower(tag), "src=") {
			return true
		}
	}
	return false
}

type auditGagalCetak struct{}

func (auditGagalCetak) Catat(_ context.Context, _ audit.Entri) error {
	return errors.New("simulasi gagal tulis audit")
}

func (auditGagalCetak) Terbaru(_ context.Context, _ string, _ int) ([]audit.Entri, error) {
	return nil, nil
}

func (auditGagalCetak) TerbaruPeran(_ context.Context, _, _ string, _ int) ([]audit.Entri, error) {
	return nil, nil
}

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
	codeLbl, bodyLabel := b.get("/labkesda/spesimen/"+b.kode+"/label", lab)
	if codeLbl != http.StatusOK || !strings.Contains(bodyLabel, b.kode) || !strings.Contains(bodyLabel, "data-print") {
		t.Errorf("label rujukan = %d", codeLbl)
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
	for _, want := range []string{"Nilai rujukan", "/labkesda/spesimen/" + spSens.Kode + "/pdf", "Unduh PDF ber-QR"} {
		if !strings.Contains(bodySens, want) {
			t.Errorf("cetak hasil rujukan kurang %q", want)
		}
	}
	if strings.Contains(bodySens, "menyusul") {
		t.Error("cetak hasil rujukan masih memuat kalimat usang 'menyusul'")
	}

	// 4b. Rujukan GDS dengan nilai kritis (450 -> Kritis tinggi) menampilkan tanda dan banner nilai kritis.
	kKritis, err := b.lk.DaftarKunjungan(unit, "P-0003", "UMUM", "dr. Contoh A", "UMUM", "Sakit", pelDok)
	if err != nil {
		t.Fatal(err)
	}
	if err := b.s.rj.Simpan(kKritis.ID, "penunjang", nil, map[string][]string{"lab": {"GDS"}}, pelDok); err != nil {
		t.Fatal(err)
	}
	spKritis, err := b.s.Rujuk(ctx, unit.ID, kKritis.ID, []string{"GDS"}, "Analis", pelDok)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.s.Terima(ctx, spKritis.Kode, "Analis", olehLab); err != nil {
		t.Fatal(err)
	}
	if _, err := b.s.IsiHasil(ctx, spKritis.Kode, map[string]string{"GDS": "450"}, "", "Analis", olehLab); err != nil {
		t.Fatal(err)
	}
	if _, err := b.s.Validasi(ctx, spKritis.Kode, "PJ Uji", olehLab); err != nil {
		t.Fatal(err)
	}
	codeK, bodyKritis := b.get("/labkesda/spesimen/"+spKritis.Kode+"/cetak", lab)
	if codeK != http.StatusOK {
		t.Fatalf("cetak hasil kritis = %d, want 200", codeK)
	}
	for _, want := range []string{"70", "139", "(Kritis tinggi)", "Terdapat nilai kritis"} {
		if !strings.Contains(bodyKritis, want) {
			t.Errorf("cetak hasil kritis kurang %q", want)
		}
	}
	lowK := strings.ToLower(bodyKritis)
	if strings.Contains(lowK, "onclick=") || strings.Contains(lowK, "style=") || strings.Contains(lowK, "<style") || adaScriptInline(bodyKritis) {
		t.Error("halaman cetak kritis tidak boleh memuat script/style/handler inline (CSP)")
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
	if strings.Contains(bodyKuit, "SPESIMEN DITOLAK") {
		t.Error("kuitansi spesimen aktif tidak boleh menampilkan SPESIMEN DITOLAK")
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
	for nama, body := range map[string]string{"label": bodyLabel, "hasil_rujukan": bodySens, "kuitansi": bodyKuit, "hasil_mandiri": bodyHasilM} {
		low := strings.ToLower(body)
		if strings.Contains(low, "onclick=") || strings.Contains(low, "style=") || strings.Contains(low, "<style") || adaScriptInline(body) {
			t.Errorf("halaman cetak %s tidak boleh memuat script/style/handler inline (CSP)", nama)
		}
	}

	// 6. Spesimen mandiri dibayar lalu ditolak -> kuitansi menampilkan peringatan SPESIMEN DITOLAK.
	spMTolak, err := b.s.Mandiri(ctx, pas, "", []string{"LK-01"}, "Loket", olehLab)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.s.Bayar(ctx, spMTolak.Kode, "Kasir Uji", olehLab); err != nil {
		t.Fatal(err)
	}
	if _, err := b.s.Tolak(ctx, spMTolak.Kode, "Sampel tumpah", "Analis", olehLab); err != nil {
		t.Fatal(err)
	}
	code, bodyKuitTolak := b.get("/labkesda/spesimen/"+spMTolak.Kode+"/kuitansi", lab)
	if code != http.StatusOK || !strings.Contains(bodyKuitTolak, "SPESIMEN DITOLAK") {
		t.Errorf("kuitansi spesimen ditolak = %d, wajib 200 dengan peringatan SPESIMEN DITOLAK", code)
	}

	// 7. Spesimen ditolak -> label 422.
	if _, err := b.s.Tolak(ctx, b.kode, "Volume sampel kurang", "Analis", olehLab); err != nil {
		t.Fatal(err)
	}
	if code, _ := b.get("/labkesda/spesimen/"+b.kode+"/label", lab); code != http.StatusUnprocessableEntity {
		t.Errorf("label spesimen ditolak = %d, want 422", code)
	}

	// 8. Pastikan audit PRINT tercatat.
	jejak := b.jejak()
	for _, want := range []string{"PRINT label spesimen " + b.kode, "PRINT hasil spesimen " + spSens.Kode, "PRINT kuitansi lab mandiri " + spM.Kode, "PRINT kuitansi lab mandiri " + spMTolak.Kode} {
		if !strings.Contains(jejak, want) {
			t.Errorf("audit tidak memuat %q", want)
		}
	}
}

func TestCetakAuditGagalTertutup(t *testing.T) {
	b := siapkan(t)
	ctx := context.Background()
	olehLab := audit.Pelaku{UserID: "u-lab", Peran: PeranLab, FacilityID: UnitLabkesda}
	pas, _ := b.lk.PasienByID("P-0001")
	spM, err := b.s.Mandiri(ctx, pas, "", []string{"LK-01"}, "Loket", olehLab)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.s.Bayar(ctx, spM.Kode, "Kasir Uji", olehLab); err != nil {
		t.Fatal(err)
	}
	if _, err := b.s.Terima(ctx, spM.Kode, "Analis", olehLab); err != nil {
		t.Fatal(err)
	}
	if _, err := b.s.IsiHasil(ctx, spM.Kode, map[string]string{"LK-01": "92 mg/dL"}, "", "Analis", olehLab); err != nil {
		t.Fatal(err)
	}
	if _, err := b.s.Validasi(ctx, spM.Kode, "PJ Uji", olehLab); err != nil {
		t.Fatal(err)
	}

	funcs := publicportal.Funcs(rmekapuas.Assets)
	for _, f := range []map[string]any{loket.Funcs(), rajal.Funcs(), ranap.Funcs(), manajemen.Funcs()} {
		for k, v := range f {
			funcs[k] = v
		}
	}
	funcs["persen"] = laporan.TeksPersen
	funcs["menuAtas"] = workspace.MenuAtas
	funcs["izin"] = workspace.Boleh
	rend, err := web.NewRenderer(rmekapuas.Assets, funcs)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("APP_ENV", "staging")
	cfg := config.Load()
	cfg.Env = "staging"
	h := New(cfg, rend, b.s, b.lk)
	h.Audit = auditGagalCetak{}
	mux := http.NewServeMux()
	h.Routes(mux)

	sess := sesi(PeranLab, UnitLabkesda)
	for _, path := range []string{
		"/labkesda/spesimen/" + spM.Kode + "/cetak",
		"/labkesda/spesimen/" + spM.Kode + "/label",
		"/labkesda/spesimen/" + spM.Kode + "/kuitansi",
	} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req = req.WithContext(auth.WithSession(req.Context(), *sess))
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		body := rec.Body.String()
		if rec.Code != http.StatusInternalServerError {
			t.Errorf("GET %s saat audit gagal = %d, want 500", path, rec.Code)
		}
		if !strings.Contains(body, audit.PesanGagalKeras) {
			t.Errorf("GET %s pesan gagal audit tidak sesuai: %q", path, body)
		}
		if strings.Contains(body, "92 mg/dL") || strings.Contains(body, spM.Kode) || strings.Contains(body, "Kasir Uji") {
			t.Errorf("GET %s membocorkan data spesimen saat audit gagal", path)
		}
	}
}
