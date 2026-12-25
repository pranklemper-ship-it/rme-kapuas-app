-- name: KunciNomorSpesimen :exec
-- Menyerialkan pembuatan kode spesimen agar nomor urut tidak ganda; kunci dilepas saat transaksi selesai.
SELECT pg_advisory_xact_lock(740202);

-- name: NomorSpesimenBerikut :one
SELECT (coalesce(max(urut), 0) + 1)::int AS urut FROM spesimen WHERE tahun = @tahun;

-- name: SimpanSpesimen :exec
INSERT INTO spesimen (kode, tahun, urut, unit_asal, encounter_id, dibuat_at, status, isi, diubah_at)
VALUES (@kode, @tahun, @urut, @unit_asal, @encounter_id, @dibuat_at, @status, @isi, @diubah_at);

-- name: UbahSpesimen :execrows
-- Penguncian optimis: hanya berhasil bila status di database masih sama dengan yang dilihat petugas.
UPDATE spesimen SET status = @status, isi = @isi, diubah_at = @diubah_at WHERE kode = @kode AND status = @status_lama;

-- name: SpesimenSejak :many
SELECT kode, isi FROM spesimen WHERE dibuat_at >= @sejak ORDER BY dibuat_at, kode;

-- name: SpesimenByKode :one
SELECT kode, isi FROM spesimen WHERE kode = @kode;