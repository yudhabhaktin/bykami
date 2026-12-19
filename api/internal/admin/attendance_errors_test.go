package admin

import (
	"errors"
	"testing"

	"github.com/bhaktiyudha/bykami/api/internal/attendance"
)

func TestAttendanceMessages(t *testing.T) {
	cases := map[string]string{
		"LAST_ADMIN":            "Sisakan minimal satu admin aktif.",
		"EMAIL_TAKEN":           "Email atau kode staf sudah digunakan.",
		"EMAIL_INVALID":         "Alamat email tidak valid.",
		"EMAIL_REQUIRED":        "Email Google wajib diisi.",
		"EMPLOYEE_CODE_INVALID": "Kode staf harus 2–32 karakter, huruf A-Z, angka, tanda hubung, atau garis bawah.",
		"EMPLOYEE_CODE_TAKEN":   "Kode staf sudah digunakan.",
		"ROLE_INVALID":          "Peran harus Staf atau Admin.",
		"STATUS_INVALID":        "Status harus Menunggu, Aktif, atau Nonaktif.",
		"USER_NOT_PENDING":      "Hanya akun menunggu yang dapat disetujui.",
		"CANNOT_REVOKE_SELF":    "Tidak dapat mencabut akses sendiri.",
		"CANNOT_DELETE_SELF":    "Tidak dapat menghapus akun sendiri secara permanen.",
		"USER_HAS_ATTENDANCE":   "Staf memiliki riwayat kehadiran.",
		"NOT_FOUND":             "Staf tidak ditemukan.",
		"OUTLET_HAS_APPS":       "Outlet masih memiliki aplikasi terpasang. Nonaktifkan saja.",
		"OUTLET_HAS_GRANTS":     "Outlet masih memiliki hak akses.",
		"OUTLET_HAS_ROOMS":      "Outlet masih terhubung ke ruang booking.",
		"OUTLET_HAS_BOOTHS":     "Outlet masih terhubung ke booth.",
		"OUTLET_IN_USE":         "Outlet masih dipakai booth/ruangan — nonaktifkan saja.",
	}
	for code, want := range cases {
		if got := attendanceMessage(&attendance.APIError{Code: code}); got != want {
			t.Errorf("%s = %q, want %q", code, got, want)
		}
	}
	if got := attendanceMessage(errors.New("boom")); got != "Gagal menyimpan." {
		t.Errorf("fallback = %q", got)
	}
}
