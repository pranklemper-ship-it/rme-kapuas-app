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

func siapkanLPLPODisetujuiUji(t *testing.T, b bengkel, unit, bulan string, setuju map[string]int) {
	t.Helper()
	ctx := context.Background()
	now := b.s.Now()
	olehApo := audit.Pelaku{UserID: "u-apo", FacilityID: unit, Peran: "apoteker_unit"}
	if _, err := b.s.Terima(ctx, apotek.PenerimaanStok{
		Unit: unit, KFA: b.kfa, Nama: "Obat SBBK Pilot", Batch: "SBP-" + unit[max(0, len(unit)-4):], ED: now.AddDate(1, 0, 0), Jumlah: 100, Sumber: "GFK Kabupaten", OlehNama: "Apt",
	}, olehApo); err != nil {
		t.Fatalf("Terima: %v", err)
	}
	if _, err := b.s.Serahkan(ctx, apotek.Permintaan{
		Unit: unit, VID: "V-SBP-" + unit, VisitedAt: now, Resep: []rajal.Resep{{Kfa: b.kfa, Nama: "Obat SBBK Pilot", Jumlah: 350}},
		Telaah: []string{"administratif", "farmasetik", "klinis"}, Penerima: "Pasien Rahasia SBBK", OlehID: "u-apo", Nama: "Apt", Peran: "apoteker_unit",
	}, olehApo); err != nil {
		t.Fatalf("Serahkan: %v", err)
	}
	if _, err := b.s.AjukanLPLPO(ctx, unit, bulan, "Mohon kirim", "Apt", olehApo); err != nil {
		t.Fatalf("AjukanLPLPO: %v", err)
	}
	olehGFK := audit.Pelaku{UserID: "u-gfk", FacilityID: apotek.UnitGFK, Peran: "gfk"}
	if _, err := b.s.SetujuiLPLPO(ctx, unit, bulan, setuju, "Setuju", "Petugas GFK", olehGFK); err != nil {
		t.Fatalf("SetujuiLPLPO: %v", err)
	}
}

func TestSBBKPrefillPeringatanStokDanDuplikat(t *testing.T) {
	b := siapkan(t)
	ctx := context.Background()
	now := b.s.Now()
	bulan := now.Format("2006-01")
	unitA := b.lk.Units[0].ID
	unitB := b.lk.Units[1].ID
	olehGFK := audit.Pelaku{UserID: "u-gfk", FacilityID: apotek.UnitGFK, Peran: "gfk"}

	stokAwal := b.stokGFK()
	// Setujui lebih besar dari stok GFK agar peringatan stok kurang muncul.
	siapkanLPLPODisetujuiUji(t, b, unitA, bulan, map[string]int{b.kfa: stokAwal + 25})

	// 1. Banner prefill & peringatan stok kurang (belum ada SBBK aktif bulan ini).
	code, body, _ := b.get(t, "/gfk/sbbk?tujuan="+unitA+"&bulan="+bulan)
	if code != http.StatusOK {
		t.Fatalf("GET prefill = %d", code)
	}
	for _, want := range []string{
		"Jumlah diisi otomatis dari LPLPO bulan",
		bulan,
		"stok layak GFK hanya <strong>" + strconv.Itoa(stokAwal) + "</strong>",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("prefill kurang %q", want)
		}
	}
	if strings.Contains(body, "Peringatan lunak: sudah ada SBBK aktif") {
		t.Error("peringatan duplikat seharusnya belum muncul sebelum ada SBBK")
	}
	for _, terlarang := range []string{"Pasien Rahasia SBBK", "NIK", "No. RM", "Diagnosis", "SOAP"} {
		if strings.Contains(body, terlarang) {
			t.Errorf("halaman SBBK memuat %q", terlarang)
		}
	}

	// 2. Setelah satu SBBK aktif dikirim ke unitA, peringatan lunak muncul (tanpa memblokir).
	sbAktif, err := b.s.KirimSBBK(ctx, apotek.PermintaanSBBK{Asal: apotek.UnitGFK, Tujuan: unitA, Jumlah: map[string]int{b.kfa: 10}, OlehNama: "GFK"}, olehGFK)
	if err != nil {
		t.Fatalf("KirimSBBK unitA: %v", err)
	}
	code, body, _ = b.get(t, "/gfk/sbbk?tujuan="+unitA+"&bulan="+bulan)
	if code != http.StatusOK || !strings.Contains(body, "Peringatan lunak: sudah ada SBBK aktif") || !strings.Contains(body, sbAktif.Nomor) {
		t.Errorf("peringatan lunak SBBK aktif tidak tampil (code=%d)", code)
	}

	// 3. Setelah SBBK dikoreksi, peringatan lunak tidak muncul lagi & chip Dikoreksi tampil di beranda.
	if _, err := b.s.KoreksiSBBK(ctx, sbAktif.Nomor, "salah kirim bulan lalu", "GFK", olehGFK); err != nil {
		t.Fatalf("KoreksiSBBK: %v", err)
	}
	code, body, _ = b.get(t, "/gfk/sbbk?tujuan="+unitA+"&bulan="+bulan)
	if code != http.StatusOK || strings.Contains(body, "Peringatan lunak: sudah ada SBBK aktif") {
		t.Error("peringatan lunak seharusnya tidak muncul bila SBBK sebelumnya sudah dikoreksi")
	}
	code, bodyBeranda, _ := b.get(t, "/gfk")
	if code != http.StatusOK || !strings.Contains(bodyBeranda, "Dikoreksi") {
		t.Errorf("beranda GFK belum menampilkan chip Dikoreksi (code=%d)", code)
	}

	// 4. Habiskan sisa stok GFK untuk b.kfa ke unitB -> peringatan stok layak GFK 0 muncul.
	sisa := b.stokGFK()
	if _, err := b.s.KirimSBBK(ctx, apotek.PermintaanSBBK{Asal: apotek.UnitGFK, Tujuan: unitB, Jumlah: map[string]int{b.kfa: sisa}, OlehNama: "GFK"}, olehGFK); err != nil {
		t.Fatalf("KirimSBBK kuras stok: %v", err)
	}
	code, body, _ = b.get(t, "/gfk/sbbk?tujuan="+unitA+"&bulan="+bulan)
	if code != http.StatusOK || !strings.Contains(body, "stok layak GFK <strong>0</strong>") {
		t.Errorf("peringatan stok kosong (0) tidak tampil (code=%d)", code)
	}

	// 5. Parameter bulan & prefill tetap dipertahankan saat filter_tujuan riwayat SBBK dipakai (baik saat ada data maupun empty state).
	code, bodyFilter, _ := b.get(t, "/gfk/sbbk?tujuan="+unitA+"&bulan="+bulan+"&filter_tujuan="+unitA)
	if code != http.StatusOK {
		t.Fatalf("GET prefill+filter_tujuan = %d", code)
	}
	wantReset := `href="/gfk/sbbk?tujuan=` + url.QueryEscape(unitA) + `&amp;bulan=` + url.QueryEscape(bulan) + `"`
	for _, want := range []string{
		"Jumlah diisi otomatis dari LPLPO bulan",
		`<input type="hidden" name="tujuan" value="` + unitA + `">`,
		`<input type="hidden" name="bulan" value="` + bulan + `">`,
		wantReset,
	} {
		if !strings.Contains(bodyFilter, want) {
			t.Errorf("prefill+filter_tujuan kurang %q", want)
		}
	}
	unitC := b.lk.Units[2].ID
	code, bodyEmpty, _ := b.get(t, "/gfk/sbbk?tujuan="+unitA+"&bulan="+bulan+"&filter_tujuan="+unitC)
	if code != http.StatusOK {
		t.Fatalf("GET prefill+filter_tujuan kosong = %d", code)
	}
	if !strings.Contains(bodyEmpty, "Belum ada SBBK untuk Puskesmas") {
		t.Errorf("empty state filter_tujuan=%s tidak tampil", unitC)
	}
	if strings.Count(bodyEmpty, wantReset) < 2 {
		t.Errorf("tautan Tampilkan semua (form dan empty state) harus sama-sama memuat bulan; ketemu %d", strings.Count(bodyEmpty, wantReset))
	}
}

func TestSBBKFilterTujuanDanPesanBatasJumlah(t *testing.T) {
	b := siapkan(t)
	ctx := context.Background()
	unitA := b.lk.Units[0].ID
	unitB := b.lk.Units[1].ID
	unitC := b.lk.Units[2].ID
	olehGFK := audit.Pelaku{UserID: "u-gfk", FacilityID: apotek.UnitGFK, Peran: "gfk"}

	sbA, err := b.s.KirimSBBK(ctx, apotek.PermintaanSBBK{Asal: apotek.UnitGFK, Tujuan: unitA, Jumlah: map[string]int{b.kfa: 5}, OlehNama: "GFK"}, olehGFK)
	if err != nil {
		t.Fatalf("KirimSBBK unitA: %v", err)
	}
	sbB, err := b.s.KirimSBBK(ctx, apotek.PermintaanSBBK{Asal: apotek.UnitGFK, Tujuan: unitB, Jumlah: map[string]int{b.kfa: 5}, OlehNama: "GFK"}, olehGFK)
	if err != nil {
		t.Fatalf("KirimSBBK unitB: %v", err)
	}

	code, body, _ := b.get(t, "/gfk/sbbk?filter_tujuan="+url.QueryEscape(unitA))
	if code != http.StatusOK || !strings.Contains(body, sbA.Nomor) || strings.Contains(body, sbB.Nomor) {
		t.Errorf("filter_tujuan=%s gagal (code=%d)", unitA, code)
	}

	// Unit tanpa SBBK -> empty state.
	code, body, _ = b.get(t, "/gfk/sbbk?filter_tujuan="+url.QueryEscape(unitC))
	if code != http.StatusOK || !strings.Contains(body, "Belum ada SBBK untuk Puskesmas") {
		t.Errorf("empty state filter_tujuan=%s tidak tampil (code=%d)", unitC, code)
	}

	// Filter unit fiktif diabaikan -> keduanya tetap tampil.
	code, body, _ = b.get(t, "/gfk/sbbk?filter_tujuan=pkm-tidak-ada")
	if code != http.StatusOK || !strings.Contains(body, sbA.Nomor) || !strings.Contains(body, sbB.Nomor) {
		t.Errorf("filter_tujuan tidak sah seharusnya diabaikan (code=%d)", code)
	}

	// pesan(ErrBatasJumlah) ramah pengguna.
	msg := pesan(apotek.ErrBatasJumlah)
	if strings.Contains(msg, "karena gangguan") {
		t.Errorf("pesan(ErrBatasJumlah) tidak boleh pesan umum: %q", msg)
	}
}
