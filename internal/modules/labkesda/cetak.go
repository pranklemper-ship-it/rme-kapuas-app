package labkesda

import (
	"context"
	"log"
	"net/http"
	"time"

	"github.com/gazali-arch/rme-kapuas-app/internal/modules/rajal"
	"github.com/gazali-arch/rme-kapuas-app/internal/platform/audit"
)

type barisCetak struct {
	Kode, Nama, LOINC, Hasil, Satuan, Rujukan, Tanda string
	Kritis                                           bool
}

type cetakPage struct {
	page
	ValidatorNama  string
	ValidatorWaktu time.Time
	AdaValidator   bool
	RincianTarif   []TarifLab
	RincianHasil   []barisCetak
	AdaKritis      bool
	Ditolak        bool
}

var teksTandaCetakMap = map[string]string{
	"":   "",
	"N":  "",
	"L":  "Rendah",
	"H":  "Tinggi",
	"LL": "Kritis rendah",
	"HH": "Kritis tinggi",
	"A":  "Abnormal",
}

func teksTandaCetak(t string) string {
	if s, ok := teksTandaCetakMap[t]; ok {
		return s
	}
	return t
}

func (h *Handler) renderCetak(w http.ResponseWriter, nama string, p cetakPage) {
	if err := h.r.Render(w, http.StatusOK, nama, "layout", p); err != nil {
		log.Printf("render %s: %v", nama, err)
		http.Error(w, "Terjadi gangguan pada server. Coba lagi.", http.StatusInternalServerError)
	}
}

// catatCetak menulis jejak audit gagal-tertutup (PR #319) bila h.Audit dipasang.
// Bila h.Audit nil (uji unit lama), memakai h.lk.Catat agar uji eksisting tetap berjalan.
func (h *Handler) catatCetak(ctx context.Context, w http.ResponseWriter, oleh audit.Pelaku, aksi, target string) bool {
	if h.Audit == nil {
		h.lk.Catat(oleh, aksi, target)
		return true
	}
	if err := audit.CatatKeras(context.WithoutCancel(ctx), h.Audit, oleh, aksi, target, h.lk.Now()); err != nil {
		log.Printf("labkesda cetak batal karena gagal catat jejak: %v", err)
		http.Error(w, audit.PesanGagalKeras, http.StatusInternalServerError)
		return false
	}
	return true
}

func (h *Handler) isiDetailCetak(p *cetakPage, sp Spesimen) {
	p.S = sp
	p.AsalNm = h.asal(sp)
	p.Isi = sp.Hasil
	tarif := h.s.DaftarTarif()
	p.Tes = nil
	p.RincianTarif = nil
	p.RincianHasil = nil
	p.AdaKritis = false
	p.Sensitif = false
	for _, k := range sp.Tes {
		if sp.Mandiri {
			for _, t := range tarif {
				if t.Kode == k {
					p.Tes = append(p.Tes, pilihanTes{Kode: t.Kode, Nama: t.Uraian})
					p.RincianTarif = append(p.RincianTarif, t)
					p.RincianHasil = append(p.RincianHasil, barisCetak{
						Kode:    t.Kode,
						Nama:    t.Uraian,
						Hasil:   sp.Hasil[k],
						Rujukan: sp.Rujukan[k],
					})
					p.Sensitif = p.Sensitif || t.Sensitif
				}
			}
			continue
		}
		if d, ok := h.s.rj.Cat.LabByKode(k); ok {
			p.Tes = append(p.Tes, pilihanTes{Kode: d.Kode, Nama: d.Nama, LOINC: d.LOINC, Satuan: d.Satuan})
			b := barisCetak{
				Kode:    d.Kode,
				Nama:    d.Nama,
				LOINC:   d.LOINC,
				Hasil:   sp.Hasil[k],
				Satuan:  d.Satuan,
				Rujukan: d.TeksRujukan(sp.JK),
			}
			if tanda, sah := d.TandaiHasil(sp.Hasil[k], sp.JK); sah {
				b.Tanda = teksTandaCetak(tanda)
				b.Kritis = rajal.Kritis(tanda)
				p.AdaKritis = p.AdaKritis || b.Kritis
			}
			p.RincianHasil = append(p.RincianHasil, b)
			p.Sensitif = p.Sensitif || d.Sensitif
		}
	}
	for i := len(sp.Riwayat) - 1; i >= 0; i-- {
		if sp.Riwayat[i].Status == StatusSelesai {
			p.ValidatorNama = sp.Riwayat[i].Oleh
			p.ValidatorWaktu = sp.Riwayat[i].Waktu
			p.AdaValidator = true
			break
		}
	}
}

func (h *Handler) cetakHasil(w http.ResponseWriter, r *http.Request) {
	if !h.labkesda(w, r) {
		return
	}
	sp, ok := h.s.Ambil(r.PathValue("kode"))
	if !ok {
		http.NotFound(w, r)
		return
	}
	base := h.base(r, "Cetak hasil "+sp.Kode, "beranda")
	if sp.Status != StatusSelesai {
		base.Pesan = "Lembar hasil hanya dapat dicetak setelah divalidasi PJ Laboratorium."
		h.halamanSpesimen(w, r, http.StatusUnprocessableEntity, base, sp.Kode)
		return
	}
	if !h.catatCetak(r.Context(), w, h.oleh(r), "PRINT hasil spesimen", sp.Kode) {
		return
	}
	p := cetakPage{page: base}
	h.isiDetailCetak(&p, sp)
	h.renderCetak(w, "labkesda_cetak_hasil", p)
}

func (h *Handler) cetakLabel(w http.ResponseWriter, r *http.Request) {
	if !h.labkesda(w, r) {
		return
	}
	sp, ok := h.s.Ambil(r.PathValue("kode"))
	if !ok {
		http.NotFound(w, r)
		return
	}
	base := h.base(r, "Label tabung "+sp.Kode, "beranda")
	if sp.Status == StatusDitolak {
		base.Pesan = "Label tabung tidak dapat dicetak untuk spesimen yang sudah ditolak."
		h.halamanSpesimen(w, r, http.StatusUnprocessableEntity, base, sp.Kode)
		return
	}
	if !h.catatCetak(r.Context(), w, h.oleh(r), "PRINT label spesimen", sp.Kode) {
		return
	}
	p := cetakPage{page: base}
	h.isiDetailCetak(&p, sp)
	h.renderCetak(w, "labkesda_cetak_label", p)
}

func (h *Handler) cetakKuitansi(w http.ResponseWriter, r *http.Request) {
	if !h.labkesda(w, r) {
		return
	}
	sp, ok := h.s.Ambil(r.PathValue("kode"))
	if !ok {
		http.NotFound(w, r)
		return
	}
	base := h.base(r, "Kuitansi "+sp.Kode, "beranda")
	if !sp.Mandiri || sp.Bayar == nil {
		base.Pesan = "Kuitansi hanya tersedia untuk pasien mandiri yang retribusinya sudah lunas."
		h.halamanSpesimen(w, r, http.StatusUnprocessableEntity, base, sp.Kode)
		return
	}
	if !h.catatCetak(r.Context(), w, h.oleh(r), "PRINT kuitansi lab mandiri", sp.Kode) {
		return
	}
	p := cetakPage{page: base, Ditolak: sp.Status == StatusDitolak}
	h.isiDetailCetak(&p, sp)
	h.renderCetak(w, "labkesda_cetak_kuitansi", p)
}
