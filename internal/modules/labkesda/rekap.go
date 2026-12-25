package labkesda

import (
	"fmt"
	"log"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/xuri/excelize/v2"

	"github.com/gazali-arch/rme-kapuas-app/internal/modules/loket"
)

// PilihanBulan adalah opsi bulan untuk penyaring rekap bulanan.
type PilihanBulan struct{ Nilai, Label string }

// RekapAsal adalah ringkasan agregat spesimen per Puskesmas pengirim atau pasien mandiri (tanpa data pasien).
type RekapAsal struct {
	ID      string
	Nama    string
	Total   int
	Selesai int
	Ditolak int
}

// RekapTes adalah ringkasan agregat jumlah permintaan per kode pemeriksaan.
type RekapTes struct {
	Kode   string
	Nama   string
	Jumlah int
}

// RekapBulanan memuat agregasi operasional dan retribusi pasien mandiri Labkesda untuk satu bulan kalender WIB.
// Seluruh kolom bersifat agregat dan bebas data pasien (tanpa nama, nama samar, NIK, No. RM, atau nilai hasil klinis).
type RekapBulanan struct {
	Bulan          string
	Total          int
	JmlRujukan     int
	JmlMandiri     int
	Status         map[string]int
	RetribusiLunas int
	RetribusiBelum int
	PerAsal        []RekapAsal
	PerPemeriksaan []RekapTes
}

var namaBulan = [...]string{"", "Januari", "Februari", "Maret", "April", "Mei", "Juni", "Juli", "Agustus", "September", "Oktober", "November", "Desember"}

func bulanDipilih(q string, now time.Time) (string, []PilihanBulan) {
	nowWIB := now.In(loket.WIB)
	awalKini := time.Date(nowWIB.Year(), nowWIB.Month(), 1, 0, 0, 0, 0, loket.WIB)
	pil := make([]PilihanBulan, 0, 12)
	sah := map[string]bool{}
	for i := range 12 {
		t := awalKini.AddDate(0, -i, 0)
		nilai := t.Format("2006-01")
		sah[nilai] = true
		pil = append(pil, PilihanBulan{Nilai: nilai, Label: namaBulan[t.Month()] + " " + strconv.Itoa(t.Year())})
	}
	q = strings.TrimSpace(q)
	if sah[q] {
		return q, pil
	}
	return awalKini.Format("2006-01"), pil
}

func (h *Handler) hitungRekapBulanan(bulan string) RekapBulanan {
	out := RekapBulanan{
		Bulan:  bulan,
		Status: map[string]int{},
	}
	perAsal := map[string]*RekapAsal{}
	perTes := map[string]*RekapTes{}
	tarifMap := map[string]string{}
	for _, t := range h.s.DaftarTarif() {
		tarifMap[t.Kode] = t.Uraian
	}

	for _, sp := range h.s.Daftar("") {
		if sp.Dibuat.In(loket.WIB).Format("2006-01") != bulan {
			continue
		}
		out.Total++
		out.Status[sp.Status]++
		asalID := sp.UnitAsal
		asalNama := h.asal(sp)
		if sp.Mandiri {
			out.JmlMandiri++
			asalID = "mandiri"
			asalNama = "Pasien mandiri"
			if sp.Bayar != nil {
				out.RetribusiLunas += sp.Bayar.Jumlah
			} else if sp.Status != StatusDitolak {
				out.RetribusiBelum += sp.Tagihan
			}
		} else {
			out.JmlRujukan++
		}
		ra := perAsal[asalID]
		if ra == nil {
			ra = &RekapAsal{ID: asalID, Nama: asalNama}
			perAsal[asalID] = ra
		}
		ra.Total++
		switch sp.Status {
		case StatusSelesai:
			ra.Selesai++
		case StatusDitolak:
			ra.Ditolak++
		}

		for _, kode := range sp.Tes {
			rt := perTes[kode]
			if rt == nil {
				nama := kode
				if sp.Mandiri {
					if u := tarifMap[kode]; u != "" {
						nama = u
					}
				} else if d, ok := h.s.rj.Cat.LabByKode(kode); ok {
					nama = d.Nama
				}
				rt = &RekapTes{Kode: kode, Nama: nama}
				perTes[kode] = rt
			}
			rt.Jumlah++
		}
	}

	for _, ra := range perAsal {
		out.PerAsal = append(out.PerAsal, *ra)
	}
	sort.Slice(out.PerAsal, func(i, j int) bool {
		if out.PerAsal[i].Total != out.PerAsal[j].Total {
			return out.PerAsal[i].Total > out.PerAsal[j].Total
		}
		return out.PerAsal[i].Nama < out.PerAsal[j].Nama
	})

	for _, rt := range perTes {
		out.PerPemeriksaan = append(out.PerPemeriksaan, *rt)
	}
	sort.Slice(out.PerPemeriksaan, func(i, j int) bool {
		if out.PerPemeriksaan[i].Jumlah != out.PerPemeriksaan[j].Jumlah {
			return out.PerPemeriksaan[i].Jumlah > out.PerPemeriksaan[j].Jumlah
		}
		return out.PerPemeriksaan[i].Kode < out.PerPemeriksaan[j].Kode
	})
	return out
}

// amanSel menetralkan awalan pemicu rumus spreadsheet (= + - @ tab CR LF) termasuk setelah spasi ASCII di depan.
func amanSel(s string) string {
	t := strings.TrimLeft(s, " ")
	if t != "" && strings.ContainsRune("=+-@\t\r\n", rune(t[0])) {
		return "'" + s
	}
	return s
}

func buatRekapLabkesdaXLSX(r RekapBulanan) ([]byte, error) {
	f := excelize.NewFile()
	defer func() { _ = f.Close() }()

	headerStyle, err := f.NewStyle(&excelize.Style{Font: &excelize.Font{Bold: true}})
	if err != nil {
		return nil, fmt.Errorf("gaya header: %w", err)
	}
	siapSheet := func(nama string, headers []string) error {
		for i, hdr := range headers {
			sel, cerr := excelize.CoordinatesToCellName(i+1, 1)
			if cerr != nil {
				return fmt.Errorf("sel header %s: %w", nama, cerr)
			}
			if serr := f.SetCellStr(nama, sel, hdr); serr != nil {
				return fmt.Errorf("tulis header %s: %w", nama, serr)
			}
		}
		lastCol, cerr := excelize.ColumnNumberToName(len(headers))
		if cerr != nil {
			return fmt.Errorf("kolom akhir %s: %w", nama, cerr)
		}
		if serr := f.SetCellStyle(nama, "A1", lastCol+"1", headerStyle); serr != nil {
			return fmt.Errorf("atur gaya header %s: %w", nama, serr)
		}
		if serr := f.SetPanes(nama, &excelize.Panes{
			Freeze: true, YSplit: 1, TopLeftCell: "A2", ActivePane: "bottomLeft",
			Selection: []excelize.Selection{{SQRef: "A2:" + lastCol + "2", ActiveCell: "A2", Pane: "bottomLeft"}},
		}); serr != nil {
			return fmt.Errorf("bekukan header %s: %w", nama, serr)
		}
		return nil
	}

	// Lembar 1: Ringkasan
	const sRingkas = "Ringkasan"
	if err := f.SetSheetName("Sheet1", sRingkas); err != nil {
		return nil, fmt.Errorf("nama lembar ringkasan: %w", err)
	}
	if err := siapSheet(sRingkas, []string{"Indikator", "Nilai"}); err != nil {
		return nil, err
	}
	if err := f.SetCellStr(sRingkas, "A2", "Bulan"); err != nil {
		return nil, fmt.Errorf("tulis bulan: %w", err)
	}
	if err := f.SetCellStr(sRingkas, "B2", amanSel(r.Bulan)); err != nil {
		return nil, fmt.Errorf("tulis nilai bulan: %w", err)
	}
	barisRingkas := []struct {
		label string
		val   int
	}{
		{"Total spesimen", r.Total},
		{"Rujukan Puskesmas", r.JmlRujukan},
		{"Pasien mandiri", r.JmlMandiri},
		{"Status DIKIRIM", r.Status[StatusDikirim]},
		{"Status DITERIMA", r.Status[StatusDiterima]},
		{"Status DIPERIKSA", r.Status[StatusDiperiksa]},
		{"Status SELESAI", r.Status[StatusSelesai]},
		{"Status DITOLAK", r.Status[StatusDitolak]},
		{"Retribusi mandiri lunas (Rp)", r.RetribusiLunas},
		{"Tagihan mandiri belum dibayar (Rp)", r.RetribusiBelum},
	}
	for i, br := range barisRingkas {
		row := i + 3
		if err := f.SetCellStr(sRingkas, "A"+strconv.Itoa(row), br.label); err != nil {
			return nil, fmt.Errorf("tulis label ringkasan: %w", err)
		}
		if err := f.SetCellInt(sRingkas, "B"+strconv.Itoa(row), int64(br.val)); err != nil {
			return nil, fmt.Errorf("tulis angka ringkasan: %w", err)
		}
	}
	if err := f.SetCellStr(sRingkas, "A14", "Catatan: basis tanggal pendaftaran spesimen; alur setor retribusi menunggu Daftar Keputusan #11; mode DB memuat 90 hari terakhir di memori."); err != nil {
		return nil, fmt.Errorf("tulis catatan ringkasan: %w", err)
	}

	// Lembar 2: Per Asal
	const sAsal = "Per Asal"
	if _, err := f.NewSheet(sAsal); err != nil {
		return nil, fmt.Errorf("buat lembar asal: %w", err)
	}
	if err := siapSheet(sAsal, []string{"No", "ID Asal", "Nama Asal", "Total", "Selesai", "Ditolak"}); err != nil {
		return nil, err
	}
	for i, ra := range r.PerAsal {
		row := i + 2
		for _, t := range []struct {
			col int
			val string
		}{{2, amanSel(ra.ID)}, {3, amanSel(ra.Nama)}} {
			sel, cerr := excelize.CoordinatesToCellName(t.col, row)
			if cerr != nil {
				return nil, fmt.Errorf("sel teks asal: %w", cerr)
			}
			if serr := f.SetCellStr(sAsal, sel, t.val); serr != nil {
				return nil, fmt.Errorf("tulis teks asal: %w", serr)
			}
		}
		for _, a := range []struct {
			col int
			val int
		}{{1, i + 1}, {4, ra.Total}, {5, ra.Selesai}, {6, ra.Ditolak}} {
			sel, cerr := excelize.CoordinatesToCellName(a.col, row)
			if cerr != nil {
				return nil, fmt.Errorf("sel angka asal: %w", cerr)
			}
			if serr := f.SetCellInt(sAsal, sel, int64(a.val)); serr != nil {
				return nil, fmt.Errorf("tulis angka asal: %w", serr)
			}
		}
	}

	// Lembar 3: Per Pemeriksaan
	const sTes = "Per Pemeriksaan"
	if _, err := f.NewSheet(sTes); err != nil {
		return nil, fmt.Errorf("buat lembar pemeriksaan: %w", err)
	}
	if err := siapSheet(sTes, []string{"No", "Kode", "Nama Pemeriksaan", "Jumlah"}); err != nil {
		return nil, err
	}
	for i, rt := range r.PerPemeriksaan {
		row := i + 2
		for _, t := range []struct {
			col int
			val string
		}{{2, amanSel(rt.Kode)}, {3, amanSel(rt.Nama)}} {
			sel, cerr := excelize.CoordinatesToCellName(t.col, row)
			if cerr != nil {
				return nil, fmt.Errorf("sel teks pemeriksaan: %w", cerr)
			}
			if serr := f.SetCellStr(sTes, sel, t.val); serr != nil {
				return nil, fmt.Errorf("tulis teks pemeriksaan: %w", serr)
			}
		}
		for _, a := range []struct {
			col int
			val int
		}{{1, i + 1}, {4, rt.Jumlah}} {
			sel, cerr := excelize.CoordinatesToCellName(a.col, row)
			if cerr != nil {
				return nil, fmt.Errorf("sel angka pemeriksaan: %w", cerr)
			}
			if serr := f.SetCellInt(sTes, sel, int64(a.val)); serr != nil {
				return nil, fmt.Errorf("tulis angka pemeriksaan: %w", serr)
			}
		}
	}

	buf, err := f.WriteToBuffer()
	if err != nil {
		return nil, fmt.Errorf("tulis workbook rekap Labkesda: %w", err)
	}
	return buf.Bytes(), nil
}

func (h *Handler) rekap(w http.ResponseWriter, r *http.Request) {
	if !h.labkesda(w, r) {
		return
	}
	p := h.base(r, "Rekap operasional", "rekap")
	bulan, pil := bulanDipilih(r.URL.Query().Get("bulan"), p.Now)
	rk := h.hitungRekapBulanan(bulan)
	p.Bulan, p.Pilihan, p.Rekap = bulan, pil, &rk
	h.lk.Catat(h.oleh(r), "VIEW rekap Labkesda", bulan)
	h.render(w, http.StatusOK, "labkesda_rekap", p)
}

func (h *Handler) rekapXLSX(w http.ResponseWriter, r *http.Request) {
	if !h.labkesda(w, r) {
		return
	}
	now := h.lk.Now()
	bulan, _ := bulanDipilih(r.URL.Query().Get("bulan"), now)
	rk := h.hitungRekapBulanan(bulan)
	data, err := buatRekapLabkesdaXLSX(rk)
	if err != nil {
		log.Printf("labkesda: buat xlsx rekap %s: %v", bulan, err)
		http.Error(w, "Berkas Excel belum dapat dibuat. Coba lagi.", http.StatusInternalServerError)
		return
	}
	h.lk.Catat(h.oleh(r), "EXPORT_DATA rekap Labkesda", bulan)
	w.Header().Set("Content-Type", "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet")
	w.Header().Set("Content-Disposition", `attachment; filename="rekap-labkesda-`+bulan+`.xlsx"`)
	w.Header().Set("Cache-Control", "no-store")
	if _, err := w.Write(data); err != nil { // #nosec G705 -- arsip XLSX biner
		log.Printf("labkesda: tulis xlsx rekap: %v", err)
	}
}
