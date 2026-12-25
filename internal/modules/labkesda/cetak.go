package labkesda

import (
	"net/http"
)

func (h *Handler) isiDetailCetak(p *page, sp Spesimen) {
	p.S = sp
	p.AsalNm = h.asal(sp)
	p.Isi = sp.Hasil
	tarif := h.s.DaftarTarif()
	p.Tes = nil
	p.RincianTarif = nil
	p.Sensitif = false
	for _, k := range sp.Tes {
		if sp.Mandiri {
			for _, t := range tarif {
				if t.Kode == k {
					p.Tes = append(p.Tes, pilihanTes{Kode: t.Kode, Nama: t.Uraian})
					p.RincianTarif = append(p.RincianTarif, t)
					p.Sensitif = p.Sensitif || t.Sensitif
				}
			}
			continue
		}
		if d, ok := h.s.rj.Cat.LabByKode(k); ok {
			p.Tes = append(p.Tes, pilihanTes{Kode: d.Kode, Nama: d.Nama, LOINC: d.LOINC, Satuan: d.Satuan})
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
	p := h.base(r, "Cetak hasil "+sp.Kode, "beranda")
	if sp.Status != StatusSelesai {
		p.Pesan = "Lembar hasil hanya dapat dicetak setelah divalidasi PJ Laboratorium."
		h.halamanSpesimen(w, r, http.StatusUnprocessableEntity, p, sp.Kode)
		return
	}
	h.isiDetailCetak(&p, sp)
	h.lk.Catat(h.oleh(r), "PRINT hasil spesimen", sp.Kode)
	h.render(w, http.StatusOK, "labkesda_cetak_hasil", p)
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
	p := h.base(r, "Label tabung "+sp.Kode, "beranda")
	if sp.Status == StatusDitolak {
		p.Pesan = "Label tabung tidak dapat dicetak untuk spesimen yang sudah ditolak."
		h.halamanSpesimen(w, r, http.StatusUnprocessableEntity, p, sp.Kode)
		return
	}
	h.isiDetailCetak(&p, sp)
	h.lk.Catat(h.oleh(r), "PRINT label spesimen", sp.Kode)
	h.render(w, http.StatusOK, "labkesda_cetak_label", p)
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
	p := h.base(r, "Kuitansi "+sp.Kode, "beranda")
	if !sp.Mandiri || sp.Bayar == nil {
		p.Pesan = "Kuitansi hanya tersedia untuk pasien mandiri yang retribusinya sudah lunas."
		h.halamanSpesimen(w, r, http.StatusUnprocessableEntity, p, sp.Kode)
		return
	}
	h.isiDetailCetak(&p, sp)
	h.lk.Catat(h.oleh(r), "PRINT kuitansi lab mandiri", sp.Kode)
	h.render(w, http.StatusOK, "labkesda_cetak_kuitansi", p)
}
