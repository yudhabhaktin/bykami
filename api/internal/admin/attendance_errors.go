package admin

import (
	"errors"

	"github.com/bhaktiyudha/bykami/api/internal/attendance"
)

var attendanceMessages = map[string]string{
	"ACTIVE_INVALID":                "Pilih status aktif atau nonaktif.",
	"OUTLET_CODE_INVALID":           "Kode harus 2–32 karakter dan diawali huruf atau angka. Gunakan huruf, angka, dan tanda hubung.",
	"OUTLET_CODE_TAKEN":             "Kode outlet sudah digunakan.",
	"OUTLET_NAME_REQUIRED":          "Nama outlet wajib diisi.",
	"OUTLET_COORDINATES_INVALID":    "Isi lintang antara -90 dan 90 serta bujur antara -180 dan 180.",
	"MAPS_INVALID":                  "Koordinat tidak ditemukan. Gunakan link panjang Google Maps atau isi lintang dan bujur.",
	"OUTLET_NOT_FOUND":              "Outlet tidak ditemukan.",
	"OUTLET_HAS_GRANTS":             "Outlet masih memiliki hak akses.",
	"OUTLET_HAS_ROOMS":              "Outlet masih terhubung ke ruang booking.",
	"OUTLET_HAS_BOOTHS":             "Outlet masih terhubung ke booth.",
	"OUTLET_HAS_APPS":               "Outlet masih memiliki aplikasi terpasang. Nonaktifkan saja.",
	"OUTLET_HAS_STAFF":              "Outlet masih memiliki staf. Nonaktifkan saja.",
	"OUTLET_HAS_ATTENDANCE":         "Outlet memiliki riwayat kehadiran. Nonaktifkan saja.",
	"OUTLET_IN_USE":                 "Outlet masih dipakai booth/ruangan — nonaktifkan saja.",
	"CONFIRM_REQUIRED":              "Centang konfirmasi untuk menghapus.",
	"RADIUS_INVALID":                "Radius harus antara 20 dan 500 meter.",
	"MAX_ACCURACY_INVALID":          "Batas akurasi GPS harus antara 20 dan 300 meter.",
	"OPEN_BEFORE_INVALID":           "Waktu buka sebelum shift harus antara 0 dan 720 menit.",
	"CLOSE_AFTER_INVALID":           "Waktu tutup harus antara 0 dan 720 menit.",
	"TIMEZONE_INVALID":              "Pilih zona waktu outlet.",
	"GRACE_MINUTES_INVALID":         "Toleransi terlambat harus antara 0 dan 60 menit.",
	"SHIFT_NAME_INVALID":            "Isi nama shift hingga 40 karakter.",
	"SHIFT_NAME_TAKEN":              "Nama shift sudah digunakan.",
	"SHIFT_DAYS_INVALID":            "Pilih setidaknya satu hari kerja.",
	"SHIFT_START_INVALID":           "Periksa jam mulai shift.",
	"SHIFT_TIME_INVALID":            "Jam selesai harus setelah jam mulai pada hari yang sama.",
	"SHIFT_LIMIT":                   "Maksimal 12 shift per outlet.",
	"SHIFT_WINDOW_CROSSES_MIDNIGHT": "Waktu absensi tidak boleh melewati tengah malam.",
	"SHIFT_NOT_FOUND":               "Shift tidak ditemukan.",
	"SHIFT_HAS_ATTENDANCE":          "Shift memiliki riwayat kehadiran. Nonaktifkan saja.",
	"LAST_SHIFT":                    "Sisakan minimal satu shift aktif. Tambah shift lain dahulu.",
	"LAST_ADMIN":                    "Sisakan minimal satu admin aktif.",
	"USER_HAS_ATTENDANCE":           "Staf memiliki riwayat kehadiran.",
	"EMAIL_TAKEN":                   "Email atau kode staf sudah digunakan.",
	"EMAIL_INVALID":                 "Alamat email tidak valid.",
	"EMAIL_REQUIRED":                "Email Google wajib diisi.",
	"EMPLOYEE_CODE_INVALID":         "Kode staf harus 2–32 karakter, huruf A-Z, angka, tanda hubung, atau garis bawah.",
	"EMPLOYEE_CODE_TAKEN":           "Kode staf sudah digunakan.",
	"ROLE_INVALID":                  "Peran harus Staf atau Admin.",
	"STATUS_INVALID":                "Status harus Menunggu, Aktif, atau Nonaktif.",
	"USER_NOT_PENDING":              "Hanya akun menunggu yang dapat disetujui.",
	"CANNOT_REVOKE_SELF":            "Tidak dapat mencabut akses sendiri.",
	"CANNOT_DELETE_SELF":            "Tidak dapat menghapus akun sendiri secara permanen.",
	"NOT_FOUND":                     "Staf tidak ditemukan.",
}

func attendanceMessage(err error) string {
	var e *attendance.APIError
	if errors.As(err, &e) && attendanceMessages[e.Code] != "" {
		return attendanceMessages[e.Code]
	}
	return "Gagal menyimpan."
}

func formError(code string) error { return &attendance.APIError{Code: code} }
