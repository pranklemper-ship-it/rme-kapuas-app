package labkesda

import (
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/gazali-arch/rme-kapuas-app/internal/config"
	"github.com/gazali-arch/rme-kapuas-app/internal/modules/loket"
	"github.com/gazali-arch/rme-kapuas-app/internal/modules/rajal"
	"github.com/gazali-arch/rme-kapuas-app/internal/modules/workspace"
	"github.com/gazali-arch/rme-kapuas-app/internal/platform/audit"
	"github.com/gazali-arch/rme-kapuas-app/internal/platform/auth"
	"github.com/gazali-arch/rme-kapuas-app/internal/platform/web"
)

// Awalan adalah awalan alamat ruang kerja Labkesda. main.go memasangnya pada middleware auth.
const Awalan = "/labkesda"

// PeranLab adalah kode peran pencatat jejak bila tidak ada sesi (uji unit).
const PeranLab = "lab_analyst"

// Handler melayani layar Labkesda dan layar rujukan di laboratorium Puskesmas.
type Handler struct {
	cfg config.Config
	r   *web.Renderer
	s   *Store
	lk  *loket.Store
	// PIN memeriksa PIN tanda tangan PJ Laboratorium saat validasi. nil: tanpa tanda tangan (uji unit).
	PIN rajal.PemeriksaPIN
	// Audit adalah pencatat jejak gagal-tertutup untuk cetak hasil dan ekspor rekap. nil (uji unit) memakai lk.Catat.
	Audit audit.Pencatat
}

// New membuat Handler.
func New(cfg config.Config, r *web.Renderer, s *Store, lk *loket.Store) *Handler {
	return &Handler{cfg: cfg, r: r, s: s, lk: lk}
}

// Routes mendaftarkan rute Labkesda (/labkesda) dan rujukan dari laboratorium Puskesmas (/rme/lab/...).
func (h *Handler) Routes(mux *http.ServeMux) {
	mux.HandleFunc("GET "+Awalan, h.beranda)
	mux.HandleFunc("GET "+Awalan+"/cari", h.cari)
	mux.HandleFunc("GET "+Awalan+"/spesimen/{kode}", h.detail)
	mux.HandleFunc("POST "+Awalan+"/spesimen/{kode}/terima", h.terima)
	mux.HandleFunc("POST "+Awalan+"/spesimen/{kode}/tolak", h.tolak)
	mux.HandleFunc("POST "+Awalan+"/spesimen/{kode}/hasil", h.hasil)
	mux.HandleFunc("POST "+Awalan+"/spesimen/{kode}/validasi", h.validasi)
	mux.HandleFunc("POST "+Awalan+"/spesimen/{kode}/bayar", h.bayar)
	mux.HandleFunc("GET "+Awalan+"/spesimen/{kode}/cetak", h.cetakHasil)
	mux.HandleFunc("GET "+Awalan+"/spesimen/{kode}/label", h.cetakLabel)
	mux.HandleFunc("GET "+Awalan+"/spesimen/{kode}/kuitansi", h.cetakKuitansi)
	mux.HandleFunc("GET "+Awalan+"/mandiri", h.mandiri)
	mux.HandleFunc("GET "+Awalan+"/mandiri/baru", h.mandiriBaruForm)
	mux.HandleFunc("POST "+Awalan+"/mandiri/baru", h.mandiriBaruSimpan)
	mux.HandleFunc("POST "+Awalan+"/mandiri/daftar", h.mandiriDaftar)
	mux.HandleFunc("GET "+Awalan+"/rekap", h.rekap)
	mux.HandleFunc("GET "+Awalan+"/rekap/ekspor.xlsx", h.rekapXLSX)
	// Sisi Puskesmas (izin laboratorium Puskesmas, awalan /rme/lab).
	mux.HandleFunc("GET /rme/lab/rujukan", h.rujukanPuskesmas)
	mux.HandleFunc("POST /rme/lab/{vid}/rujuk", h.rujuk)
}

type pilihanTes struct {
	Kode, Nama, LOINC, Satuan string
}

type page struct {
	web.Base
	WS    *workspace.Workspace
	All   []*workspace.Workspace
	Unit  loket.Unit
	Units []loket.Unit
	Tab   string
	Now   time.Time

	Pesan, Berhasil string
	Status          string
	Daftar          []Baris
	Hitung          map[string]int
	Asal            string
	TotalSpesimen   int
	Kode            string

	S       Spesimen
	AsalNm  string
	Tes     []pilihanTes
	Isi     map[string]string
	Rujukan []Baris

	// Pendaftaran pasien mandiri.
	Tarif           []TarifLab
	Q               string
	Hasil           []loket.Pasien
	F, Err          map[string]string
	DesaPil         []loket.DesaOpsi
	Sensitif        bool
	Ceklis          []ItemCeklis
	IsiRujukan      map[string]string
	IsiCatatan      string
	AdaIsiCatatan   bool
	AlasanTolak     string
	TolakGagal      bool
	KondisiGagal    string
	MandiriPengirim string
	MandiriTes      map[string]bool
	CekDicentang    map[string]bool
}

// Baris adalah satu spesimen pada daftar, dengan nama Puskesmas asal.
type Baris struct {
	S           Spesimen
	AsalNm      string
	AlasanTolak string
}

func (h *Handler) base(r *http.Request, judul, tab string) page {
	p := page{
		Base: web.Base{Version: h.cfg.Version, Title: judul, Staging: h.cfg.Staging(), TimeoutMS: h.cfg.FragmentTimeoutMS},
		WS:   workspace.BySlug("labkesda"), Tab: tab, Now: h.lk.Now(), Units: h.lk.Units,
	}
	auth.IsiBase(r.Context(), &p.Base)
	return p
}

// basePuskesmas menyiapkan halaman di layout RME untuk laboratorium Puskesmas.
func (h *Handler) basePuskesmas(r *http.Request, judul string) page {
	p := h.base(r, judul, "rujukan")
	p.WS, p.All, p.Unit, p.Fokus = workspace.BySlug("rme"), workspace.Catalog, h.lk.UnitByID(auth.UnitID(r)), true
	return p
}

func (h *Handler) render(w http.ResponseWriter, status int, nama string, p page) {
	if err := h.r.Render(w, status, nama, "layout", p); err != nil {
		log.Printf("render %s: %v", nama, err)
		http.Error(w, "Terjadi gangguan pada server. Coba lagi.", http.StatusInternalServerError)
	}
}

func (h *Handler) oleh(r *http.Request) audit.Pelaku { return auth.PelakuDari(r, PeranLab) }

func (h *Handler) olehNama(r *http.Request) string {
	if sess, ok := auth.FromContext(r.Context()); ok {
		return sess.Nama
	}
	return PeranLab
}

// labkesda memastikan peran aktif bertugas di Labkesda. Peran lab_analyst juga dipakai di Puskesmas, jadi izin saja
// tidak cukup: analis Puskesmas ditolak di ruang kerja ini.
func (h *Handler) labkesda(w http.ResponseWriter, r *http.Request) bool {
	if sess, ok := auth.FromContext(r.Context()); ok && sess.Aktif.FacilityID != UnitLabkesda {
		pola := r.Pattern
		if pola == "" {
			pola = r.Method + " " + Awalan
		} else if !strings.Contains(pola, " ") {
			pola = r.Method + " " + pola
		}
		h.lk.Catat(h.oleh(r), "DENIED "+pola, "bukan petugas Labkesda")
		http.Error(w, "Ruang kerja ini hanya untuk petugas Labkesda Kabupaten.", http.StatusForbidden)
		return false
	}
	return true
}

func (h *Handler) namaUnit(id string) string {
	for _, u := range h.lk.Units {
		if u.ID == id {
			return u.Nama
		}
	}
	return id
}

func alasanDitolakTerakhir(sp Spesimen) string {
	if sp.Status != StatusDitolak {
		return ""
	}
	for i := len(sp.Riwayat) - 1; i >= 0; i-- {
		if sp.Riwayat[i].Status == StatusDitolak {
			return sp.Riwayat[i].Catatan
		}
	}
	return ""
}

func (h *Handler) baris(daftar []Spesimen) []Baris {
	out := make([]Baris, 0, len(daftar))
	for _, x := range daftar {
		out = append(out, Baris{S: x, AsalNm: h.asal(x), AlasanTolak: alasanDitolakTerakhir(x)})
	}
	return out
}

// asal menamai asal spesimen: Puskesmas pengirim, atau "Pasien mandiri" bila datang sendiri ke Labkesda.
func (h *Handler) asal(x Spesimen) string {
	if x.Mandiri {
		return "Pasien mandiri"
	}
	return h.namaUnit(x.UnitAsal)
}

func pesan(err error) string {
	var en ErrNilai
	if errors.As(err, &en) {
		return kapital(en.Error()) + "."
	}
	if errors.Is(err, auth.ErrPINKosong) {
		return "Isi PIN tanda tangan."
	}
	for _, aman := range []error{ErrTidakAda, ErrStatus, ErrBerubah, ErrTesKosong, ErrTesTidak, ErrKunjungan, ErrSudahDirujuk, ErrAlasan, ErrBelumLengkap,
		ErrBelumBayar, ErrSudahBayar, ErrBukanMandiri, ErrPasienMandiri, ErrHasilPanjang, ErrCeklis, ErrRujukan,
		auth.ErrPINBelumAda, auth.ErrPINSalah, auth.ErrPINDiblokir, rajal.ErrTanpaSesi} {
		if errors.Is(err, aman) {
			return kapital(aman.Error()) + "."
		}
	}
	log.Printf("labkesda: %v", err)
	return "Perubahan belum tersimpan karena gangguan. Coba lagi."
}

func kapital(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

func (h *Handler) beranda(w http.ResponseWriter, r *http.Request) {
	if !h.labkesda(w, r) {
		return
	}
	p := h.base(r, "Labkesda", "beranda")
	h.lk.Catat(h.oleh(r), "VIEW daftar spesimen Labkesda", "labkesda")
	switch st := strings.TrimSpace(r.URL.Query().Get("status")); st {
	case StatusDikirim, StatusDiterima, StatusDiperiksa, StatusSelesai, StatusDitolak:
		p.Status = st
	}
	asal := strings.TrimSpace(r.URL.Query().Get("asal"))
	switch asal {
	case "rujukan", "mandiri":
		p.Asal = asal
	default:
		for _, u := range h.lk.Units {
			if u.ID == asal {
				p.Asal = u.ID
				break
			}
		}
	}
	p.Q = strings.TrimSpace(r.URL.Query().Get("q"))
	if rs := []rune(p.Q); len(rs) > 80 {
		p.Q = string(rs[:80])
	}
	qLow := strings.ToLower(p.Q)
	p.Hitung = map[string]int{}
	for _, x := range h.s.Daftar("") {
		p.TotalSpesimen++
		p.Hitung[x.Status]++
		if p.Status != "" && p.Status != x.Status {
			continue
		}
		switch p.Asal {
		case "rujukan":
			if x.Mandiri {
				continue
			}
		case "mandiri":
			if !x.Mandiri {
				continue
			}
		case "":
		default:
			if x.Mandiri || x.UnitAsal != p.Asal {
				continue
			}
		}
		asalNm := h.asal(x)
		if qLow != "" &&
			!strings.Contains(strings.ToLower(x.Kode), qLow) &&
			!strings.Contains(strings.ToLower(x.NamaSamar), qLow) &&
			!strings.Contains(strings.ToLower(asalNm), qLow) {
			continue
		}
		p.Daftar = append(p.Daftar, Baris{S: x, AsalNm: asalNm})
	}
	if k := r.URL.Query().Get("galat"); k != "" {
		p.Pesan = "Kode spesimen tidak ditemukan. Periksa barcode lalu ulangi."
	}
	h.render(w, http.StatusOK, "labkesda_beranda", p)
}

// cari membuka spesimen dari kode barcode (hasil pindai).
func (h *Handler) cari(w http.ResponseWriter, r *http.Request) {
	if !h.labkesda(w, r) {
		return
	}
	sp, ok := h.s.Ambil(r.URL.Query().Get("kode"))
	if !ok {
		http.Redirect(w, r, Awalan+"?galat=1", http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, Awalan+"/spesimen/"+url.PathEscape(sp.Kode), http.StatusSeeOther)
}

func (h *Handler) halamanSpesimen(w http.ResponseWriter, r *http.Request, status int, p page, kode string) {
	sp, ok := h.s.Ambil(kode)
	if !ok {
		http.NotFound(w, r)
		return
	}
	p.S, p.AsalNm, p.Ceklis = sp, h.asal(sp), CeklisValidasi
	tarif := h.s.DaftarTarif()
	for _, k := range sp.Tes {
		if sp.Mandiri {
			for _, t := range tarif {
				if t.Kode == k {
					p.Tes = append(p.Tes, pilihanTes{Kode: t.Kode, Nama: t.Uraian})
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
	if p.Isi == nil {
		p.Isi = sp.Hasil
	}
	if p.IsiRujukan == nil {
		p.IsiRujukan = sp.Rujukan
	}
	if !p.AdaIsiCatatan {
		p.IsiCatatan = sp.Catatan
	}
	h.render(w, status, "labkesda_spesimen", p)
}

func (h *Handler) detail(w http.ResponseWriter, r *http.Request) {
	if !h.labkesda(w, r) {
		return
	}
	kode := r.PathValue("kode")
	sp, ok := h.s.Ambil(kode)
	if !ok {
		http.NotFound(w, r)
		return
	}
	p := h.base(r, "Spesimen", "beranda")
	h.lk.Catat(h.oleh(r), "VIEW spesimen Labkesda", sp.Kode)
	if r.URL.Query().Get("ok") != "" {
		p.Berhasil = "Perubahan tersimpan."
	}
	switch r.URL.Query().Get("pdf") {
	case "tidak":
		p.Pesan = "Cetak PDF ber-QR belum tersedia di server ini (Typst belum terpasang). Gunakan tombol Cetak hasil."
	case "gagal":
		p.Pesan = "PDF ber-QR belum dapat dibuat. Coba lagi atau gunakan tombol Cetak hasil."
	}
	h.halamanSpesimen(w, r, http.StatusOK, p, sp.Kode)
}

// aksi menjalankan satu langkah dan menampilkan ulang halaman spesimen bila gagal.
func (h *Handler) aksi(w http.ResponseWriter, r *http.Request, f func(kode string) error, padaGagal func(p *page)) {
	if !h.labkesda(w, r) {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Formulir tidak dapat dibaca.", http.StatusBadRequest)
		return
	}
	kode := strings.ToUpper(r.PathValue("kode"))
	if err := f(kode); err != nil {
		p := h.base(r, "Spesimen", "beranda")
		p.Pesan = pesan(err)
		if padaGagal != nil {
			padaGagal(&p)
		}
		if errors.Is(err, ErrTidakAda) {
			http.NotFound(w, r)
			return
		}
		h.halamanSpesimen(w, r, http.StatusUnprocessableEntity, p, kode)
		return
	}
	http.Redirect(w, r, Awalan+"/spesimen/"+url.PathEscape(kode)+"?ok=1", http.StatusSeeOther) // #nosec G710 -- kode dari spesimen yang ditemukan
}

func (h *Handler) terima(w http.ResponseWriter, r *http.Request) {
	h.aksi(w, r, func(kode string) error {
		_, err := h.s.TerimaKondisi(r.Context(), kode, r.PostFormValue("kondisi"), h.olehNama(r), h.oleh(r))
		return err
	}, func(p *page) {
		p.KondisiGagal = r.PostFormValue("kondisi")
	})
}

func (h *Handler) tolak(w http.ResponseWriter, r *http.Request) {
	h.aksi(w, r, func(kode string) error {
		_, err := h.s.Tolak(r.Context(), kode, r.PostFormValue("alasan"), h.olehNama(r), h.oleh(r))
		return err
	}, func(p *page) {
		p.AlasanTolak = r.PostFormValue("alasan")
		p.TolakGagal = true
	})
}

func (h *Handler) nilaiForm(r *http.Request, kode string) map[string]string {
	nilai := map[string]string{}
	if sp, ok := h.s.Ambil(kode); ok {
		for _, k := range sp.Tes {
			nilai[k] = r.PostFormValue("n_" + k)
		}
	}
	return nilai
}

func (h *Handler) rujukanForm(r *http.Request, kode string) map[string]string {
	rujukan := map[string]string{}
	if sp, ok := h.s.Ambil(kode); ok {
		for _, k := range sp.Tes {
			rujukan[k] = r.PostFormValue("r_" + k)
		}
	}
	return rujukan
}

func (h *Handler) hasil(w http.ResponseWriter, r *http.Request) {
	var isi, rujukan map[string]string
	var catatan string
	h.aksi(w, r, func(kode string) error {
		isi = h.nilaiForm(r, kode)
		catatan = r.PostFormValue("catatan")
		sp, ok := h.s.Ambil(kode)
		if !ok {
			return ErrTidakAda
		}
		if sp.Mandiri {
			rujukan = h.rujukanForm(r, kode)
			_, err := h.s.IsiHasilMandiri(r.Context(), kode, isi, rujukan, catatan, h.olehNama(r), h.oleh(r))
			return err
		}
		_, err := h.s.IsiHasil(r.Context(), kode, isi, catatan, h.olehNama(r), h.oleh(r))
		return err
	}, func(p *page) {
		p.Isi = isi
		p.IsiRujukan = rujukan
		p.IsiCatatan = catatan
		p.AdaIsiCatatan = true
	})
}

func (h *Handler) validasi(w http.ResponseWriter, r *http.Request) {
	var dicentang map[string]bool
	h.aksi(w, r, func(kode string) error {
		dicentang = map[string]bool{}
		for _, it := range CeklisValidasi {
			dicentang[it.Kode] = r.PostFormValue("cek_"+it.Kode) == "1"
		}
		if h.PIN != nil {
			sess, ok := auth.FromContext(r.Context())
			if !ok {
				return rajal.ErrTanpaSesi
			}
			if err := h.PIN.CekPIN(sess, h.oleh(r), r.PostFormValue("pin")); err != nil {
				return fmt.Errorf("validasi hasil spesimen: %w", err)
			}
		}
		_, err := h.s.ValidasiTerperiksa(r.Context(), kode, dicentang, h.olehNama(r), h.oleh(r))
		return err
	}, func(p *page) {
		p.CekDicentang = dicentang
	})
}

func (h *Handler) isiDaftarRujukan(p *page, status string) {
	switch strings.TrimSpace(status) {
	case StatusDikirim, StatusDiterima, StatusDiperiksa, StatusSelesai, StatusDitolak:
		p.Status = strings.TrimSpace(status)
	}
	semua := h.s.Daftar(p.Unit.ID)
	p.TotalSpesimen = len(semua)
	p.Hitung = map[string]int{}
	var saring []Spesimen
	for _, x := range semua {
		p.Hitung[x.Status]++
		if p.Status == "" || x.Status == p.Status {
			saring = append(saring, x)
		}
	}
	p.Rujukan = h.baris(saring)
}

// rujukanPuskesmas menampilkan spesimen yang dirujuk Puskesmas ini ke Labkesda beserta statusnya.
func (h *Handler) rujukanPuskesmas(w http.ResponseWriter, r *http.Request) {
	p := h.basePuskesmas(r, "Rujukan ke Labkesda")
	h.lk.Catat(h.oleh(r), "VIEW rujukan Labkesda", p.Unit.ID)
	h.isiDaftarRujukan(&p, r.URL.Query().Get("status"))
	switch r.URL.Query().Get("ok") {
	case "":
	default:
		p.Berhasil = "Spesimen dirujuk ke Labkesda. Tempelkan kode pada tabung dan kirim bersama spesimen."
		if sp, ok := h.s.Ambil(r.URL.Query().Get("kode")); ok && !sp.Mandiri && sp.UnitAsal == p.Unit.ID {
			p.Kode = sp.Kode
		}
	}
	h.render(w, http.StatusOK, "lab_rujukan", p)
}

// rujuk membuat spesimen dari permintaan laboratorium satu kunjungan di Puskesmas ini.
func (h *Handler) rujuk(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Formulir tidak dapat dibaca.", http.StatusBadRequest)
		return
	}
	p := h.basePuskesmas(r, "Rujukan ke Labkesda")
	sp, err := h.s.Rujuk(r.Context(), p.Unit.ID, r.PathValue("vid"), r.PostForm["tes"], h.olehNama(r), h.oleh(r))
	if err != nil {
		p.Pesan = pesan(err)
		h.isiDaftarRujukan(&p, "")
		h.render(w, http.StatusUnprocessableEntity, "lab_rujukan", p)
		return
	}
	http.Redirect(w, r, "/rme/lab/rujukan?ok=1&kode="+url.QueryEscape(sp.Kode), http.StatusSeeOther)
}
