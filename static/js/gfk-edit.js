/* Edit cepat stok obat dengan klik 2x pada sel/baris bertanda [data-edit-cepat] (bebas skrip inline CSP). */
(function () {
  document.addEventListener('dblclick', function (e) {
    var baris = e.target.closest ? e.target.closest('[data-edit-cepat]') : null;
    if (!baris) return;
    if (e.target.closest('input, select, textarea, button, a, summary')) return;
    var details = baris.querySelector('details.stok-aksi');
    if (!details) return;
    details.open = true;
    var input = details.querySelector('[data-edit-fokus]') || details.querySelector('input[name="nama"]');
    if (input) {
      input.focus();
      if (input.select) input.select();
    }
  });
  document.addEventListener('keydown', function (e) {
    if (e.key !== 'Escape') return;
    var details = e.target.closest ? e.target.closest('details.stok-aksi[open]') : null;
    if (details) details.open = false;
  });
  function sinkronBukaRekap() {
    var obat = document.querySelector('details[data-rekap-bagian="obat"]');
    var unit = document.querySelector('details[data-rekap-bagian="unit"]');
    var bukaObat = !!(obat && obat.open);
    var bukaUnit = !!(unit && unit.open);
    var nilai = '';
    if (bukaObat && bukaUnit) nilai = 'semua';
    else if (bukaObat) nilai = 'obat';
    else if (bukaUnit) nilai = 'unit';

    var inputs = document.querySelectorAll('input[data-rekap-buka]');
    for (var i = 0; i < inputs.length; i++) {
      inputs[i].value = nilai;
    }
    var tautan = document.querySelectorAll('a[data-rekap-tautan]');
    for (var j = 0; j < tautan.length; j++) {
      var raw = tautan[j].getAttribute('href');
      if (!raw) continue;
      try {
        var u = new URL(raw, window.location.origin);
        if (nilai) u.searchParams.set('buka', nilai);
        else u.searchParams.delete('buka');
        tautan[j].setAttribute('href', u.pathname + u.search);
      } catch (err) {
        // Biarkan href awal bila browser gagal mengurai URL.
      }
    }
    var tombol = document.querySelector('[data-toggle-rekap]');
    if (tombol) {
      var semuaBuka = bukaObat && bukaUnit;
      tombol.setAttribute('data-toggle-rekap', semuaBuka ? 'tutup' : 'buka');
      tombol.textContent = semuaBuka ? 'Sembunyikan semua rincian' : 'Tampilkan semua rincian';
      var rawTombol = tombol.getAttribute('href');
      if (rawTombol) {
        try {
          var ut = new URL(rawTombol, window.location.origin);
          if (semuaBuka) ut.searchParams.delete('buka');
          else ut.searchParams.set('buka', 'semua');
          tombol.setAttribute('href', ut.pathname + ut.search);
        } catch (err) {
          // Biarkan href awal bila browser gagal mengurai URL.
        }
      }
    }
  }
  document.addEventListener('click', function (e) {
    var tombol = e.target.closest ? e.target.closest('[data-toggle-rekap]') : null;
    if (!tombol) return;
    var panel = document.querySelectorAll('details[data-lipat-rekap]');
    if (!panel.length) return;
    e.preventDefault();
    var mode = tombol.getAttribute('data-toggle-rekap');
    var buka = mode === 'buka';
    for (var i = 0; i < panel.length; i++) {
      panel[i].open = buka;
    }
    sinkronBukaRekap();
  });
  var lipat = document.querySelectorAll('details[data-lipat-rekap]');
  for (var k = 0; k < lipat.length; k++) {
    lipat[k].addEventListener('toggle', sinkronBukaRekap);
  }
})();
