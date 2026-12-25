package gfk

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/gazali-arch/rme-kapuas-app/internal/modules/apotek"
	"github.com/gazali-arch/rme-kapuas-app/internal/modules/rajal"
	"github.com/gazali-arch/rme-kapuas-app/internal/platform/audit"
)

func siapkanPengajuanLPLPOUji(t *testing.T, b bengkel, unit, bulan string, keluar int) apotek.PengajuanLPLPO {
	t.Helper()
	ctx := context.Background()
	now := b.s.Now()
	olehApo := audit.Pelaku{UserID: "u-apo", FacilityID: unit, Peran: "apoteker_unit"}
	if _, err := b.s.Terima(ctx, apotek.PenerimaanStok{
		Unit: unit, KFA: b.kfa, Nama: "Obat Pilot", Batch: "PLT-" + unit[max(0, len(unit)-4):], ED: now.AddDate(1, 0, 0), Jumlah: 100, Sumber: "GFK Kabupaten", OlehNama: "Apt",
	}, olehApo); err != nil {
		t.Fatalf("Terima %s: %v", unit, err)
	}
	if _, err := b.s.Serahkan(ctx, apotek.Permintaan{
		Unit: unit, VID: "V-PLT-" + unit, VisitedAt: now, Resep: []rajal.Resep{{Kfa: b.kfa, Nama: "Obat Pilot", Jumlah: keluar}},
		Telaah: []string{"administratif", "farmasetik", "klinis"}, Penerima: "Pasien Rahasia Pilot", OlehID: "u-apo", Nama: "Apt", Peran: "apoteker_unit",
	}, olehApo); err != nil {
		t.Fatalf("Serahkan %s: %v", unit, err)
	}
	pg, err := b.s.AjukanLPLPO(ctx, unit, bulan, "Catatan pilot", "Apt "+unit, olehApo)
	if err != nil {
		t.Fatalf("AjukanLPLPO %s: %v", unit, err)
	}
	return pg
}

func TestLPLPOFilterDanPencarian(t *testing.T) {
	b := siapkan(t)
	now := b.s.Now()
	bulan := now.Format("2006-01")
	unitA := b.lk.Units[0]
	unitB := b.lk.Units[1]
	unitC := b.lk.Units[2]

	siapkanPengajuanLPLPOUji(t, b, unitA.ID, bulan, 350)
	siapkanPengajuanLPLPOUji(t, b, unitB.ID, bulan, 300)
	olehGFK := audit.Pelaku{UserID: "u-gfk", FacilityID: apotek.UnitGFK, Peran: "gfk"}
	if _, err := b.s.SetujuiLPLPO(context.Background(), unitB.ID, bulan, map[string]int{b.kfa: 50}, "OK", "Petugas GFK", olehGFK); err != nil {
		t.Fatalf("SetujuiLPLPO: %v", err)
	}

	total := len(b.lk.Units)
	code, body, _ := b.get(t, "/gfk/lplpo?bulan="+bulan)
	if code != http.StatusOK {
		t.Fatalf("GET /gfk/lplpo = %d", code)
	}
	for _, want := range []string{
		"LPLPO " + strconv.Itoa(total) + " Puskesmas",
		"Semua (" + strconv.Itoa(total) + ")",
		"Diajukan (1)",
		"Disetujui (1)",
		"Belum (" + strconv.Itoa(total-2) + ")",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("tampilan LPLPO kurang %q", want)
		}
	}

	// Filter status=diajukan hanya menampilkan unitA dan judul memuat "1 dari <total> Puskesmas".
	code, body, _ = b.get(t, "/gfk/lplpo?bulan="+bulan+"&status=diajukan")
	if code != http.StatusOK || !strings.Contains(body, unitA.Nama) || strings.Contains(body, `href="/gfk/lplpo/`+unitB.ID) || strings.Contains(body, `href="/gfk/lplpo/`+unitC.ID) {
		t.Errorf("filter status=diajukan salah (code=%d)", code)
	}
	if wantH1 := "LPLPO 1 dari " + strconv.Itoa(total) + " Puskesmas"; !strings.Contains(body, wantH1) {
		t.Errorf("judul h1 filter status=diajukan kurang %q", wantH1)
	}

	// Filter status=disetujui hanya menampilkan unitB.
	code, body, _ = b.get(t, "/gfk/lplpo?bulan="+bulan+"&status=disetujui")
	if code != http.StatusOK || !strings.Contains(body, unitB.Nama) || strings.Contains(body, `href="/gfk/lplpo/`+unitA.ID) {
		t.Errorf("filter status=disetujui salah (code=%d)", code)
	}

	// Filter status=belum tidak menampilkan unitA/unitB.
	code, body, _ = b.get(t, "/gfk/lplpo?bulan="+bulan+"&status=belum")
	if code != http.StatusOK || strings.Contains(body, `href="/gfk/lplpo/`+unitA.ID) || strings.Contains(body, `href="/gfk/lplpo/`+unitB.ID) || !strings.Contains(body, unitC.Nama) {
		t.Errorf("filter status=belum salah (code=%d)", code)
	}

	// Status tidak dikenal jatuh kembali ke semua.
	code, body, _ = b.get(t, "/gfk/lplpo?bulan="+bulan+"&status=ngawur&q="+url.QueryEscape(unitA.Nama))
	if code != http.StatusOK || !strings.Contains(body, unitA.Nama) || strings.Contains(body, `href="/gfk/lplpo/`+unitB.ID) {
		t.Errorf("pencarian q dengan status tidak sah salah (code=%d)", code)
	}

	// Empty state saat tidak ada yang cocok.
	code, body, _ = b.get(t, "/gfk/lplpo?bulan="+bulan+"&q=tidak-akan-ketemu-999")
	if code != http.StatusOK || !strings.Contains(body, "Tidak ada Puskesmas yang cocok") || !strings.Contains(body, "Reset filter") {
		t.Errorf("empty state tidak tampil (code=%d)", code)
	}
}

func TestLPLPOUnitStokGFKInput422DanRiwayatSBBK(t *testing.T) {
	b := siapkan(t)
	ctx := context.Background()
	now := b.s.Now()
	bulan := now.Format("2006-01")
	unitA := b.lk.Units[0]
	unitB := b.lk.Units[1]
	olehGFK := audit.Pelaku{UserID: "u-gfk", FacilityID: apotek.UnitGFK, Peran: "gfk"}

	// Buat permintaan di unitA dan kurangi sisa stok GFK lewat SBBK ke unitB agar peringatan lunak muncul.
	stokGFK := b.stokGFK()
	pg := siapkanPengajuanLPLPOUji(t, b, unitA.ID, bulan, 350)
	if len(pg.Item) == 0 || pg.Item[0].Diminta <= 0 {
		t.Fatalf("pengajuan unitA tidak memiliki permintaan > 0: %+v", pg)
	}
	kirimKeB := stokGFK - pg.Item[0].Diminta + 10
	if kirimKeB < 5 {
		kirimKeB = 5
	}

	// Buat SBBK untuk unitA dan unitB; pastikan hanya SBBK unitA yang muncul di halaman unitA.
	sbA, err := b.s.KirimSBBK(ctx, apotek.PermintaanSBBK{Asal: apotek.UnitGFK, Tujuan: unitA.ID, Jumlah: map[string]int{b.kfa: 5}, OlehNama: "GFK"}, olehGFK)
	if err != nil {
		t.Fatalf("KirimSBBK unitA: %v", err)
	}
	sbB, err := b.s.KirimSBBK(ctx, apotek.PermintaanSBBK{Asal: apotek.UnitGFK, Tujuan: unitB.ID, Jumlah: map[string]int{b.kfa: kirimKeB}, OlehNama: "GFK"}, olehGFK)
	if err != nil {
		t.Fatalf("KirimSBBK unitB: %v", err)
	}

	code, body, _ := b.get(t, "/gfk/lplpo/"+unitA.ID+"?bulan="+bulan)
	if code != http.StatusOK {
		t.Fatalf("GET lplpo unitA = %d", code)
	}
	for _, want := range []string{"Stok GFK", "Stok GFK kurang", "SBBK terbaru ke Puskesmas ini", sbA.Nomor} {
		if !strings.Contains(body, want) {
			t.Errorf("halaman lplpo unitA kurang %q", want)
		}
	}
	if strings.Contains(body, sbB.Nomor) {
		t.Errorf("SBBK milik %s bocor di halaman %s", unitB.ID, unitA.ID)
	}
	for _, terlarang := range []string{"Pasien Rahasia Pilot", "NIK", "No. RM", "Diagnosis", "SOAP"} {
		if strings.Contains(body, terlarang) {
			t.Errorf("halaman lplpo unitA memuat %q", terlarang)
		}
	}

	// Kirim jumlah tidak sah -> 422 tetap mempertahankan angka yang diketik, catatan GFK, stok GFK, dan riwayat SBBK.
	code, body422, _ := b.post(t, "/gfk/lplpo/"+unitA.ID+"/setujui", url.Values{
		"bulan":           {bulan},
		"setuju_" + b.kfa: {"-99"},
		"catatan_gfk":     {"Menunggu pengiriman provinsi"},
	})
	if code != http.StatusUnprocessableEntity {
		t.Fatalf("POST setujui negatif = %d, want 422", code)
	}
	for _, want := range []string{`value="-99"`, `value="Menunggu pengiriman provinsi"`, "Stok GFK kurang", sbA.Nomor} {
		if !strings.Contains(body422, want) {
			t.Errorf("respons 422 tidak mempertahankan %q", want)
		}
	}

	// Pastikan pesanLPLPO memetakan ErrBatasJumlah ke kalimat ramah pengguna.
	msg := pesanLPLPO(apotek.ErrBatasJumlah)
	if strings.Contains(msg, "karena gangguan") {
		t.Errorf("pesanLPLPO(ErrBatasJumlah) tidak boleh pesan umum: %q", msg)
	}
}
