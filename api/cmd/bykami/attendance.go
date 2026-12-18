package main

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	"github.com/bhaktiyudha/bykami/api/internal/attendance"
)

// newAttendanceService wires the attendance module from the environment. Every
// secret comes from /etc/bykami.env (mode 0600), never argv.
//
// A box with no Google client is still safe: the attendance host serves the API
// and the PWA, and the sign-in routes answer 503 AUTH_NOT_CONFIGURED until the
// client id/secret are set — the same gate shape as the platform's OTP sender.
func newAttendanceService(db *sql.DB, dsn string, log *slog.Logger) *attendance.Service {
	publicURL := strings.TrimSpace(os.Getenv("BYKAMI_ATTENDANCE_PUBLIC_URL"))
	if publicURL == "" {
		publicURL = "https://absensi.bykami.id"
	}

	var oauth attendance.GoogleOAuth
	clientID := strings.TrimSpace(os.Getenv("BYKAMI_ATTENDANCE_GOOGLE_CLIENT_ID"))
	clientSecret := strings.TrimSpace(os.Getenv("BYKAMI_ATTENDANCE_GOOGLE_CLIENT_SECRET"))
	if clientID != "" && clientSecret != "" {
		oauth = &attendance.GoogleOAuthClient{
			ClientID:     clientID,
			ClientSecret: clientSecret,
			RedirectURI:  publicURL + "/api/v1/auth/google/callback",
		}
	}

	var store attendance.Storage
	storageKind := "local"
	r2Endpoint := strings.TrimSpace(os.Getenv("BYKAMI_ATTENDANCE_R2_ENDPOINT"))
	r2Bucket := strings.TrimSpace(os.Getenv("BYKAMI_ATTENDANCE_R2_BUCKET"))
	r2Key := strings.TrimSpace(os.Getenv("BYKAMI_ATTENDANCE_R2_ACCESS_KEY_ID"))
	r2Secret := strings.TrimSpace(os.Getenv("BYKAMI_ATTENDANCE_R2_SECRET_ACCESS_KEY"))
	if r2Endpoint != "" && r2Bucket != "" && r2Key != "" && r2Secret != "" {
		store = &attendance.R2Storage{Endpoint: r2Endpoint, Bucket: r2Bucket, AccessKeyID: r2Key, SecretAccessKey: r2Secret}
		storageKind = "r2"
	} else {
		dir := strings.TrimSpace(os.Getenv("BYKAMI_ATTENDANCE_LOCAL_DIR"))
		if dir == "" {
			dir = filepath.Join(filepath.Dir(dsn), "attendance-photos")
		}
		store = &attendance.LocalStorage{Root: dir}
	}

	secureCookies := strings.TrimSpace(os.Getenv("BYKAMI_ATTENDANCE_INSECURE_COOKIES")) != "1"
	svc := attendance.New(attendance.Config{
		DB:               db,
		Storage:          store,
		Log:              log,
		AdminEmails:      splitCSV(os.Getenv("BYKAMI_ATTENDANCE_ADMIN_EMAILS")),
		OAuth:            oauth,
		PublicURL:        publicURL,
		SecureCookies:    secureCookies,
		DevLogin:         strings.TrimSpace(os.Getenv("BYKAMI_ATTENDANCE_DEV_LOGIN")) == "1",
		CleanupAtUTC:     strings.TrimSpace(os.Getenv("BYKAMI_ATTENDANCE_CLEANUP_UTC")),
		StorageDriver:    storageKind,
		WebhookURL:       strings.TrimSpace(os.Getenv("BYKAMI_ATTENDANCE_WEBHOOK_URL")),
		WebhookSecret:    strings.TrimSpace(os.Getenv("BYKAMI_ATTENDANCE_WEBHOOK_SECRET")),
		TelegramBotToken: strings.TrimSpace(os.Getenv("BYKAMI_ATTENDANCE_TELEGRAM_BOT_TOKEN")),
		TelegramChatID:   strings.TrimSpace(os.Getenv("BYKAMI_ATTENDANCE_TELEGRAM_CHAT_ID")),
	})
	log.Info("attendance configured",
		"google_oauth", oauth != nil,
		"storage", storageKind,
		"webhook", strings.TrimSpace(os.Getenv("BYKAMI_ATTENDANCE_WEBHOOK_URL")) != "",
		"admins_configured", len(splitCSV(os.Getenv("BYKAMI_ATTENDANCE_ADMIN_EMAILS"))) > 0,
		"public_url", publicURL)
	return svc
}

func splitCSV(s string) []string {
	var out []string
	for _, part := range strings.Split(s, ",") {
		if part = strings.TrimSpace(part); part != "" {
			out = append(out, part)
		}
	}
	return out
}

// attendanceCmd implements `bykami -db … attendance <seed|admin> <args>`.
func attendanceCmd(svc *attendance.Service, args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: attendance seed | attendance admin <google-email>")
	}
	switch args[0] {
	case "seed":
		return attendanceSeed(context.Background(), svc)
	case "admin":
		if len(args) < 2 {
			return fmt.Errorf("usage: attendance admin <google-email>")
		}
		email := strings.ToLower(strings.TrimSpace(args[1]))
		role, status := attendance.RoleAdmin, attendance.StatusActive
		if _, err := svc.CreateUser(context.Background(), "", attendance.UserInput{Email: &email, Role: &role, Status: &status}); err == nil {
			fmt.Printf("created ADMIN %s (ACTIVE)\n", email)
			return nil
		}
		users, listErr := svc.ListUsers(context.Background())
		if listErr != nil {
			return listErr
		}
		for _, existing := range users {
			if strings.EqualFold(existing.Email, email) {
				if _, uerr := svc.UpdateUser(context.Background(), "", existing.ID,
					attendance.UserInput{Role: &role, Status: &status}); uerr != nil {
					return uerr
				}
				fmt.Printf("promoted %s to ADMIN (ACTIVE)\n", email)
				return nil
			}
		}
		return fmt.Errorf("could not create or find %s", email)
	default:
		return fmt.Errorf("unknown attendance subcommand %q (want seed or admin)", args[0])
	}
}

// attendanceSeed inserts the spec's sample data: two outlets on an 11:00 shift
// and three sample staff, idempotent by outlet code and email. Real outlets and
// staff are added from the admin PWA afterwards.
func attendanceSeed(ctx context.Context, svc *attendance.Service) error {
	samples := []struct {
		Code, Name, Address string
		Lat, Lng            float64
	}{
		{"PB-MLG-01", "Photobox Malioboro", "Malioboro, Yogyakarta", -7.7928, 110.3656},
		{"PB-JKT-01", "Photobox Jakarta Selatan", "Kemang, Jakarta Selatan", -6.2607, 106.8139},
	}
	existing, err := svc.ListOutlets(ctx)
	if err != nil {
		return err
	}
	byCode := map[string]attendance.Outlet{}
	for _, o := range existing {
		byCode[o.Code] = o
	}
	var outletIDs []string
	for _, s := range samples {
		if o, ok := byCode[s.Code]; ok {
			outletIDs = append(outletIDs, o.ID)
			fmt.Printf("outlet %s already exists (%s)\n", o.Code, o.ID)
			continue
		}
		code, name, addr := s.Code, s.Name, s.Address
		lat, lng := s.Lat, s.Lng
		o, err := svc.CreateOutlet(ctx, "", attendance.OutletInput{
			Code: &code, Name: &name, Address: &addr, Latitude: &lat, Longitude: &lng,
		})
		if err != nil {
			return fmt.Errorf("seed outlet %s: %w", s.Code, err)
		}
		outletIDs = append(outletIDs, o.ID)
		fmt.Printf("outlet %s created (%s)\n", o.Code, o.ID)
	}

	staff := []struct{ Email, Name, Code string }{
		{"staff1@example.com", "Staf Satu", "STF-001"},
		{"staff2@example.com", "Staf Dua", "STF-002"},
		{"staff3@example.com", "Staf Tiga", "STF-003"},
	}
	assigned := []string{outletIDs[0]}
	if len(outletIDs) > 1 {
		assigned = []string{outletIDs[0], outletIDs[1]}
	}
	users, err := svc.ListUsers(ctx)
	if err != nil {
		return err
	}
	seen := map[string]bool{}
	for _, u := range users {
		seen[strings.ToLower(u.Email)] = true
	}
	for i, s := range staff {
		if seen[s.Email] {
			fmt.Printf("staff %s already exists\n", s.Email)
			continue
		}
		email, name, code := s.Email, s.Name, s.Code
		in := attendance.UserInput{Email: &email, FullName: &name, EmployeeCode: &code, OutletIDs: &assigned}
		if _, err := svc.CreateUser(ctx, "", in); err != nil {
			return fmt.Errorf("seed staff %s: %w", s.Email, err)
		}
		_ = i
		fmt.Printf("staff %s created (%s)\n", s.Email, s.Code)
	}
	return nil
}
