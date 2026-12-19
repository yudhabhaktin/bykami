# Panduan pemasangan Booth by KAMI di Windows

## 1. Pilih cara pemasangan

Siapkan PC dan minta manajer membuat kode pendaftaran terlebih dahulu. Setelah itu pilih **satu** cara.

| Cara | Yang Anda lakukan di PC booth | Kapan digunakan |
|---|---|---|
| **A. Setup.exe (disarankan)** | 1. Klik dua kali dan izinkan. 2. Masukkan kode. 3. Pilih zona waktu dan tekan Enter. | Pemasangan biasa dengan mode kios otomatis. |
| **B. PowerShell manual** | Buka PowerShell sebagai administrator dan tempel perintah dari konsol. | Jika perlu memasang versi pilot tertentu, melihat pratinjau, atau menunda restart. |

**Simpan pekerjaan sebelum mulai.** Kedua cara akan memulai ulang PC secara otomatis kecuali Anda memilih opsi penundaan pada cara B. Gambar dalam panduan ini memakai data contoh. Nomor versi dan tampilan di lokasi bisa berbeda.

## 2. Periksa PC sebelum berangkat ke lokasi

- [ ] Siapkan akun administrator Windows, papan ketik cadangan, dan waktu pemasangan saat booth kosong. Selesaikan sesi, cadangkan data lama, lalu keluar dari akun kios.
- [ ] Gunakan **Windows 11 Pro x64** dengan build **22621 atau lebih baru**. Tekan **Windows + R**, ketik `winver`, lalu tekan Enter untuk melihat build.
- [ ] Pastikan TPM 2.0, Secure Boot, dan Microsoft Defender aktif. Sesuai persyaratan PC pilot, pastikan BitLocker dan Remote Desktop nonaktif.
- [ ] Untuk PC pilot yang disetujui, periksa **Windows Security → App & browser control → Smart App Control settings**. Status harus **Off** karena aplikasi pilot belum ditandatangani dengan Authenticode. Hubungi pengelola PC jika pengaturannya berbeda.
- [ ] Atur layar tegak (portrait) **1080 × 1920**. Uji internet kabel dan pastikan koneksi beralih ke 4G saat kabel dilepas. Sambungkan kembali kabel.
- [ ] Sisakan minimal **5 GiB** di setiap drive aplikasi dan data, ditambah ruang untuk foto.
- [ ] Pasang driver **DNP DS-RX1HS**. Buat dua antrean pada printer yang sama dengan nama persis `DS-RX1` dan `DS-RX1 cut`. Periksa pengaturan cetak masing-masing.
- [ ] Sambungkan Canon EOS 200D lewat USB. Pasang dan jalankan **digiCamControl** dengan kendali web lokal aktif. Arahkan folder simpan ke folder masuk (*hot folder*) booth, biasanya `C:\ProgramData\Bykami\booth\hot`. Jika folder belum ada, pilih setelah pemasangan. Pastikan foto uji masuk ke sana.

## 3. Masuk ke konsol dengan akun yang sesuai

Buka [admin.bykami.id](https://admin.bykami.id/) di peramban.

1. **Akun Google atau admin Absensi** yang diberi akses konsol memilih **Masuk dengan Google** (logo G empat warna). Akun khusus Google tidak memiliki kata sandi konsol.
2. **Operator dengan kata sandi** menggunakan formulir **atau dengan nama pengguna**. Isi nama pengguna dan kata sandi konsol, lalu klik **Masuk**.

![Dua pilihan masuk dengan penunjuk tombol Google dan formulir operator](images/installation/01-login.png)

Tampilan asli halaman masuk (tangkapan layar dari admin.bykami.id):

![Tangkapan layar asli halaman masuk](images/installation/01-login-asli.png)

**Manajer** dapat membuat kode dan perintah instalasi. **Staf** dapat melihat unduhan jika memiliki akses ke menu Instalasi, tetapi harus meminta manajer untuk membuat kode dan memulai pemasangan.

Saat mengubah katalog atau harga, membuat kode pendaftaran atau instalasi, mencabut akses, atau menautkan WhatsApp, ikuti konfirmasi sesuai akun. Pilih **Konfirmasi dengan Google** dan selesaikan proses Google, atau isi **Kata sandi Anda** lalu klik tombol tindakan. Di halaman berikutnya, periksa kembali pilihan dan klik **Konfirmasi** dalam **60 detik**. Jika waktu habis, ulangi dari halaman awal tindakan.

Di layar pelanggan booth tidak ada login konsol. Saat pendaftaran, PC menukar kode dengan token yang menjadi identitas booth. Manajer mengelola PIN staf dan teknisi melalui konfigurasi di konsol. PIN teknisi lokal pertama dibuat langsung di layar booth jika diminta.

## 4. Buat kode untuk booth yang benar

1. Sebagai manajer, buka menu **Instalasi** untuk masuk ke halaman [Instalasi booth](https://admin.bykami.id/booth-install).
2. Baca nama rilis. Jika belum ada rilis stabil, halaman menawarkan **Rilis pilot** beserta versinya, misalnya **Rilis pilot 1.0.36**. Gunakan satu booth dulu untuk pilot.
3. Pilih booth yang sesuai dengan lokasi, misalnya **Booth Jajag 1**. Untuk akun Google, klik **Konfirmasi dengan Google**. Untuk akun kata sandi, isi **Kata sandi Anda** lalu klik **Buat kode & perintah instalasi**. Konfirmasikan pilihan dalam 60 detik.
4. Biarkan halaman hasil terbuka. Kode **8 karakter** hanya tampil sekali, berlaku **60 menit** dan hanya bisa dipakai **satu kali**. Membuat kode baru membatalkan kode sebelumnya untuk booth itu. Halaman ini juga memuat tautan unduh Setup.exe dan perintah PowerShell yang sudah berisi kode.

![Halaman Instalasi booth dengan rilis pilot, tautan unduh, pilihan booth, dan contoh kotak perintah setelah konfirmasi](images/installation/02-install-page.png)

## 5. Cara A — gunakan Setup.exe

Unduh `bykami-booth-<v>-setup.exe` dari halaman Instalasi booth ke PC booth. Contoh nama berkasnya `bykami-booth-1.0.36-setup.exe`. Anda tidak perlu mengunduh ZIP atau membukanya sendiri.

1. **Klik dua kali** berkas Setup. Saat Windows meminta izin perubahan (UAC), pilih **Ya**. Masukkan kredensial administrator Windows bila diminta.
2. Di jendela **Pemasangan Booth by KAMI**, ketik kode pendaftaran lalu tekan **Enter**. Gunakan huruf A–Z dan angka 2–7. Karakter yang diketik akan muncul sebagai tanda bintang.
3. **Pilih zona waktu lokasi.** Tekan **Enter** untuk WIB (termasuk Banyuwangi), atau ketik **2** untuk WITA atau **3** untuk WIT lalu tekan **Enter**. Saat muncul **Tekan Enter untuk mulai memasang...**, tekan **Enter** sekali lagi.

![Jendela Setup dengan kode fiktif, pilihan WIB, unduhan, dan pemeriksaan tanda tangan](images/installation/03-setup-exe.png)

Setup mencari rilis stabil saat dijalankan. Jika belum ada, Setup memakai rilis booth terbaru di GitHub yang sudah diterbitkan dan bukan prarilis. **Versi ini bisa berbeda dari pilot yang dipilih manajer.** Jika harus sama persis dengan pilot di konsol, gunakan cara B sejak awal.

Tunggu tanpa mematikan PC. Setup mengunduh empat berkas. Skrip pemasangan memeriksa PC, tanda tangan manifes, dan isi ZIP aplikasi, lalu memasang aplikasi di `C:\Program Files\Bykami\Booth`, menyiapkan layanan Windows `BykamiBooth`, mendaftarkan booth, serta mengatur mode kios agar masuk otomatis. PC akan restart sendiri. Lanjutkan ke langkah 7.

## 6. Cara B — gunakan Windows PowerShell secara manual

1. Buka **Start**, cari **Windows PowerShell**, klik kanan lalu pilih **Run as administrator**. Gunakan Windows PowerShell **5.1 64-bit**. Hindari pilihan bertanda **(x86)**. Pilih **Ya** saat diminta.
2. Salin seluruh blok perintah dari **Cara manual (PowerShell)** di halaman hasil. Jika perlu mengubah opsi, lakukan sebelum menjalankan blok. Tambahkan opsi di ujung baris yang memanggil `install-booth.ps1`, sebelum kurung kurawal penutup.
3. Tempel blok lengkap di jendela **Administrator: Windows PowerShell** dan tekan **Enter**. Tunggu hingga selesai. Hapus isi papan klip setelah digunakan.

| Kebutuhan | Opsi pada baris pemasangan |
|---|---|
| Mode kios otomatis seperti cara A | Tambahkan `-KioskUser Auto`. Tanpa opsi ini, skrip membiarkan pengaturan kios yang ada. |
| Zona waktu selain WIB | Ganti `'SE Asia Standard Time'` dengan `'Singapore Standard Time'` untuk WITA atau `'Tokyo Standard Time'` untuk WIT. |
| Pratinjau | Tambahkan `-DryRun`. Blok tetap mengunduh dan mengekstrak berkas sementara. Skrip hanya menampilkan rencana, tanpa memeriksa PC, memasang, atau memakai kode. Jalankan kembali tanpa opsi ini untuk memasang. |
| Tunda restart | Tambahkan `-NoReboot`. Setelah pemasangan berhasil, lakukan restart sendiri sebelum menguji booth. |

![Contoh PowerShell administrator dengan perintah yang dipersingkat dan keluaran pemasangan](images/installation/04-powershell-admin.png)

## 7. Periksa hasil sebelum menerima pelanggan

1. Setelah restart, pastikan kios masuk otomatis dan aplikasi terbuka jika mode kios diaktifkan. Buka [Booth](https://admin.bykami.id/booths) di konsol dan klik nama booth. Pastikan status **Online**, versi aplikasi sesuai, dan versi konfigurasi yang diterapkan sudah mencapai target.
2. Di layar booth, tahan sudut tersembunyi **3 detik** atau tekan **Ctrl+Shift+F12**. Jika muncul **Buat PIN teknisi**, masukkan 6–12 angka secara pribadi, lalu ulangi. Jangan tinggalkan booth yang belum memiliki PIN.
3. Periksa kamera dengan driver `digicamcontrol`, ambil satu foto dan periksa bingkai (*frame*) di layar. Jika bingkai belum lengkap, kirim perintah `resync_frames` dari detail booth.
4. Pilih **Cetak uji** dan **Uji strip**. Pastikan foto tercetak utuh dan potongan strip tepat. Jika kios, kamera, atau printer gagal, tunda pembukaan booth.
5. Jika ada gangguan, pilih `collect_diagnostics` di bagian **Perintah** pada detail booth lalu klik **Kirim**. Setelah selesai, buka **Riwayat perintah dan diagnostik** lalu klik **Unduh diagnostik**.

![Detail Booth Jajag 1 dengan status Online, versi, konfigurasi, dan Unduh diagnostik](images/installation/05-booth-online.png)

### Tautkan WhatsApp dan kirim pesan uji

1. Sebagai manajer, buka [WhatsApp](https://admin.bykami.id/whatsapp). Jika status **belum tertaut**, pilih **Tautkan WhatsApp** dan selesaikan konfirmasi sesuai akun.
2. Pada ponsel pengirim, buka **WhatsApp → Perangkat tertaut → Tautkan perangkat**. Pindai QR yang muncul di konsol. Jika status sudah **Tertaut**, lanjutkan tanpa menautkan ulang.
3. Periksa templat **Pesan galeri WhatsApp**. Gunakan `{link}` tepat satu kali. Masukkan nomor uji milik tim di **Kirim pesan uji**, kirim dan pastikan pesan diterima. Tautan contoh dalam pesan uji memang tidak dapat dibuka.

![Status WhatsApp belum tertaut, tombol penautan, contoh posisi QR, dan templat pesan galeri](images/installation/06-whatsapp.png)

## 8. Naikkan pilot menjadi stabil

Setelah satu booth berjalan **72 jam tanpa masalah**, manajer membuka [Booth → Rilis](https://admin.bykami.id/booth-releases). Cocokkan nomor versi dengan yang diuji, centang **Pilot bersih 72 jam**, lalu klik **Tetapkan stable**. Halaman Instalasi booth selanjutnya menggunakan rilis stabil.

## 9. Jika pemasangan terhenti

| Pesan atau gejala | Tindakan |
|---|---|
| **Belum ada rilis booth.** | Belum ada rilis di kanal pilot atau stabil. Hubungi manajer untuk memeriksa dan menetapkan rilis. |
| Kode tidak valid, kedaluwarsa, atau sudah dipakai | Periksa pilihan booth. Minta manajer membuat kode baru. Kode berlaku 60 menit dan hanya bisa dipakai sekali. |
| UAC ditolak | Jalankan kembali Setup, pilih **Ya** dan gunakan akun administrator Windows. Jika tidak punya izin, hubungi pengelola PC. |
| Smart App Control memblokir berkas | Minta pengelola memastikan PC disetujui untuk pilot dan status Smart App Control **Off**. Gunakan hanya unduhan resmi. |
| Printer tidak ditemukan | Periksa driver DNP, kabel, dan nama kedua antrean, termasuk spasi dalam `DS-RX1 cut`. Antrean lainnya harus bernama `DS-RX1`. |
| Build Windows di bawah 22621 | Minta pengelola memperbarui Windows 11 Pro x64, lalu cek lagi dengan `winver`. |
| Tidak ada internet atau GitHub tidak terjangkau | Periksa kabel dan koneksi 4G. Coba lagi setelah koneksi pulih. Jika unduhan Setup belum tersedia untuk rilis lama, gunakan cara B. |
| Tanda tangan atau pemeriksaan ZIP gagal | Hentikan pemasangan. Periksa sumber unduhan bersama manajer. Jangan lewati verifikasi. |

## 10. Jaga keamanan

- Jangan bagikan kode pendaftaran, perintah PowerShell yang berisi kode, atau foto halaman hasil. Kode dapat terlihat di riwayat PowerShell dan argumen proses. Keluar dari konsol setelah selesai.
- Kunci privat rilis tidak pernah ditempatkan di PC booth. Skrip memakai kunci publik untuk memeriksa tanda tangan manifes. Untuk identitasnya, PC menyimpan token booth yang dilindungi Windows DPAPI.
- Setup, paket pemasang, dan aplikasi pilot belum ditandatangani dengan Authenticode. Gunakan hanya untuk pilot yang disetujui. Unduh dari konsol resmi karena tanda tangan manifes melindungi ZIP aplikasi dan tidak mencakup Setup.exe atau skrip pemasang.
