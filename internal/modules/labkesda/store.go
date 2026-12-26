// Package labkesda melayani ruang kerja Labkesda Kabupaten (PRD 3.5, tahap 1): menerima rujukan spesimen dari
// laboratorium 26 Puskesmas, melacak status DIKIRIM, DITERIMA, DIPERIKSA, SELESAI (atau DITOLAK) dengan kode spesimen,
// mengisi hasil per parameter (LOINC), memvalidasi dengan PIN PJ Laboratorium, lalu mengirim hasil ke RME Puskesmas pengirim.
// Spesimen hanya memuat data minimum pasien: nama tersamar, jenis kelamin, dan umur.
package labkesda

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	kueri "github.com/gazali-arch/rme-kapuas-app/internal/db"
	"github.com/gazali-arch/rme-kapuas-app/internal/modules/loket"
	"github.com/gazali-arch/rme-kapuas-app/internal/modules/rajal"
	"github.com/gazali-arch/rme-kapuas-app/internal/platform/audit"
)

// UnitLabkesda adalah ID fasilitas Labkesda Kabupaten.
const UnitLabkesda = "labkesda-kapuas"

// Status spesimen.
const (
	StatusDikirim   = "DIKIRIM"
	StatusDiterima  = "DITERIMA"
	StatusDiperiksa = "DIPERIKSA" // semua parameter terisi, menunggu validasi PJ
	StatusSelesai   = "SELESAI"
	StatusDitolak   = "DITOLAK"
)

// Galat yang boleh ditampilkan.
var (
	ErrTidakAda      = errors.New("spesimen tidak ditemukan")
	ErrStatus        = errors.New("langkah ini tidak dapat dilakukan pada status spesimen sekarang")
	ErrBerubah       = errors.New("spesimen berubah saat diproses; muat ulang halaman lalu ulangi")
	ErrTesKosong     = errors.New("pilih minimal satu pemeriksaan yang dirujuk")
	ErrTesTidak      = errors.New("pemeriksaan yang dirujuk tidak ada pada permintaan laboratorium kunjungan ini")
	ErrKunjungan     = errors.New("kunjungan tidak ditemukan pada Puskesmas ini")
	ErrSudahDirujuk  = errors.New("sebagian pemeriksaan ini sudah dirujuk dan masih berjalan")
	ErrAlasan        = errors.New("tulis alasan penolakan minimal 5 huruf")
	ErrBelumLengkap  = errors.New("isi semua hasil pemeriksaan sebelum diserahkan ke PJ Laboratorium")
	ErrBelumBayar    = errors.New("retribusi pasien mandiri belum dibayar; terima pembayaran sebelum pengambilan sampel")
	ErrSudahBayar    = errors.New("retribusi spesimen ini sudah dibayar")
	ErrBukanMandiri  = errors.New("langkah ini hanya untuk pasien mandiri")
	ErrPasienMandiri = errors.New("pilih pasien yang terdaftar lebih dulu")
	ErrHasilPanjang  = errors.New("hasil terlalu panjang (paling banyak 60 huruf)")
)

// ErrNilai menandai nilai yang tidak sah untuk satu pemeriksaan.
type ErrNilai struct{ Nama string }

func (e ErrNilai) Error() string {
	return "nilai " + e.Nama + " tidak sah (angka dengan paling banyak satu desimal, atau salah satu pilihan)"
}

// Langkah adalah satu perubahan status (jejak spesimen).
type Langkah struct {
	Status  string    `json:"status"`
	Waktu   time.Time `json:"waktu"`
	Oleh    string    `json:"oleh"`
	Catatan string    `json:"catatan,omitempty"`
}

// Spesimen adalah satu spesimen rujukan.
type Spesimen struct {
	Kode      string            `json:"kode"`
	VID       string            `json:"vid"`
	UnitAsal  string            `json:"unit_asal"`
	NamaSamar string            `json:"nama_samar"`
	JK        string            `json:"jk"`
	Umur      string            `json:"umur"`
	Tes       []string          `json:"tes"`
	Status    string            `json:"status"`
	Hasil     map[string]string `json:"hasil,omitempty"`
	Catatan   string            `json:"catatan,omitempty"`
	Riwayat   []Langkah         `json:"riwayat"`
	Dibuat    time.Time         `json:"dibuat"`
	// Pasien mandiri: datang sendiri ke Labkesda tanpa rujukan Puskesmas (VID kosong, UnitAsal = UnitLabkesda).
	Mandiri  bool        `json:"mandiri,omitempty"`
	NoRM     string      `json:"no_rm,omitempty"`
	Pengirim string      `json:"pengirim,omitempty"` // dokter pengirim, boleh kosong
	Tagihan  int         `json:"tagihan,omitempty"`  // retribusi menurut tarif Labkesda saat pendaftaran
	Bayar    *Pembayaran `json:"bayar,omitempty"`
	// Kondisi spesimen saat diterima (KMK 2011/2022 Standar MI 4) dan nilai rujukan per pemeriksaan pasien mandiri.
	Kondisi string            `json:"kondisi,omitempty"`
	Rujukan map[string]string `json:"rujukan,omitempty"`
}

// Pembayaran mencatat penerimaan retribusi tunai pasien mandiri. Nomor kuitansi = kode spesimen.
type Pembayaran struct {
	Waktu  time.Time `json:"waktu"`
	Oleh   string    `json:"oleh"`
	Jumlah int       `json:"jumlah"`
}

// Final menyatakan spesimen sudah selesai atau ditolak (tidak berubah lagi).
func (s Spesimen) Final() bool { return s.Status == StatusSelesai || s.Status == StatusDitolak }

func (s Spesimen) salin() Spesimen {
	c := s
	c.Tes = append([]string(nil), s.Tes...)
	if s.Bayar != nil {
		b := *s.Bayar
		c.Bayar = &b
	}
	c.Riwayat = append([]Langkah(nil), s.Riwayat...)
	if s.Rujukan != nil {
		c.Rujukan = make(map[string]string, len(s.Rujukan))
		for k, v := range s.Rujukan {
			c.Rujukan[k] = v
		}
	}
	c.Hasil = make(map[string]string, len(s.Hasil))
	for k, v := range s.Hasil {
		c.Hasil[k] = v
	}
	return c
}

// PenerimaHasil memasukkan hasil Labkesda ke RME Puskesmas pengirim (dipenuhi *lab.Store).
type PenerimaHasil interface {
	TerimaHasilRujukan(ctx context.Context, vid, kode string, nilai map[string]string, validOleh string) error
}

// Penyimpan menulis spesimen ke database. Baru memberi kode urut per tahun dalam satu transaksi.
type Penyimpan interface {
	Baru(ctx context.Context, s Spesimen) (string, error)
	Ubah(ctx context.Context, s Spesimen, statusLama string) error
	Muat(ctx context.Context, sejak time.Time) ([]Spesimen, error)
}

// Store menyimpan spesimen di memori, ditulis lebih dulu ke Penyimpan bila dipasang.
type Store struct {
	mu         sync.Mutex
	validasiMu sync.Mutex // menyerialkan Validasi dengan Validasi/IsiHasil/IsiHasilMandiri/AturRujukan agar TerimaHasilRujukan tidak ganda atau memakai hasil basi saat balapan
	rj         *rajal.Store
	data       map[string]*Spesimen
	urut       map[int]int
	proses     map[string]bool // kode spesimen yang sedang dalam DB I/O Ubah
	rujukAktif map[string]bool // "vid\x00kodeTes" yang sedang dalam DB I/O Baru oleh Rujuk
	simpan     Penyimpan
	tarif      []TarifLab
	// Lab menerima hasil yang sudah divalidasi. nil: hasil tidak dikirim (uji unit).
	Lab PenerimaHasil
}

// NewStore membuat Store.
func NewStore(rj *rajal.Store) *Store {
	return &Store{rj: rj, data: map[string]*Spesimen{}, urut: map[int]int{}, proses: map[string]bool{}, rujukAktif: map[string]bool{}}
}

func (s *Store) now() time.Time { return s.rj.Lk.Now().Truncate(time.Microsecond) }

// PakaiPenyimpan memuat spesimen 90 hari terakhir dan menulis ke database berikutnya.
func (s *Store) PakaiPenyimpan(ctx context.Context, p Penyimpan) error {
	daftar, err := p.Muat(ctx, s.now().Add(-loket.JendelaMuat))
	if err != nil {
		return fmt.Errorf("muat spesimen: %w", err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.simpan = p
	for i := range daftar {
		x := daftar[i]
		s.data[x.Kode] = &x
	}
	return nil
}

func kodeSpesimen(tahun, urut int) string { return fmt.Sprintf("LAB-%d-%04d", tahun, urut) }

// Rujuk membuat spesimen dari kunjungan unit asal untuk pemeriksaan tes (kode parameter) yang ada pada permintaan
// laboratoriumnya. Pemeriksaan yang sedang dirujuk dan belum final tidak boleh dirujuk lagi.
func (s *Store) Rujuk(ctx context.Context, unit, vid string, tes []string, olehNama string, oleh audit.Pelaku) (Spesimen, error) {
	b, ok := s.rj.Lk.KunjunganByID(vid)
	if !ok || s.rj.Lk.UnitKunjungan(vid) != unit {
		return Spesimen{}, ErrKunjungan
	}
	if len(tes) == 0 {
		return Spesimen{}, ErrTesKosong
	}
	diminta := map[string]bool{}
	for _, k := range s.rj.Get(vid).Multi["lab"] {
		diminta[k] = true
	}
	pilih := map[string]bool{}
	var urut []string
	for _, k := range tes {
		if !diminta[k] {
			return Spesimen{}, ErrTesTidak
		}
		if !pilih[k] {
			pilih[k] = true
			urut = append(urut, k)
		}
	}
	sort.Strings(urut)
	now := s.now()
	sp := Spesimen{VID: vid, UnitAsal: unit, NamaSamar: b.P.NamaSamar(), JK: b.P.JK, Umur: b.P.Umur(now), Tes: urut, Status: StatusDikirim, Dibuat: now,
		Riwayat: []Langkah{{Status: StatusDikirim, Waktu: now, Oleh: olehNama}}}
	s.mu.Lock()
	for _, x := range s.data {
		if x.VID != vid || x.Status == StatusDitolak {
			continue
		}
		for _, k := range x.Tes {
			if pilih[k] {
				s.mu.Unlock()
				return Spesimen{}, ErrSudahDirujuk
			}
		}
	}
	if s.rujukAktif == nil {
		s.rujukAktif = map[string]bool{}
	}
	for _, k := range urut {
		if s.rujukAktif[vid+"\x00"+k] {
			s.mu.Unlock()
			return Spesimen{}, ErrSudahDirujuk
		}
	}
	if s.simpan == nil {
		tahun := now.In(loket.WIB).Year()
		s.urut[tahun]++
		sp.Kode = kodeSpesimen(tahun, s.urut[tahun])
		cp := sp.salin()
		s.data[sp.Kode] = &cp
		s.mu.Unlock()
		s.rj.Lk.Catat(oleh, "CREATE rujukan spesimen", sp.Kode+" "+unit)
		return sp.salin(), nil
	}
	for _, k := range urut {
		s.rujukAktif[vid+"\x00"+k] = true
	}
	simpan := s.simpan
	s.mu.Unlock()

	_, err := func() (kode string, err error) {
		sukses := false
		defer func() {
			s.mu.Lock()
			for _, k := range urut {
				delete(s.rujukAktif, vid+"\x00"+k)
			}
			if sukses {
				sp.Kode = kode
				cp := sp.salin()
				s.data[sp.Kode] = &cp
			}
			s.mu.Unlock()
		}()
		k, e := simpan.Baru(ctx, sp)
		if e != nil {
			return "", fmt.Errorf("simpan spesimen: %w", e)
		}
		sukses = true
		return k, nil
	}()
	if err != nil {
		return Spesimen{}, err
	}
	s.rj.Lk.Catat(oleh, "CREATE rujukan spesimen", sp.Kode+" "+unit)
	return sp.salin(), nil
}

// Daftar mengembalikan spesimen (terbaru lebih dulu). asal kosong: semua Puskesmas.
func (s *Store) Daftar(asal string) []Spesimen {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Spesimen, 0, len(s.data))
	for _, x := range s.data {
		if asal == "" || x.UnitAsal == asal {
			out = append(out, x.salin())
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].Dibuat.Equal(out[j].Dibuat) {
			return out[i].Dibuat.After(out[j].Dibuat)
		}
		return out[i].Kode > out[j].Kode
	})
	return out
}

type pembacaKode interface {
	AmbilByKode(ctx context.Context, kode string) (Spesimen, bool, error)
}

type pembacaPeriode interface {
	MuatPeriode(ctx context.Context, dari, sampai time.Time) ([]Spesimen, error)
}

// Ambil mengembalikan satu spesimen menurut kodenya. Bila tidak ada di cache memori (misalnya lebih dari 90 hari
// setelah restart server) dan penyimpan mendukung pembacaKode, fallback membaca langsung dari database.
func (s *Store) Ambil(kode string) (Spesimen, bool) {
	kode = strings.ToUpper(strings.TrimSpace(kode))
	if kode == "" {
		return Spesimen{}, false
	}
	s.mu.Lock()
	if x, ok := s.data[kode]; ok {
		s.mu.Unlock()
		return x.salin(), true
	}
	p := s.simpan
	s.mu.Unlock()
	fb, ok := p.(pembacaKode)
	if !ok {
		return Spesimen{}, false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	x, ada, err := fb.AmbilByKode(ctx, kode)
	if err != nil {
		log.Printf("labkesda: fallback AmbilByKode: %v", err)
		return Spesimen{}, false
	}
	if !ada {
		return Spesimen{}, false
	}
	return x.salin(), true
}

// DaftarPeriode mengembalikan spesimen dengan Dibuat di [dari, sampai) (terbaru lebih dulu).
// Nilai bool true menandakan data dibaca langsung dari database (tidak dibatasi jendela memori 90 hari).
func (s *Store) DaftarPeriode(ctx context.Context, dari, sampai time.Time) ([]Spesimen, bool, error) {
	s.mu.Lock()
	p := s.simpan
	s.mu.Unlock()
	if fb, ok := p.(pembacaPeriode); ok {
		daftar, err := fb.MuatPeriode(ctx, dari, sampai)
		if err != nil {
			return nil, false, fmt.Errorf("muat spesimen periode: %w", err)
		}
		sort.Slice(daftar, func(i, j int) bool {
			if !daftar[i].Dibuat.Equal(daftar[j].Dibuat) {
				return daftar[i].Dibuat.After(daftar[j].Dibuat)
			}
			return daftar[i].Kode > daftar[j].Kode
		})
		return daftar, true, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Spesimen, 0, len(s.data))
	for _, x := range s.data {
		if !x.Dibuat.Before(dari) && x.Dibuat.Before(sampai) {
			out = append(out, x.salin())
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].Dibuat.Equal(out[j].Dibuat) {
			return out[i].Dibuat.After(out[j].Dibuat)
		}
		return out[i].Kode > out[j].Kode
	})
	return out, false, nil
}

// ubah menerapkan perubahan f pada salinan spesimen, menyimpannya di luar kunci s.mu, lalu mengganti data di memori.
func (s *Store) ubah(ctx context.Context, kode string, f func(x *Spesimen) error) (Spesimen, error) {
	kode = strings.ToUpper(strings.TrimSpace(kode))
	if kode == "" {
		return Spesimen{}, ErrTidakAda
	}
	s.mu.Lock()
	asli, ok := s.data[kode]
	if !ok {
		simpanAwal := s.simpan
		s.mu.Unlock()
		fb, bisa := simpanAwal.(pembacaKode)
		if !bisa {
			return Spesimen{}, ErrTidakAda
		}
		dariDB, ada, err := fb.AmbilByKode(ctx, kode)
		if err != nil {
			return Spesimen{}, fmt.Errorf("ambil spesimen: %w", err)
		}
		if !ada {
			return Spesimen{}, ErrTidakAda
		}
		s.mu.Lock()
		if sudah, adaLagi := s.data[kode]; adaLagi {
			asli = sudah
		} else {
			cpDB := dariDB.salin()
			asli = &cpDB
		}
	}
	if s.proses[kode] {
		s.mu.Unlock()
		return Spesimen{}, ErrBerubah
	}
	x := asli.salin()
	lama := x.Status
	if err := f(&x); err != nil {
		s.mu.Unlock()
		return Spesimen{}, err
	}
	simpan := s.simpan
	if simpan == nil {
		cp := x.salin()
		s.data[kode] = &cp
		s.mu.Unlock()
		return x.salin(), nil
	}
	if s.proses == nil {
		s.proses = map[string]bool{}
	}
	s.proses[kode] = true
	s.mu.Unlock()

	err := func() error {
		sukses := false
		defer func() {
			s.mu.Lock()
			delete(s.proses, kode)
			if sukses {
				cp := x.salin()
				s.data[kode] = &cp
			}
			s.mu.Unlock()
		}()
		if e := simpan.Ubah(ctx, x, lama); e != nil {
			return fmt.Errorf("simpan spesimen: %w", e)
		}
		sukses = true
		return nil
	}()
	if err != nil {
		return Spesimen{}, err
	}
	return x.salin(), nil
}

func (s *Store) langkah(x *Spesimen, status, oleh, catatan string) {
	x.Status = status
	x.Riwayat = append(x.Riwayat, Langkah{Status: status, Waktu: s.now(), Oleh: oleh, Catatan: catatan})
}

// Terima mencatat spesimen diterima di Labkesda (pemindaian barcode).
func (s *Store) Terima(ctx context.Context, kode, olehNama string, oleh audit.Pelaku) (Spesimen, error) {
	return s.TerimaKondisi(ctx, kode, "", olehNama, oleh)
}

// Tolak menolak spesimen (mis. volume kurang, hemolisis) dengan alasan. Spesimen ditolak tidak berubah lagi dan dapat
// dirujuk ulang oleh Puskesmas.
func (s *Store) Tolak(ctx context.Context, kode, alasan, olehNama string, oleh audit.Pelaku) (Spesimen, error) {
	alasan = strings.TrimSpace(alasan)
	if len([]rune(alasan)) < 5 {
		return Spesimen{}, ErrAlasan
	}
	if r := []rune(alasan); len(r) > 200 {
		alasan = string(r[:200])
	}
	x, err := s.ubah(ctx, kode, func(x *Spesimen) error {
		if x.Status != StatusDikirim && x.Status != StatusDiterima {
			return ErrStatus
		}
		s.langkah(x, StatusDitolak, olehNama, alasan)
		return nil
	})
	if err == nil {
		s.rj.Lk.Catat(oleh, "UPDATE spesimen ditolak", x.Kode)
	}
	return x, err
}

// IsiHasil menyimpan hasil per parameter (boleh sebagian). Bila semua parameter terisi, status menjadi DIPERIKSA
// (menunggu validasi PJ); bila ada yang dikosongkan lagi, kembali ke DITERIMA.
func (s *Store) IsiHasil(ctx context.Context, kode string, nilai map[string]string, catatan, olehNama string, oleh audit.Pelaku) (Spesimen, error) {
	s.validasiMu.Lock()
	defer s.validasiMu.Unlock()
	x, err := s.ubah(ctx, kode, func(x *Spesimen) error {
		if x.Status != StatusDiterima && x.Status != StatusDiperiksa {
			return ErrStatus
		}
		hasil := map[string]string{}
		for _, k := range x.Tes {
			v := strings.TrimSpace(nilai[k])
			if v == "" {
				continue
			}
			if x.Mandiri {
				// Hasil pasien mandiri disalin analis dari alat/pemeriksaan (nilai dan satuan); tanpa tanda abnormal otomatis.
				if _, ok := s.tarifByKode(k); !ok {
					return ErrTesTidak
				}
				if len([]rune(v)) > 60 {
					return ErrHasilPanjang
				}
				hasil[k] = v
				continue
			}
			d, ok := s.rj.Cat.LabByKode(k)
			if !ok {
				return ErrTesTidak
			}
			if _, ok := d.TandaiHasil(v, x.JK); !ok {
				return ErrNilai{d.Nama}
			}
			hasil[k] = d.NilaiBaku(v)
		}
		x.Hasil = hasil
		if r := []rune(strings.TrimSpace(catatan)); len(r) > 500 {
			x.Catatan = string(r[:500])
		} else {
			x.Catatan = strings.TrimSpace(catatan)
		}
		lengkap := len(hasil) == len(x.Tes)
		switch {
		case lengkap && x.Status == StatusDiterima:
			s.langkah(x, StatusDiperiksa, olehNama, "")
		case !lengkap && x.Status == StatusDiperiksa:
			s.langkah(x, StatusDiterima, olehNama, "hasil dibuka kembali")
		}
		return nil
	})
	if err == nil {
		s.rj.Lk.Catat(oleh, "UPDATE hasil spesimen", x.Kode)
	}
	return x, err
}

// Validasi menyelesaikan spesimen oleh PJ Laboratorium (PIN diperiksa pemanggil): hasil dikirim ke RME Puskesmas
// pengirim sebagai hasil tervalidasi, lalu status menjadi SELESAI.
func (s *Store) Validasi(ctx context.Context, kode, olehNama string, oleh audit.Pelaku) (Spesimen, error) {
	return s.validasi(ctx, kode, "", olehNama, oleh)
}

// validasi menjalankan Validasi dengan catatan tambahan pada jejak langkah SELESAI.
func (s *Store) validasi(ctx context.Context, kode, tambahan, olehNama string, oleh audit.Pelaku) (Spesimen, error) {
	s.validasiMu.Lock()
	defer s.validasiMu.Unlock()
	cur, ok := s.Ambil(kode)
	if !ok {
		return Spesimen{}, ErrTidakAda
	}
	if cur.Status != StatusDiperiksa {
		if cur.Status == StatusDiterima {
			return Spesimen{}, ErrBelumLengkap
		}
		return Spesimen{}, ErrStatus
	}
	if s.Lab != nil && !cur.Mandiri {
		if err := s.Lab.TerimaHasilRujukan(ctx, cur.VID, cur.Kode, cur.Hasil, "PJ Labkesda: "+olehNama); err != nil {
			return Spesimen{}, fmt.Errorf("kirim hasil ke Puskesmas: %w", err)
		}
	}
	x, err := s.ubah(ctx, cur.Kode, func(x *Spesimen) error {
		if x.Status != StatusDiperiksa {
			return ErrStatus
		}
		cat := "hasil dikirim ke RME " + x.UnitAsal
		if x.Mandiri {
			cat = "hasil diserahkan kepada pasien"
		}
		if tambahan != "" {
			cat += "; " + tambahan
		}
		s.langkah(x, StatusSelesai, olehNama, cat)
		return nil
	})
	if err == nil {
		s.rj.Lk.Catat(oleh, "SIGN hasil spesimen", cur.Kode)
	}
	return x, err
}

// Postgres menyimpan spesimen di PostgreSQL.
type Postgres struct{ Pool *pgxpool.Pool }

// Baru menyimpan spesimen baru dengan kode urut per tahun dalam satu transaksi.
func (pg *Postgres) Baru(ctx context.Context, s Spesimen) (string, error) {
	tx, err := pg.Pool.Begin(ctx)
	if err != nil {
		return "", fmt.Errorf("mulai transaksi: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	q := kueri.New(tx)
	if err := q.KunciNomorSpesimen(ctx); err != nil {
		return "", fmt.Errorf("kunci nomor spesimen: %w", err)
	}
	tahun := s.Dibuat.In(loket.WIB).Year()
	urut, err := q.NomorSpesimenBerikut(ctx, int32(tahun)) // #nosec G115 -- tahun kalender
	if err != nil {
		return "", fmt.Errorf("nomor spesimen: %w", err)
	}
	s.Kode = kodeSpesimen(tahun, int(urut))
	isi, err := json.Marshal(s)
	if err != nil {
		return "", fmt.Errorf("kodekan spesimen: %w", err)
	}
	if err := q.SimpanSpesimen(ctx, kueri.SimpanSpesimenParams{Kode: s.Kode, Tahun: int32(tahun), Urut: urut, UnitAsal: s.UnitAsal, EncounterID: s.VID, // #nosec G115 -- tahun kalender
		DibuatAt: s.Dibuat, Status: s.Status, Isi: isi, DiubahAt: s.Dibuat}); err != nil {
		return "", fmt.Errorf("simpan spesimen: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return "", fmt.Errorf("simpan spesimen: %w", err)
	}
	return s.Kode, nil
}

// Ubah menyimpan perubahan dengan penguncian optimis pada status lama.
func (pg *Postgres) Ubah(ctx context.Context, s Spesimen, statusLama string) error {
	isi, err := json.Marshal(s)
	if err != nil {
		return fmt.Errorf("kodekan spesimen: %w", err)
	}
	n, err := kueri.New(pg.Pool).UbahSpesimen(ctx, kueri.UbahSpesimenParams{Status: s.Status, Isi: isi, DiubahAt: s.Riwayat[len(s.Riwayat)-1].Waktu, Kode: s.Kode, StatusLama: statusLama})
	if err != nil {
		return fmt.Errorf("ubah spesimen %s: %w", s.Kode, err)
	}
	if n == 0 {
		return ErrBerubah
	}
	return nil
}

// Muat memuat spesimen sejak waktu tertentu.
func (pg *Postgres) Muat(ctx context.Context, sejak time.Time) ([]Spesimen, error) {
	rows, err := kueri.New(pg.Pool).SpesimenSejak(ctx, sejak)
	if err != nil {
		return nil, fmt.Errorf("muat spesimen: %w", err)
	}
	out := make([]Spesimen, 0, len(rows))
	for _, r := range rows {
		var x Spesimen
		if err := json.Unmarshal(r.Isi, &x); err != nil {
			return nil, fmt.Errorf("baca spesimen %s: %w", r.Kode, err)
		}
		out = append(out, x)
	}
	return out, nil
}

// AmbilByKode membaca satu spesimen langsung dari PostgreSQL menurut kodenya (tanpa batas 90 hari).
func (pg *Postgres) AmbilByKode(ctx context.Context, kode string) (Spesimen, bool, error) {
	r, err := kueri.New(pg.Pool).SpesimenByKode(ctx, kode)
	if errors.Is(err, pgx.ErrNoRows) {
		return Spesimen{}, false, nil
	}
	if err != nil {
		return Spesimen{}, false, fmt.Errorf("ambil spesimen: %w", err)
	}
	var x Spesimen
	if err := json.Unmarshal(r.Isi, &x); err != nil {
		return Spesimen{}, false, fmt.Errorf("baca spesimen %s: %w", r.Kode, err)
	}
	return x, true, nil
}

// MuatPeriode membaca spesimen dengan dibuat_at di rentang [dari, sampai) langsung dari PostgreSQL.
func (pg *Postgres) MuatPeriode(ctx context.Context, dari, sampai time.Time) ([]Spesimen, error) {
	rows, err := kueri.New(pg.Pool).SpesimenPeriode(ctx, kueri.SpesimenPeriodeParams{Dari: dari, Sampai: sampai})
	if err != nil {
		return nil, fmt.Errorf("muat spesimen periode: %w", err)
	}
	out := make([]Spesimen, 0, len(rows))
	for _, r := range rows {
		var x Spesimen
		if err := json.Unmarshal(r.Isi, &x); err != nil {
			return nil, fmt.Errorf("baca spesimen %s: %w", r.Kode, err)
		}
		out = append(out, x)
	}
	return out, nil
}
