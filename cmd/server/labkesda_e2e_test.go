package main

import (
	"bytes"
	"context"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/xuri/excelize/v2"

	"github.com/gazali-arch/rme-kapuas-app/internal/modules/labkesda"
	"github.com/gazali-arch/rme-kapuas-app/internal/modules/loket"
	"github.com/gazali-arch/rme-kapuas-app/internal/platform/audit"
	"github.com/gazali-arch/rme-kapuas-app/internal/platform/auth"
)

var (
	reScriptTag   = regexp.MustCompile(`(?i)<script\b([^>]*)>([\s\S]*?)</script>`)
	reScriptOpen  = regexp.MustCompile(`(?i)<script\b([^>]*)>`)
	reScriptLocal = regexp.MustCompile(`(?i)\ssrc\s*=\s*"/static/`)
	reStyleTag    = regexp.MustCompile(`(?i)<style\b`)
	reInlineStyle = regexp.MustCompile(`(?i)<[^>]*\sstyle\s*=`)
	reInlineEvent = regexp.MustCompile(`(?i)<[^>]*\son[a-z]+\s*=`)
	reJSURL       = regexp.MustCompile(`(?i)<[^>]*\s(?:href|src|action)\s*=\s*["']?\s*javascript:`)
)

func assertBersihCSP(t *testing.T, nama, body string) {
	t.Helper()
	if len(reScriptOpen.FindAllString(body, -1)) != len(reScriptTag.FindAllString(body, -1)) {
		t.Errorf("%s: ditemukan tag <script> tanpa penutup", nama)
	}
	for _, m := range reScriptTag.FindAllStringSubmatch(body, -1) {
		attrs, isi := m[1], strings.TrimSpace(m[2])
		if isi != "" || !reScriptLocal.MatchString(attrs) {
			t.Errorf("%s: ditemukan inline atau non-lokal <script> (melanggar CSP)", nama)
		}
	}
	if reStyleTag.MatchString(body) || reInlineStyle.MatchString(body) {
		t.Errorf("%s: ditemukan <style> atau atribut style= (melanggar CSP)", nama)
	}
	if reInlineEvent.MatchString(body) {
		t.Errorf("%s: ditemukan atribut event handler inline on*= (melanggar CSP)", nama)
	}
	if reJSURL.MatchString(body) {
		t.Errorf("%s: ditemukan tautan/aksi javascript: (melanggar CSP)", nama)
	}
}

// TestLabkesdaE2ERujukanMandiriAuditDanRBAC menguji alur penuh Labkesda yang ada di main:
// rujukan Puskesmas bernilai desimal + sensitif (Pasal 33 UU PDP), pasien mandiri (retensi 422 & simpan atomik),
// kebijakan jejak tanpa isi (PR #308) lintas fasilitas lewat bungkusAudit, serta matriks hak akses lintas peran.
func TestLabkesdaE2ERujukanMandiriAuditDanRBAC(t *testing.T) {
	var audPencatat audit.Pencatat
	bungkusAudit = func(p audit.Pencatat) audit.Pencatat {
		audPencatat = p
		return p
	}
	t.Cleanup(func() { bungkusAudit = nil })

	srv := testServer(t)

	const (
		unikKondisi  = "KONDISIUNIK-E2E-71A"
		unikCatatan  = "CATATANUNIK-E2E-72B"
		unikRujukan  = "RUJUKANUNIK-E2E-73C"
		unikPengirim = "PENGIRIMUNIK-E2E-74D"
		unikAlasan   = "ALASANUNIK-E2E-75E"
		unikCariQ    = "CARIUNIK-E2E-76F"
		unikGDS      = "118.5"
		unikGDSBaku  = "118,5"
		unikAHIV     = "Reaktif"
	)

	// 1. Alur rujukan Puskesmas: P-0008 -> GDS + AHIV -> Labkesda.
	lkt := masuk(t, srv, "loket1")
	_, _, hl := lkt.do(t, lkt.tahan, http.MethodPost, "/rme/loket/daftar/P-0008", url.Values{
		"poli": {"UMUM|dr. Contoh A"}, "penjamin": {"UMUM"}, "jenis": {"Sakit"}, "lanjut": {"1"},
	}, nil)
	mv := regexp.MustCompile(`^/rme/loket/tiket/(V-\d+)$`).FindStringSubmatch(hl.Get("Location"))
	if mv == nil {
		t.Fatalf("daftar P-0008 gagal: %q", hl.Get("Location"))
	}
	vid := mv[1]

	dok := masuk(t, srv, "dokter1")
	dok.post(t, "/rme/poli/"+vid+"/mulai", nil, nil)
	if code, _ := dok.post(t, "/rme/poli/"+vid+"/simpan/penunjang", url.Values{"lab": {"GDS", "AHIV"}}, nil); code != http.StatusSeeOther && code != http.StatusOK {
		t.Fatalf("simpan order GDS+AHIV = %d", code)
	}

	lab := masuk(t, srv, "lab1")
	codeRjk, _, hRjk := lab.do(t, lab.tahan, http.MethodPost, "/rme/lab/"+vid+"/rujuk", url.Values{"tes": {"GDS", "AHIV"}}, nil)
	if codeRjk != http.StatusSeeOther {
		t.Fatalf("rujuk GDS+AHIV = %d", codeRjk)
	}
	kodeRjk := rujukKode(t, hRjk)

	lk := tamu(t, srv)
	if code, j := masukPortal(t, lk, "labkesda", "labkesda1", "demo"); code != http.StatusOK || !j.OK {
		t.Fatalf("masuk labkesda1 = %d %+v", code, j)
	}

	baseRjk := "/labkesda/spesimen/" + kodeRjk
	if code, _ := lk.post(t, baseRjk+"/terima", url.Values{"kondisi": {unikKondisi}}, nil); code != http.StatusSeeOther {
		t.Fatalf("terima rujukan = %d", code)
	}
	if code, _ := lk.post(t, baseRjk+"/hasil", url.Values{
		"n_GDS":   {unikGDS},
		"n_AHIV":  {unikAHIV},
		"catatan": {unikCatatan},
	}, nil); code != http.StatusSeeOther {
		t.Fatalf("isi hasil rujukan = %d", code)
	}

	// Peringatan Pasal 33 UU PDP harus tampil untuk rujukan sensitif AHIV.
	if _, det, _ := lk.get(t, baseRjk, nil); !strings.Contains(det, "Pasal 33") {
		t.Error("detail rujukan sensitif harus memuat peringatan Pasal 33 UU PDP")
	}

	// Validasi 422 kurang ceklis dengan PIN BENAR agar benar-benar menguji jalur ErrCeklis (bukan salah PIN).
	firstCek := "cek_" + labkesda.CeklisValidasi[0].Kode
	code422, body422 := lk.post(t, baseRjk+"/validasi", url.Values{firstCek: {"1"}, "pin": {auth.DemoPIN}}, nil)
	if code422 != http.StatusUnprocessableEntity {
		t.Fatalf("validasi kurang ceklis = %d, want 422", code422)
	}
	if !strings.Contains(body422, "Centang semua butir") {
		t.Error("validasi kurang ceklis harus menampilkan pesan 'Centang semua butir'")
	}
	if !strings.Contains(body422, `name="`+firstCek+`" value="1" checked`) {
		t.Error("ceklis yang dicentang harus dipertahankan pada 422")
	}
	if strings.Contains(body422, auth.DemoPIN) {
		t.Error("PIN tanda tangan tidak boleh dipantulkan pada 422")
	}

	cekAll := url.Values{"pin": {auth.DemoPIN}}
	for _, it := range labkesda.CeklisValidasi {
		cekAll.Set("cek_"+it.Kode, "1")
	}
	if code, _ := lk.post(t, baseRjk+"/validasi", cekAll, nil); code != http.StatusSeeOther {
		t.Fatalf("validasi rujukan sah = %d", code)
	}

	// Hasil kembali ke RME Puskesmas dengan format desimal baku Indonesia (118,5) dan nama PJ Labkesda.
	codePkm, pkmLab, _ := lab.get(t, "/rme/lab/"+vid, nil)
	if codePkm != http.StatusOK {
		t.Fatalf("GET /rme/lab/%s = %d, want 200", vid, codePkm)
	}
	for _, want := range []string{"PJ Labkesda: ATLM Labkesda Contoh", "Dikerjakan Labkesda", unikGDSBaku, unikAHIV, kodeRjk} {
		if !strings.Contains(pkmLab, want) {
			t.Errorf("/rme/lab/%s kurang %q", vid, want)
		}
	}
	if strings.Contains(pkmLab, unikGDS) {
		t.Errorf("/rme/lab/%s masih menampilkan desimal titik mentah %q", vid, unikGDS)
	}

	// 2. Alur pasien mandiri (P-0008): retensi 422, bayar, terima, simpan atomik, validasi, terkunci.
	_, hm, _ := lk.get(t, "/labkesda/mandiri?q=9999000000000008", nil)
	mp := regexp.MustCompile(`name="pasien"\s+value="([^"]+)"`).FindStringSubmatch(hm)
	if mp == nil {
		t.Fatal("pasien ID P-0008 tidak ditemukan di /labkesda/mandiri")
	}
	pid := mp[1]

	// 422 tanpa memilih tes -> pengirim tetap dipertahankan.
	codeM422, bodyM422 := lk.post(t, "/labkesda/mandiri/daftar", url.Values{"pasien": {pid}, "pengirim": {unikPengirim}}, nil)
	if codeM422 != http.StatusUnprocessableEntity || !strings.Contains(bodyM422, unikPengirim) {
		t.Fatalf("daftar mandiri 422 = %d (retensi pengirim gagal)", codeM422)
	}

	codeMd, _, hMd := lk.do(t, lk.tahan, http.MethodPost, "/labkesda/mandiri/daftar", url.Values{
		"pasien":   {pid},
		"pengirim": {unikPengirim},
		"tes":      {"LK-01", "LK-21"},
	}, nil)
	mmk := regexp.MustCompile(`LAB-\d{4}-\d{4}`).FindString(hMd.Get("Location"))
	if codeMd != http.StatusSeeOther || mmk == "" {
		t.Fatalf("daftar mandiri sah = %d %q", codeMd, hMd.Get("Location"))
	}
	baseM := "/labkesda/spesimen/" + mmk

	if code, _ := lk.post(t, baseM+"/bayar", nil, nil); code != http.StatusSeeOther {
		t.Fatalf("bayar mandiri = %d", code)
	}
	if code, _ := lk.post(t, baseM+"/terima", url.Values{"kondisi": {unikKondisi}}, nil); code != http.StatusSeeOther {
		t.Fatalf("terima mandiri = %d", code)
	}
	// Peringatan hasil sensitif juga harus tampil untuk pemeriksaan mandiri HBsAg (LK-21).
	if _, detM, _ := lk.get(t, baseM, nil); !strings.Contains(detM, "sensitif") {
		t.Error("detail spesimen mandiri LK-21 harus memuat peringatan hasil sensitif")
	}

	// 422 atomik saat nilai rujukan >40 huruf: tidak boleh tersimpan parsial & semua isian dipertahankan.
	rujPanjang := strings.Repeat("R", 45)
	codeH422, bodyH422 := lk.post(t, baseM+"/hasil", url.Values{
		"n_LK-01": {"99 mg/dL"},
		"r_LK-01": {rujPanjang},
		"n_LK-21": {unikAHIV},
		"catatan": {unikCatatan},
	}, nil)
	if codeH422 != http.StatusUnprocessableEntity {
		t.Fatalf("hasil mandiri atomik 422 = %d, want 422", codeH422)
	}
	for _, want := range []string{"99 mg/dL", rujPanjang, unikAHIV, unikCatatan} {
		if !strings.Contains(bodyH422, want) {
			t.Errorf("respons 422 hasil mandiri tidak mempertahankan %q", want)
		}
	}
	if _, cekDet, _ := lk.get(t, baseM, nil); strings.Contains(cekDet, "99 mg/dL") || strings.Contains(cekDet, rujPanjang) || strings.Contains(cekDet, unikCatatan) || strings.Contains(cekDet, unikAHIV) {
		t.Fatal("hasil mandiri tidak boleh tersimpan parsial saat nilai rujukan >40 huruf")
	}

	if code, _ := lk.post(t, baseM+"/hasil", url.Values{
		"n_LK-01": {"99 mg/dL"},
		"r_LK-01": {unikRujukan},
		"n_LK-21": {unikAHIV},
		"catatan": {unikCatatan},
	}, nil); code != http.StatusSeeOther {
		t.Fatalf("simpan hasil mandiri sah = %d", code)
	}
	if code, _ := lk.post(t, baseM+"/validasi", cekAll, nil); code != http.StatusSeeOther {
		t.Fatalf("validasi mandiri sah = %d", code)
	}
	if code, _ := lk.post(t, baseM+"/hasil", url.Values{"n_LK-01": {"120 mg/dL"}}, nil); code != http.StatusUnprocessableEntity {
		t.Errorf("ubah hasil mandiri setelah SELESAI = %d, want 422", code)
	}

	// 3. Spesimen mandiri kedua ditolak dengan alasan unik (uji PR #308).
	codeMd2, _, hMd2 := lk.do(t, lk.tahan, http.MethodPost, "/labkesda/mandiri/daftar", url.Values{
		"pasien": {pid},
		"tes":    {"LK-01"},
	}, nil)
	kodeTolak := regexp.MustCompile(`LAB-\d{4}-\d{4}`).FindString(hMd2.Get("Location"))
	if codeMd2 != http.StatusSeeOther || kodeTolak == "" {
		t.Fatalf("daftar mandiri 2 = %d %q", codeMd2, hMd2.Get("Location"))
	}
	if code, _ := lk.post(t, "/labkesda/spesimen/"+kodeTolak+"/bayar", nil, nil); code != http.StatusSeeOther {
		t.Fatalf("bayar mandiri 2 sebelum tolak = %d", code)
	}
	if code, _ := lk.post(t, "/labkesda/spesimen/"+kodeTolak+"/tolak", url.Values{"alasan": {unikAlasan}}, nil); code != http.StatusSeeOther {
		t.Fatalf("tolak spesimen mandiri = %d", code)
	}

	// 3b. Filter beranda (Ditolak, asal=mandiri/rujukan, q kode & q tak ada).
	// Cek tautan baris tabel agar tidak terbentur teks placeholder="LAB-2026-0001" pada input pindai.
	linkRjk := `href="/labkesda/spesimen/` + kodeRjk + `"`
	linkM := `href="/labkesda/spesimen/` + mmk + `"`
	linkTolak := `href="/labkesda/spesimen/` + kodeTolak + `"`
	if code, b, _ := lk.get(t, "/labkesda?status=DITOLAK", nil); code != http.StatusOK || !strings.Contains(b, linkTolak) || !strings.Contains(b, "Reset filter") || !strings.Contains(b, "Panduan alur kerja Labkesda") || !strings.Contains(b, "Alasan: "+unikAlasan) || strings.Contains(b, linkRjk) || strings.Contains(b, linkM) {
		t.Errorf("filter status=DITOLAK tidak sesuai (code=%d)", code)
	}
	if code, b, _ := lk.get(t, "/labkesda?asal=mandiri", nil); code != http.StatusOK || !strings.Contains(b, linkM) || !strings.Contains(b, linkTolak) || strings.Contains(b, linkRjk) {
		t.Errorf("filter asal=mandiri tidak sesuai (code=%d)", code)
	}
	if code, b, _ := lk.get(t, "/labkesda?asal=rujukan", nil); code != http.StatusOK || !strings.Contains(b, linkRjk) || strings.Contains(b, linkM) || strings.Contains(b, linkTolak) {
		t.Errorf("filter asal=rujukan tidak sesuai (code=%d)", code)
	}
	if code, b, _ := lk.get(t, "/labkesda?q="+url.QueryEscape(kodeRjk), nil); code != http.StatusOK || !strings.Contains(b, linkRjk) || strings.Contains(b, linkM) {
		t.Errorf("filter q=%s tidak sesuai (code=%d)", kodeRjk, code)
	}
	if code, b, _ := lk.get(t, "/labkesda?q="+url.QueryEscape(unikCariQ), nil); code != http.StatusOK || !strings.Contains(b, "Reset filter") || !strings.Contains(b, "Belum ada spesimen pada saring ini.") || strings.Contains(b, linkRjk) || strings.Contains(b, linkM) {
		t.Errorf("filter q unik tidak sesuai (code=%d)", code)
	}

	// 3c. Cetak operasional (@media print), kebersihan CSP, Pasal 33 UU PDP, dan kuitansi SPESIMEN DITOLAK.
	if code, b, _ := lk.get(t, baseRjk+"/cetak", nil); code != http.StatusOK {
		t.Errorf("GET cetak rujukan = %d, want 200", code)
	} else {
		assertBersihCSP(t, "cetak rujukan", b)
		for _, want := range []string{kodeRjk, unikGDSBaku, "Pasal 33", "Nilai rujukan", baseRjk + "/pdf", "Unduh PDF ber-QR"} {
			if !strings.Contains(b, want) {
				t.Errorf("cetak rujukan kurang %q", want)
			}
		}
		if strings.Contains(b, "menyusul") {
			t.Error("cetak rujukan masih memuat teks usang 'menyusul'")
		}
	}
	if code, b, _ := lk.get(t, baseM+"/cetak", nil); code != http.StatusOK {
		t.Errorf("GET cetak mandiri = %d, want 200", code)
	} else {
		assertBersihCSP(t, "cetak mandiri", b)
		if !strings.Contains(b, mmk) || !strings.Contains(b, "Pasal 33") {
			t.Errorf("cetak mandiri tidak memuat kode atau peringatan Pasal 33")
		}
	}
	if code, b, _ := lk.get(t, baseRjk+"/label", nil); code != http.StatusOK {
		t.Errorf("GET label rujukan = %d, want 200", code)
	} else {
		assertBersihCSP(t, "label rujukan", b)
		for _, want := range []string{kodeRjk, "GDS", "AHIV"} {
			if !strings.Contains(b, want) {
				t.Errorf("label rujukan kurang %q", want)
			}
		}
	}
	if code, b, _ := lk.get(t, baseM+"/kuitansi", nil); code != http.StatusOK {
		t.Errorf("GET kuitansi mandiri = %d, want 200", code)
	} else {
		assertBersihCSP(t, "kuitansi mandiri", b)
		if !strings.Contains(b, mmk) || strings.Contains(b, "SPESIMEN DITOLAK") {
			t.Errorf("kuitansi mandiri lunas tidak sesuai")
		}
	}
	if code, b, _ := lk.get(t, "/labkesda/spesimen/"+kodeTolak+"/kuitansi", nil); code != http.StatusOK {
		t.Errorf("GET kuitansi ditolak = %d, want 200", code)
	} else {
		assertBersihCSP(t, "kuitansi ditolak", b)
		if !strings.Contains(b, kodeTolak) || !strings.Contains(b, "SPESIMEN DITOLAK") {
			t.Errorf("kuitansi spesimen ditolak kurang penanda SPESIMEN DITOLAK")
		}
	}
	if code, _, _ := lk.get(t, "/labkesda/spesimen/"+kodeTolak+"/label", nil); code != http.StatusUnprocessableEntity {
		t.Errorf("GET label spesimen ditolak = %d, want 422", code)
	}

	// 3d. Rekap bulanan & ekspor .xlsx bebas PII dan teks bebas.
	larang := []string{
		unikKondisi, unikCatatan, unikRujukan, unikPengirim, unikAlasan, unikCariQ,
		unikGDS, unikGDSBaku, unikAHIV, "99 mg/dL",
		"9999000000000008", "RM-100008", "Paulus Dummy",
	}
	bulan := time.Now().In(loket.WIB).Format("2006-01")
	if code, b, _ := lk.get(t, "/labkesda/rekap?bulan="+bulan, nil); code != http.StatusOK {
		t.Errorf("GET rekap = %d, want 200", code)
	} else {
		assertBersihCSP(t, "rekap bulanan", b)
		if !strings.Contains(b, bulan) || !strings.Contains(b, "Total spesimen") {
			t.Errorf("rekap bulanan tidak memuat periode %q atau ringkasan", bulan)
		}
		for _, pii := range []string{"Paulus Dummy", "9999000000000008", "RM-100008"} {
			if strings.Contains(b, pii) {
				t.Errorf("rekap bulanan membocorkan %q", pii)
			}
		}
	}
	codeX, xlsxBody, hxX := lk.get(t, "/labkesda/rekap/ekspor.xlsx?bulan="+bulan, nil)
	if codeX != http.StatusOK || !strings.Contains(hxX.Get("Content-Type"), "spreadsheetml") || !strings.HasPrefix(xlsxBody, "PK\x03\x04") {
		t.Fatalf("ekspor rekap .xlsx = %d %q len=%d, want 200 xlsx", codeX, hxX.Get("Content-Type"), len(xlsxBody))
	}
	xf, err := excelize.OpenReader(bytes.NewReader([]byte(xlsxBody)))
	if err != nil {
		t.Fatalf("buka rekap .xlsx: %v", err)
	}
	defer func() {
		if cerr := xf.Close(); cerr != nil {
			t.Errorf("tutup rekap .xlsx: %v", cerr)
		}
	}()
	for _, sh := range []string{"Ringkasan", "Per Asal", "Per Pemeriksaan"} {
		rows, rerr := xf.GetRows(sh)
		if rerr != nil {
			t.Fatalf("baca sheet %q: %v", sh, rerr)
		}
		if len(rows) < 2 {
			t.Errorf("sheet %q kurang baris data (len=%d)", sh, len(rows))
		}
	}
	for _, sh := range xf.GetSheetList() {
		rows, rerr := xf.GetRows(sh)
		if rerr != nil {
			t.Fatalf("baca semua sel sheet %q: %v", sh, rerr)
		}
		for _, row := range rows {
			for _, sel := range row {
				for _, s := range larang {
					if strings.Contains(sel, s) {
						t.Errorf("ekspor rekap .xlsx sheet %q membocorkan %q", sh, s)
					}
				}
			}
		}
	}

	// 4. Kebijakan PR #308: periksa langsung seluruh entri audit lintas fasilitas (labkesda-kapuas, "", pkm-mantangai).
	if audPencatat == nil {
		t.Fatal("pencatat audit tidak tertangkap melalui bungkusAudit")
	}
	var semua strings.Builder
	for _, fac := range []string{labkesda.UnitLabkesda, "", "pkm-mantangai"} {
		entri, err := audPencatat.Terbaru(context.Background(), fac, 200)
		if err != nil {
			t.Fatalf("Terbaru(%q): %v", fac, err)
		}
		for _, e := range entri {
			semua.WriteString(e.Aksi)
			semua.WriteByte('|')
			semua.WriteString(e.Target)
			semua.WriteByte('\n')
		}
	}
	jejakAll := semua.String()

	// Positive anchors: pastikan entri aksi wajib & kode spesimen benar-benar hadir di log yang diperiksa.
	for _, wajib := range []string{
		"UPDATE spesimen diterima|" + kodeRjk,
		"UPDATE hasil spesimen|" + kodeRjk,
		"SIGN hasil spesimen|" + kodeRjk,
		"CREATE spesimen pasien mandiri|" + mmk,
		"PAYMENT retribusi lab mandiri|" + mmk,
		"UPDATE spesimen ditolak|" + kodeTolak,
		"PRINT hasil spesimen|" + kodeRjk,
		"PRINT label spesimen|" + kodeRjk,
		"PRINT kuitansi lab mandiri|" + mmk,
		"PRINT kuitansi lab mandiri|" + kodeTolak,
		"VIEW rekap Labkesda|" + bulan,
		"EXPORT_DATA rekap Labkesda|" + bulan,
	} {
		if !strings.Contains(jejakAll, wajib) {
			t.Errorf("entri audit wajib tidak ditemukan: %q", wajib)
		}
	}

	// Negative checks: bebas teks bebas, query q, nilai hasil (termasuk Reaktif), dan identitas pasien.
	for _, s := range larang {
		if strings.Contains(jejakAll, s) {
			t.Errorf("PR #308: audit_logs membocorkan %q", s)
		}
	}
	adm := masuk(t, srv, "admin1")
	codeJejak, jejakHTML, _ := adm.get(t, "/rme/admin/jejak", nil)
	if codeJejak != http.StatusOK {
		t.Fatalf("GET /rme/admin/jejak = %d, want 200", codeJejak)
	}
	for _, s := range larang {
		if strings.Contains(jejakHTML, s) {
			t.Errorf("PR #308: /rme/admin/jejak membocorkan %q", s)
		}
	}

	// 5. Matriks RBAC lintas peran.
	for _, user := range []string{"lab1", "dokter1", "loket1", "apoteker1", "gfk1", "dinkes1", "admin1", "kapus1"} {
		if code, _, _ := masuk(t, srv, user).get(t, "/labkesda", nil); code != http.StatusForbidden {
			t.Errorf("%s GET /labkesda = %d, want 403", user, code)
		}
	}
	if code, _, h := lk.getTahan(t, "/rme/lab"); code != http.StatusSeeOther || h.Get("Location") != "/labkesda" {
		t.Errorf("labkesda1 GET /rme/lab = %d %q, want 303 /labkesda", code, h.Get("Location"))
	}
	if code, _ := lk.post(t, "/rme/lab/"+vid+"/simpan", url.Values{"aksi": {"simpan"}, "n_GDS": {"100"}}, nil); code != http.StatusForbidden {
		t.Errorf("labkesda1 POST /rme/lab/%s/simpan = %d, want 403", vid, code)
	}
}
