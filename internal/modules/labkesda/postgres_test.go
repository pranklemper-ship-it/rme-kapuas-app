package labkesda_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sync"
	"testing"
	"time"

	rmekapuas "github.com/gazali-arch/rme-kapuas-app"
	"github.com/gazali-arch/rme-kapuas-app/internal/modules/labkesda"
	"github.com/gazali-arch/rme-kapuas-app/internal/modules/loket"
	"github.com/gazali-arch/rme-kapuas-app/internal/platform/db"
)

// TestPostgresSpesimen: kode urut per tahun tanpa ganda walau dibuat bersamaan, perubahan memakai penguncian optimis
// pada status, dan spesimen SELESAI atau DITOLAK tidak dapat diubah atau dihapus di database.
func TestPostgresSpesimen(t *testing.T) {
	url := os.Getenv("DATABASE_URL_UJI")
	if url == "" {
		t.Skip("DATABASE_URL_UJI kosong; uji PostgreSQL dilewati")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	pool, err := db.Buka(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	if err := db.Migrasi(ctx, pool, rmekapuas.Assets); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.MigrasiTurun(context.Background(), pool, rmekapuas.Assets); err != nil {
			t.Errorf("migrasi turun: %v", err)
		}
	})
	pg := &labkesda.Postgres{Pool: pool}
	now := time.Now().Truncate(time.Microsecond)
	baru := func(vid string) labkesda.Spesimen {
		return labkesda.Spesimen{VID: vid, UnitAsal: "pkm-mantangai", NamaSamar: "B*** S***", JK: "L", Umur: "30 th", Tes: []string{"GDS"},
			Status: labkesda.StatusDikirim, Dibuat: now, Riwayat: []labkesda.Langkah{{Status: labkesda.StatusDikirim, Waktu: now, Oleh: "Analis"}}}
	}
	tahun := now.In(loket.WIB).Year()

	// Bersamaan: 8 spesimen, kode unik dan berurutan 0001..0008.
	var wg sync.WaitGroup
	var mu sync.Mutex
	kode := map[string]bool{}
	for i := range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			k, err := pg.Baru(context.Background(), baru(fmt.Sprintf("V-%d", i)))
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				t.Errorf("Baru: %v", err)
				return
			}
			if kode[k] {
				t.Errorf("kode ganda %s", k)
			}
			kode[k] = true
		}()
	}
	wg.Wait()
	for i := 1; i <= 8; i++ {
		if k := fmt.Sprintf("LAB-%d-%04d", tahun, i); !kode[k] {
			t.Errorf("kode %s tidak ada", k)
		}
	}

	daftar, err := pg.Muat(ctx, now.Add(-time.Hour))
	if err != nil || len(daftar) != 8 {
		t.Fatalf("Muat = %d %v", len(daftar), err)
	}
	x := daftar[0]
	diterima := x
	diterima.Status = labkesda.StatusDiterima
	diterima.Riwayat = append(append([]labkesda.Langkah(nil), x.Riwayat...), labkesda.Langkah{Status: labkesda.StatusDiterima, Waktu: now.Add(time.Minute), Oleh: "Analis"})
	if err := pg.Ubah(ctx, diterima, labkesda.StatusDikirim); err != nil {
		t.Fatalf("Ubah: %v", err)
	}
	// Penguncian optimis: status lama sudah tidak DIKIRIM.
	if err := pg.Ubah(ctx, diterima, labkesda.StatusDikirim); !errors.Is(err, labkesda.ErrBerubah) {
		t.Errorf("ubah dengan status lama basi = %v, want ErrBerubah", err)
	}
	selesai := diterima
	selesai.Status = labkesda.StatusSelesai
	selesai.Riwayat = append(append([]labkesda.Langkah(nil), diterima.Riwayat...), labkesda.Langkah{Status: labkesda.StatusSelesai, Waktu: now.Add(2 * time.Minute), Oleh: "PJ"})
	if err := pg.Ubah(ctx, selesai, labkesda.StatusDiterima); err != nil {
		t.Fatalf("selesai: %v", err)
	}
	// Terkunci di database setelah SELESAI.
	if err := pg.Ubah(ctx, selesai, labkesda.StatusSelesai); err == nil {
		t.Error("spesimen SELESAI tidak boleh diubah")
	}
	if _, err := pool.Exec(ctx, "UPDATE spesimen SET status = 'DIKIRIM' WHERE kode = $1", x.Kode); err == nil {
		t.Error("UPDATE langsung pada spesimen SELESAI harus ditolak trigger")
	}
	if _, err := pool.Exec(ctx, "DELETE FROM spesimen"); err == nil {
		t.Error("spesimen tidak boleh dihapus")
	}
	got, ok, err := pg.AmbilByKode(ctx, x.Kode)
	if err != nil || !ok || got.Kode != x.Kode || got.Status != labkesda.StatusSelesai {
		t.Errorf("AmbilByKode(%s) = %+v ok=%v err=%v", x.Kode, got, ok, err)
	}
	if _, ok, err := pg.AmbilByKode(ctx, "LAB-1999-0001"); err != nil || ok {
		t.Errorf("AmbilByKode(tidak ada) = ok=%v err=%v, want false nil", ok, err)
	}
}
