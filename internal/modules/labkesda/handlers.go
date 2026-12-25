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
	mux.HandleFunc("GET "+Awalan+"/mandiri", h.mandiri)
	mux.HandleFunc("GET "+Awalan+"/mandiri/baru", h.mandiriBaruForm)
	mux.HandleFunc("POST "+Awalan+"/mandiri/baru", h.mandiriBaruSimpan)
	mux.HandleFunc("POST "+Awalan+"/mandiri/daftar", h.mandiriDaftar)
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
	Kode            string

	S       Spesimen
	AsalNm  string
	Tes     []pilihanTes
	Isi     map[string]string
	Rujukan []Baris

	// Pendaftaran pasien mandiri.
	Tarif         []TarifLab
	Q             string
	Hasil         []loket.Pasien
	F, Err        map[string]string
	DesaPil       []loket.DesaOpsi
	Sensitif      bool
	Ceklis        []ItemCeklis
	Asal          string
	TotalSpesimen int
}

// Baris adalah satu spesimen pada daftar, dengan nama Puskesmas asal.
type Baris struct {
	S      Spesimen
	AsalNm string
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
		h.lk.Catat(h.oleh(r), "DENIED "+r.Method+" "+r.URL.Path, "bukan petugas Labkesda")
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

func (h *Handler) baris(daftar []Spesimen) []Baris {
	out := make([]Baris, 0, len(daftar))
	for _, x := range daftar {
		out = append(out, Baris{S: x, AsalNm: h.asal(x)})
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
		}
	}
	if p.Isi == nil {
		p.Isi = sp.Hasil
	}
	h.render(w, status, "labkesda_spesimen", p)
}

func (h *Handler) detail(w http.ResponseWriter, r *http.Request) {
	if !h.labkesda(w, r) {
		return
	}
	p := h.base(r, "Spesimen", "beranda")
	h.lk.Catat(h.oleh(r), "VIEW spesimen Labkesda", r.PathValue("kode"))
	if r.URL.Query().Get("ok") != "" {
		p.Berhasil = "Perubahan tersimpan."
	}
	h.halamanSpesimen(w, r, http.StatusOK, p, r.PathValue("kode"))
}

// aksi menjalankan satu langkah dan menampilkan ulang halaman spesimen bila gagal.
func (h *Handler) aksi(w http.ResponseWriter, r *http.Request, f func(kode string) error, isi map[string]string) {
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
		p.Pesan, p.Isi = pesan(err), isi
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
	}, nil)
}

func (h *Handler) tolak(w http.ResponseWriter, r *http.Request) {
	h.aksi(w, r, func(kode string) error {
		_, err := h.s.Tolak(r.Context(), kode, r.PostFormValue("alasan"), h.olehNama(r), h.oleh(r))
		return err
	}, nil)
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

func (h *Handler) hasil(w http.ResponseWriter, r *http.Request) {
	h.aksi(w, r, func(kode string) error {
		sp, err := h.s.IsiHasil(r.Context(), kode, h.nilaiForm(r, kode), r.PostFormValue("catatan"), h.olehNama(r), h.oleh(r))
		if err != nil || !sp.Mandiri {
			return err
		}
		rujukan := map[string]string{}
		for _, k := range sp.Tes {
			rujukan[k] = r.PostFormValue("r_" + k)
		}
		_, err = h.s.AturRujukan(r.Context(), kode, rujukan, h.oleh(r))
		return err
	}, nil)
}

func (h *Handler) validasi(w http.ResponseWriter, r *http.Request) {
	h.aksi(w, r, func(kode string) error {
		if h.PIN != nil {
			sess, ok := auth.FromContext(r.Context())
			if !ok {
				return rajal.ErrTanpaSesi
			}
			if err := h.PIN.CekPIN(sess, h.oleh(r), r.PostFormValue("pin")); err != nil {
				return fmt.Errorf("validasi hasil spesimen: %w", err)
			}
		}
		dicentang := map[string]bool{}
		for _, it := range CeklisValidasi {
			dicentang[it.Kode] = r.PostFormValue("cek_"+it.Kode) == "1"
		}
		_, err := h.s.ValidasiTerperiksa(r.Context(), kode, dicentang, h.olehNama(r), h.oleh(r))
		return err
	}, nil)
}

// rujukanPuskesmas menampilkan spesimen yang dirujuk Puskesmas ini ke Labkesda beserta statusnya.
func (h *Handler) rujukanPuskesmas(w http.ResponseWriter, r *http.Request) {
	p := h.basePuskesmas(r, "Rujukan ke Labkesda")
	p.Rujukan = h.baris(h.s.Daftar(p.Unit.ID))
	switch r.URL.Query().Get("ok") {
	case "":
	default:
		p.Berhasil = "Spesimen dirujuk ke Labkesda. Tempelkan kode pada tabung dan kirim bersama spesimen."
		p.Kode = r.URL.Query().Get("kode")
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
		p.Rujukan = h.baris(h.s.Daftar(p.Unit.ID))
		h.render(w, http.StatusUnprocessableEntity, "lab_rujukan", p)
		return
	}
	http.Redirect(w, r, "/rme/lab/rujukan?ok=1&kode="+url.QueryEscape(sp.Kode), http.StatusSeeOther)
}
