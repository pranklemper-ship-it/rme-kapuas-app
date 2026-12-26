package labkesda

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/gazali-arch/rme-kapuas-app/internal/platform/audit"
	"github.com/gazali-arch/rme-kapuas-app/internal/platform/auth"
)

// TestJejakTanpaIsiDanIsolasiLabkesda mengunci kebijakan PR #308 pada seluruh aksi audit Labkesda
// (tanpa NIK, No. RM, nama pasien, ICD-10, maupun teks bebas kondisi/catatan/rujukan/alasan),
// memastikan kode LAB-YYYY-NNNN tidak disamarkan audit.SamarkanEntri, serta menguji isolasi lintas Puskesmas.
func TestJejakTanpaIsiDanIsolasiLabkesda(t *testing.T) {
	b := siapkan(t)
	ctx := context.Background()
	lab := sesi(PeranLab, UnitLabkesda)
	olehLab := audit.Pelaku{UserID: "u-lab", Peran: PeranLab, FacilityID: UnitLabkesda}
	unitA := b.lk.UnitByID("pkm-mantangai")
	unitB := b.lk.UnitByID("pkm-selat")
	olehA := audit.Pelaku{UserID: "u-a", Peran: PeranLab, FacilityID: unitA.ID}

	const (
		kondisiRahasia     = "KONDISI-RAHASIA-901"
		catatanRahasia     = "CATATAN-RAHASIA-902 B20"
		rujukanRahasia     = "RUJUKAN-RAHASIA-903"
		alasanTolakRahasia = "ALASAN-TOLAK-RAHASIA-904 B20"
		nikRahasia         = "9999000000000008"
		rmRahasia          = "RM-100008"
		namaPasienRahasia  = "Paulus Dummy"
	)

	// 1. Cari pasien mandiri memakai NIK -> pencarian tidak boleh masuk audit_logs.
	if code, _ := b.get("/labkesda/mandiri?q="+nikRahasia, lab); code != http.StatusOK {
		t.Fatalf("GET cari mandiri = %d, want 200", code)
	}
	if code, _ := b.get("/labkesda", lab); code != http.StatusOK {
		t.Fatalf("GET /labkesda = %d, want 200", code)
	}

	// 2. Pasien mandiri P-0008 (Paulus Dummy, 9999000000000008, RM-100008): daftar -> bayar -> terima -> hasil+rujukan -> validasi.
	pas, ok := b.lk.PasienByID("P-0008")
	if !ok {
		t.Fatal("pasien contoh P-0008 tidak ada")
	}
	spM, err := b.s.Mandiri(ctx, pas, "dr. Pengirim Rahasia", []string{"LK-01"}, "Loket", olehLab)
	if err != nil {
		t.Fatalf("Mandiri: %v", err)
	}
	if _, err := b.s.Bayar(ctx, spM.Kode, "Kasir", olehLab); err != nil {
		t.Fatalf("Bayar: %v", err)
	}
	if _, err := b.s.TerimaKondisi(ctx, spM.Kode, kondisiRahasia, "Analis", olehLab); err != nil {
		t.Fatalf("TerimaKondisi: %v", err)
	}
	if _, err := b.s.IsiHasil(ctx, spM.Kode, map[string]string{"LK-01": "95 mg/dL"}, catatanRahasia, "Analis", olehLab); err != nil {
		t.Fatalf("IsiHasil: %v", err)
	}
	if _, err := b.s.AturRujukan(ctx, spM.Kode, map[string]string{"LK-01": rujukanRahasia}, olehLab); err != nil {
		t.Fatalf("AturRujukan: %v", err)
	}
	semua := map[string]bool{}
	for _, it := range CeklisValidasi {
		semua[it.Kode] = true
	}
	if _, err := b.s.ValidasiTerperiksa(ctx, spM.Kode, semua, "PJ", olehLab); err != nil {
		t.Fatalf("ValidasiTerperiksa: %v", err)
	}
	if code, _ := b.get("/labkesda/spesimen/"+spM.Kode, lab); code != http.StatusOK {
		t.Fatalf("GET detail spesimen mandiri = %d, want 200", code)
	}

	// 3. Rujukan Puskesmas yang ditolak dengan alasan teks bebas + kode B20.
	k, err := b.lk.DaftarKunjungan(unitA, "P-0008", "UMUM", "dr. Contoh A", "UMUM", "Sakit", olehA)
	if err != nil {
		t.Fatal(err)
	}
	if err := b.s.rj.Simpan(k.ID, "penunjang", nil, map[string][]string{"lab": {"GDS"}}, olehA); err != nil {
		t.Fatal(err)
	}
	spTolak, err := b.s.Rujuk(ctx, unitA.ID, k.ID, []string{"GDS"}, "Analis A", olehA)
	if err != nil {
		t.Fatalf("Rujuk: %v", err)
	}
	if _, err := b.s.Tolak(ctx, spTolak.Kode, alasanTolakRahasia, "Analis", olehLab); err != nil {
		t.Fatalf("Tolak: %v", err)
	}

	// 4. Isolasi lintas Puskesmas: unitB tidak melihat rujukan unitA dan ditolak 422 bila mencoba merujuk kunjungan unitA.
	sesiB := sesi(PeranLab, unitB.ID)
	code, bodyB := b.get("/rme/lab/rujukan", sesiB)
	if code != http.StatusOK {
		t.Fatalf("GET /rme/lab/rujukan unitB = %d, want 200", code)
	}
	if strings.Contains(bodyB, b.kode) || strings.Contains(bodyB, spTolak.Kode) || strings.Contains(bodyB, spM.Kode) {
		t.Errorf("isolasi gagal: /rme/lab/rujukan %s memuat spesimen unit lain", unitB.ID)
	}
	form := url.Values{"tes": {"GDS"}}
	req := httptest.NewRequest(http.MethodPost, "/rme/lab/"+k.ID+"/rujuk", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req = req.WithContext(auth.WithSession(req.Context(), *sesiB))
	w := httptest.NewRecorder()
	b.mux.ServeHTTP(w, req)
	if w.Code != http.StatusUnprocessableEntity {
		t.Errorf("unitB POST rujuk kunjungan unitA = %d, want 422", w.Code)
	}

	// 5. Verifikasi seluruh entri audit bebas isi sensitif dan kode LAB-YYYY-NNNN utuh saat disamarkan.
	var entri []audit.Entri
	for _, fid := range []string{"", UnitLabkesda, unitA.ID, unitB.ID} {
		entri = append(entri, b.lk.Jejak(fid, 200)...)
	}
	wajib := map[string]bool{
		"CREATE rujukan spesimen":        false,
		"CREATE spesimen pasien mandiri": false,
		"PAYMENT retribusi lab mandiri":  false,
		"UPDATE spesimen diterima":       false,
		"UPDATE hasil spesimen":          false,
		"UPDATE nilai rujukan spesimen":  false,
		"UPDATE spesimen ditolak":        false,
		"SIGN hasil spesimen":            false,
		"VIEW daftar spesimen Labkesda":  false,
		"VIEW spesimen Labkesda":         false,
		"VIEW cari pasien mandiri":       false,
	}
	terlarang := []string{
		kondisiRahasia, catatanRahasia, rujukanRahasia, alasanTolakRahasia,
		"dr. Pengirim Rahasia", "B20", nikRahasia, rmRahasia, namaPasienRahasia,
		"95 mg/dL",
	}
	for _, e := range entri {
		baris := e.Aksi + " | " + e.Target
		for _, larang := range terlarang {
			if strings.Contains(baris, larang) {
				t.Errorf("audit memuat isi terlarang %q: %s", larang, baris)
			}
		}
		for k := range wajib {
			if strings.Contains(e.Aksi, k) {
				wajib[k] = true
			}
		}
		if strings.Contains(e.Target, spM.Kode) {
			samar := audit.SamarkanEntri(e)
			if !strings.Contains(samar.Target, spM.Kode) {
				t.Errorf("audit.SamarkanEntri menyamarkan kode spesimen %s: %q -> %q", spM.Kode, e.Target, samar.Target)
			}
		}
	}
	for k, ada := range wajib {
		if !ada {
			t.Errorf("jejak audit Labkesda tidak memuat aksi wajib %q", k)
		}
	}
}

// TestAuditDeniedPakaiPolaRuteTanpaIsi memastikan penolakan akses non-Labkesda mencatat pola rute
// (bukan nilai parameter URL mentah) agar NIK/teks sensitif pada path tidak bocor ke audit_logs (PR #308).
func TestAuditDeniedPakaiPolaRuteTanpaIsi(t *testing.T) {
	b := siapkan(t)
	sesiB := sesi(PeranLab, "pkm-selat")

	kasus := []struct {
		method string
		path   string
		wajib  string
	}{
		{http.MethodGet, "/labkesda/spesimen/RAHASIA-NIK-9999000000000008-B20", "DENIED GET /labkesda/spesimen/{kode}"},
		{http.MethodGet, "/labkesda/spesimen/RAHASIA-HIV-REAKTIF/cetak", "DENIED GET /labkesda/spesimen/{kode}/cetak"},
		{http.MethodPost, "/labkesda/spesimen/RAHASIA-TOLAK/tolak", "DENIED POST /labkesda/spesimen/{kode}/tolak"},
	}
	for _, tc := range kasus {
		req := httptest.NewRequest(tc.method, tc.path, nil)
		req = req.WithContext(auth.WithSession(req.Context(), *sesiB))
		w := httptest.NewRecorder()
		b.mux.ServeHTTP(w, req)
		if w.Code != http.StatusForbidden {
			t.Errorf("%s %s = %d, want 403", tc.method, tc.path, w.Code)
		}
	}

	var entri []audit.Entri
	for _, fid := range []string{"", UnitLabkesda, "pkm-selat"} {
		entri = append(entri, b.lk.Jejak(fid, 200)...)
	}
	wajib := map[string]bool{}
	for _, tc := range kasus {
		wajib[tc.wajib] = false
	}
	terlarang := []string{"RAHASIA-NIK", "9999000000000008", "RAHASIA-HIV-REAKTIF", "RAHASIA-TOLAK", "B20"}
	for _, e := range entri {
		baris := e.Aksi + " | " + e.Target
		for _, larang := range terlarang {
			if strings.Contains(baris, larang) {
				t.Errorf("audit DENIED membocorkan %q: %s", larang, baris)
			}
		}
		if _, ada := wajib[e.Aksi]; ada {
			wajib[e.Aksi] = true
		}
	}
	for aksi, ketemu := range wajib {
		if !ketemu {
			t.Errorf("jejak audit tidak memuat aksi wajib %q", aksi)
		}
	}
}
