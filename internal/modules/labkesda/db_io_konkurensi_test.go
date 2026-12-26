package labkesda

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gazali-arch/rme-kapuas-app/internal/platform/audit"
)

// penyimpanTertahan mensimulasikan DB I/O lambat dengan channel started/release.
type penyimpanTertahan struct {
	mu        sync.Mutex
	urut      int
	data      map[string]Spesimen
	errUbah   error
	errBaru   error
	errAmbil  error
	ubahIn    chan struct{}
	ubahOut   chan struct{}
	baruIn    chan struct{}
	baruOut   chan struct{}
	ambilIn   chan struct{}
	ambilOut  chan struct{}
	ubahOnce  sync.Once
	baruOnce  sync.Once
	ambilOnce sync.Once
	jmlUbah   atomic.Int64
	jmlBaru   atomic.Int64
}

func baruPenyimpanTertahan() *penyimpanTertahan {
	return &penyimpanTertahan{urut: 100, data: map[string]Spesimen{}}
}

func (p *penyimpanTertahan) Baru(_ context.Context, s Spesimen) (string, error) {
	p.jmlBaru.Add(1)
	if p.baruIn != nil {
		p.baruOnce.Do(func() { close(p.baruIn) })
	}
	if p.baruOut != nil {
		<-p.baruOut
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.errBaru != nil {
		return "", p.errBaru
	}
	p.urut++
	s.Kode = fmt.Sprintf("LAB-2026-%04d", p.urut)
	p.data[s.Kode] = s.salin()
	return s.Kode, nil
}

func (p *penyimpanTertahan) Ubah(_ context.Context, s Spesimen, statusLama string) error {
	p.jmlUbah.Add(1)
	if p.ubahIn != nil {
		p.ubahOnce.Do(func() { close(p.ubahIn) })
	}
	if p.ubahOut != nil {
		<-p.ubahOut
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.errUbah != nil {
		return p.errUbah
	}
	cur, ok := p.data[s.Kode]
	if !ok || cur.Status != statusLama {
		return ErrBerubah
	}
	p.data[s.Kode] = s.salin()
	return nil
}

func (p *penyimpanTertahan) Muat(_ context.Context, _ time.Time) ([]Spesimen, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make([]Spesimen, 0, len(p.data))
	for _, s := range p.data {
		out = append(out, s.salin())
	}
	return out, nil
}

func TestUbahLepasKunciSaatDBIODanAntiDoubleBayar(t *testing.T) {
	ctx := context.Background()
	b := siapkan(t)
	pg := baruPenyimpanTertahan()
	if err := b.s.PakaiPenyimpan(ctx, pg); err != nil {
		t.Fatal(err)
	}
	oleh := audit.Pelaku{UserID: "u-lab", Peran: PeranLab, FacilityID: UnitLabkesda}
	pas, _ := b.lk.PasienByID("P-0001")
	spM, err := b.s.Mandiri(ctx, pas, "", []string{"LK-01"}, "Loket", oleh)
	if err != nil {
		t.Fatal(err)
	}

	pg.ubahIn = make(chan struct{})
	pg.ubahOut = make(chan struct{})
	errCh := make(chan error, 1)
	go func() {
		_, e := b.s.Bayar(ctx, spM.Kode, "Kasir A", oleh)
		errCh <- e
	}()

	<-pg.ubahIn
	// Pembacaan harus langsung selesai tanpa menunggu DB I/O Ubah.
	selesai := make(chan struct{})
	go func() {
		_ = b.s.Daftar("")
		_, _ = b.s.Ambil(spM.Kode)
		close(selesai)
	}()
	select {
	case <-selesai:
	case <-time.After(2 * time.Second):
		t.Fatal("Daftar/Ambil terblokir saat Ubah sedang dalam DB I/O")
	}

	// Bayar serentak pada kode sama wajib ditolak ErrBerubah (anti double-bayar).
	if _, err2 := b.s.Bayar(ctx, spM.Kode, "Kasir B", oleh); !errors.Is(err2, ErrBerubah) {
		t.Fatalf("Bayar serentak saat DB I/O = %v, want ErrBerubah", err2)
	}

	// Lepas dengan galat DB: memori tidak boleh berubah dan retry setelah pulih berhasil.
	pg.mu.Lock()
	pg.errUbah = errors.New("koneksi db putus")
	pg.mu.Unlock()
	close(pg.ubahOut)

	if err1 := <-errCh; err1 == nil {
		t.Fatal("Bayar pertama seharusnya gagal saat DB error")
	}
	spCek, ok := b.s.Ambil(spM.Kode)
	if !ok || spCek.Bayar != nil {
		t.Fatal("memori berubah padahal Ubah DB gagal")
	}

	pg.mu.Lock()
	pg.errUbah = nil
	pg.mu.Unlock()
	pg.ubahOut = nil
	spOK, errRetry := b.s.Bayar(ctx, spM.Kode, "Kasir A", oleh)
	if errRetry != nil || spOK.Bayar == nil {
		t.Fatalf("retry Bayar setelah DB pulih gagal: %v", errRetry)
	}
}

func TestRujukDanMandiriLepasKunciSaatDBIO(t *testing.T) {
	ctx := context.Background()
	b := siapkan(t)
	spAwal, ok := b.s.Ambil(b.kode)
	if !ok {
		t.Fatal("spesimen awal tidak ditemukan")
	}
	vid := spAwal.VID
	oleh := audit.Pelaku{UserID: "u-lab", Peran: PeranLab, FacilityID: "pkm-mantangai"}
	if _, err := b.s.Tolak(ctx, b.kode, "sampel awal kurang", "Analis Awal", oleh); err != nil {
		t.Fatal(err)
	}

	pg := baruPenyimpanTertahan()
	if err := b.s.PakaiPenyimpan(ctx, pg); err != nil {
		t.Fatal(err)
	}
	pg.baruIn = make(chan struct{})
	pg.baruOut = make(chan struct{})

	errCh := make(chan error, 1)
	go func() {
		_, err := b.s.Rujuk(ctx, "pkm-mantangai", vid, []string{"GDS"}, "Analis A", oleh)
		errCh <- err
	}()

	<-pg.baruIn
	// Pembacaan harus langsung selesai tanpa menunggu DB I/O Baru.
	selesai := make(chan struct{})
	go func() {
		_ = b.s.Daftar("")
		close(selesai)
	}()
	select {
	case <-selesai:
	case <-time.After(2 * time.Second):
		t.Fatal("Daftar terblokir saat Rujuk sedang dalam DB I/O")
	}

	// Rujuk serentak untuk (vid, GDS) yang sama wajib ditolak ErrSudahDirujuk.
	if _, errDup := b.s.Rujuk(ctx, "pkm-mantangai", vid, []string{"GDS"}, "Analis B", oleh); !errors.Is(errDup, ErrSudahDirujuk) {
		t.Fatalf("Rujuk duplikat saat DB I/O = %v, want ErrSudahDirujuk", errDup)
	}

	// Simulasikan gagal DB saat Baru: s.rujukAktif wajib dibersihkan sehingga retry berikutnya berhasil.
	pg.mu.Lock()
	pg.errBaru = errors.New("koneksi db baru putus")
	pg.mu.Unlock()
	close(pg.baruOut)
	if err := <-errCh; err == nil {
		t.Fatal("Rujuk pertama seharusnya gagal saat DB Baru error")
	}

	pg.mu.Lock()
	pg.errBaru = nil
	pg.mu.Unlock()
	pg.baruOut = nil
	if _, errRetry := b.s.Rujuk(ctx, "pkm-mantangai", vid, []string{"GDS"}, "Analis A", oleh); errRetry != nil {
		t.Fatalf("retry Rujuk setelah DB pulih gagal: %v", errRetry)
	}

	// Pastikan Mandiri juga tidak memblokir pembacaan saat Baru tertahan.
	pg.baruIn = make(chan struct{})
	pg.baruOut = make(chan struct{})
	pg.baruOnce = sync.Once{}
	pas, _ := b.lk.PasienByID("P-0001")
	mErr := make(chan error, 1)
	go func() {
		_, err := b.s.Mandiri(ctx, pas, "", []string{"LK-01"}, "Loket", audit.Pelaku{UserID: "u-lk", Peran: PeranLab, FacilityID: UnitLabkesda})
		mErr <- err
	}()
	<-pg.baruIn
	bacaOK := make(chan struct{})
	go func() {
		_ = b.s.Daftar("")
		close(bacaOK)
	}()
	select {
	case <-bacaOK:
	case <-time.After(2 * time.Second):
		t.Fatal("Daftar terblokir saat Mandiri sedang dalam DB I/O")
	}
	close(pg.baruOut)
	if err := <-mErr; err != nil {
		t.Fatalf("Mandiri gagal: %v", err)
	}
}

func (p *penyimpanTertahan) AmbilByKode(_ context.Context, kode string) (Spesimen, bool, error) {
	if p.ambilIn != nil {
		p.ambilOnce.Do(func() { close(p.ambilIn) })
	}
	if p.ambilOut != nil {
		<-p.ambilOut
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.errAmbil != nil {
		return Spesimen{}, false, p.errAmbil
	}
	x, ok := p.data[kode]
	if !ok {
		return Spesimen{}, false, nil
	}
	return x.salin(), true, nil
}

func TestUbahNormalisasiKodeDanFallbackDB(t *testing.T) {
	ctx := context.Background()
	b := siapkan(t)
	oleh := audit.Pelaku{UserID: "u-lab", Peran: PeranLab, FacilityID: UnitLabkesda}
	pas, _ := b.lk.PasienByID("P-0001")

	// 1. Normalisasi huruf kecil + spasi pada Bayar, TerimaKondisi, IsiHasil, dan Tolak; audit mencatat kode kanonik.
	spM, err := b.s.Mandiri(ctx, pas, "", []string{"LK-01"}, "Loket", oleh)
	if err != nil {
		t.Fatal(err)
	}
	kotor := "  " + strings.ToLower(spM.Kode) + "  "
	if got, err := b.s.Bayar(ctx, kotor, "Kasir", oleh); err != nil || got.Kode != spM.Kode || got.Bayar == nil {
		t.Fatalf("Bayar(%q) = %+v, err=%v", kotor, got.Bayar, err)
	}
	if got, err := b.s.TerimaKondisi(ctx, kotor, "Baik", "Analis", oleh); err != nil || got.Status != StatusDiterima {
		t.Fatalf("TerimaKondisi(%q) = %q, err=%v", kotor, got.Status, err)
	}
	if got, err := b.s.IsiHasil(ctx, kotor, map[string]string{"LK-01": "90 mg/dL"}, "", "Analis", oleh); err != nil || got.Status != StatusDiperiksa {
		t.Fatalf("IsiHasil(%q) = %q, err=%v", kotor, got.Status, err)
	}
	spT, err := b.s.Mandiri(ctx, pas, "", []string{"LK-01"}, "Loket", oleh)
	if err != nil {
		t.Fatal(err)
	}
	kotorT := " " + strings.ToLower(spT.Kode) + " "
	if got, err := b.s.Tolak(ctx, kotorT, "volume kurang", "Analis", oleh); err != nil || got.Status != StatusDitolak {
		t.Fatalf("Tolak(%q) = %q, err=%v", kotorT, got.Status, err)
	}
	for _, a := range b.lk.Jejak(UnitLabkesda, 50) {
		if strings.Contains(a.Target, strings.ToLower(spM.Kode)) || strings.Contains(a.Target, strings.ToLower(spT.Kode)) || strings.HasPrefix(a.Target, " ") {
			t.Errorf("audit memuat kode non-kanonik: %q %q", a.Aksi, a.Target)
		}
	}

	// 2. Fallback DB untuk spesimen >90 hari (tidak ada di cache s.data).
	pg := baruPenyimpanTertahan()
	if err := b.s.PakaiPenyimpan(ctx, pg); err != nil {
		t.Fatal(err)
	}
	lama := b.s.now().Add(-120 * 24 * time.Hour)
	spLamaAktif := Spesimen{
		Kode: "LAB-2025-0001", VID: "V-900", UnitAsal: "pkm-mantangai", NamaSamar: "A*** B***",
		JK: "L", Umur: "40 th", Tes: []string{"GDS"}, Status: StatusDikirim, Dibuat: lama,
		Riwayat: []Langkah{{Status: StatusDikirim, Waktu: lama, Oleh: "Analis"}},
	}
	spLamaSelesai := Spesimen{
		Kode: "LAB-2025-0002", VID: "V-901", UnitAsal: "pkm-mantangai", NamaSamar: "C*** D***",
		JK: "P", Umur: "35 th", Tes: []string{"GDS"}, Status: StatusSelesai, Dibuat: lama,
		Hasil:   map[string]string{"GDS": "95"},
		Riwayat: []Langkah{{Status: StatusSelesai, Waktu: lama, Oleh: "PJ"}},
	}
	pg.data[spLamaAktif.Kode] = spLamaAktif.salin()
	pg.data[spLamaSelesai.Kode] = spLamaSelesai.salin()

	// Pastikan s.mu tidak dipegang saat AmbilByKode berjalan.
	pg.ambilIn = make(chan struct{})
	pg.ambilOut = make(chan struct{})
	terimaErr := make(chan error, 1)
	go func() {
		_, e := b.s.TerimaKondisi(ctx, " lab-2025-0001 ", "Baik", "Analis DB", oleh)
		terimaErr <- e
	}()
	<-pg.ambilIn
	bacaSelesai := make(chan struct{})
	go func() {
		_ = b.s.Daftar("")
		close(bacaSelesai)
	}()
	select {
	case <-bacaSelesai:
	case <-time.After(2 * time.Second):
		t.Fatal("Daftar terblokir saat AmbilByKode berjalan di Store.ubah")
	}
	close(pg.ambilOut)
	if err := <-terimaErr; err != nil {
		t.Fatalf("TerimaKondisi fallback DB gagal: %v", err)
	}
	if pg.data[spLamaAktif.Kode].Status != StatusDiterima {
		t.Fatalf("status di DB = %q, want DITERIMA", pg.data[spLamaAktif.Kode].Status)
	}

	// Spesimen SELESAI hanya di DB: Tolak & IsiHasil wajib ErrStatus dan tidak mencemari cache memori s.data.
	pg.ambilIn = nil
	pg.ambilOut = nil
	if _, err := b.s.Tolak(ctx, spLamaSelesai.Kode, "alasan uji panjang", "Analis", oleh); !errors.Is(err, ErrStatus) {
		t.Fatalf("Tolak spesimen SELESAI di DB = %v, want ErrStatus", err)
	}
	if _, err := b.s.IsiHasil(ctx, spLamaSelesai.Kode, map[string]string{"GDS": "100"}, "", "Analis", oleh); !errors.Is(err, ErrStatus) {
		t.Fatalf("IsiHasil spesimen SELESAI di DB = %v, want ErrStatus", err)
	}
	b.s.mu.Lock()
	_, adaCache := b.s.data[spLamaSelesai.Kode]
	b.s.mu.Unlock()
	if adaCache {
		t.Fatal("spesimen >90 hari yang gagal diubah mencemari cache memori s.data")
	}

	// Galat DB dari AmbilByKode harus dikembalikan (bukan ErrTidakAda) dan tidak menahan s.proses.
	errDB := errors.New("db baca putus")
	pg.mu.Lock()
	pg.errAmbil = errDB
	pg.mu.Unlock()
	if _, err := b.s.Tolak(ctx, "LAB-2025-9999", "alasan uji", "Analis", oleh); err == nil || errors.Is(err, ErrTidakAda) || !errors.Is(err, errDB) {
		t.Fatalf("galat AmbilByKode = %v, want wrap %v", err, errDB)
	}
	b.s.mu.Lock()
	tertahan := b.s.proses["LAB-2025-9999"]
	b.s.mu.Unlock()
	if tertahan {
		t.Fatal("s.proses masih tertahan setelah AmbilByKode gagal")
	}
}
