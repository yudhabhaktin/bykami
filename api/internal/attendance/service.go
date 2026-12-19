// Package attendance is the photobox outlet attendance module: Google sign-in,
// geofenced check-in with a mandatory live photo, permanent attendance rows,
// a seven-day photo purge, and arrival notifications.
//
// It lives inside the same Go binary and the same SQLite database as the rest
// of the platform. The module owns its tables (`attendance_*`) and its HTTP
// host (`absensi.bykami.id`); nothing else imports it, and it imports the store
// only for the migration/constraint helper.
package attendance

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"
	_ "time/tzdata" // timezone names (Asia/Jakarta et al.) work even in a static binary

	"github.com/google/uuid"

	"github.com/bhaktiyudha/bykami/api/internal/store"
)

const (
	RoleStaff = "STAFF"
	RoleAdmin = "ADMIN"

	StatusPending  = "PENDING"
	StatusActive   = "ACTIVE"
	StatusDisabled = "DISABLED"

	CheckIn  = "CHECK_IN"
	CheckOut = "CHECK_OUT"

	PhotoAvailable = "AVAILABLE"
	PhotoDeleted   = "DELETED"

	// PhotoRetentionDays is fixed at seven days, as decided: no per-outlet
	// override and no environment knob. Photos are the only thing that expires;
	// attendance rows stay forever.
	PhotoRetentionDays = 7
	PhotoRetention     = PhotoRetentionDays * 24 * time.Hour

	staffSessionTTL = 12 * time.Hour
	adminSessionTTL = 8 * time.Hour

	outboxMaxAttempts = 5

	defaultPublicURL = "https://absensi.bykami.id"
)

// Config wires a Service. Secrets arrive from the environment in main.go, never
// from command-line arguments.
type Config struct {
	DB      *sql.DB
	Storage Storage
	// StorageDriver names the backend Storage talks to ("local" or "r2").
	// It is recorded on each row so a later backend switch cannot silently
	// look for — or purge — an old photo in the wrong place.
	StorageDriver string
	// Now is injectable for tests; production leaves it nil (time.Now).
	Now func() time.Time
	Log *slog.Logger

	// AdminEmails are Google addresses that are admitted as ADMIN on first
	// sign-in, even on an empty database. This is the bootstrap credential:
	// there is no seed password to leak because there is no password.
	AdminEmails []string
	// OAuth is the Google authorization-code client. Nil disables sign-in
	// (routes answer 503), the same safe default shape as the platform's OTP
	// gate.
	OAuth GoogleOAuth
	// PublicURL is the origin the PWA is served from; it fixes the OAuth
	// redirect URI and the admin links in notifications.
	PublicURL string
	// SecureCookies sets the Secure attribute and the __Host- cookie prefix.
	// Always true in production; tests and local http development set false.
	SecureCookies bool
	// DevLogin enables the local-validation dev sign-in route
	// (POST /api/v1/auth/dev-login). Off unless BYKAMI_ATTENDANCE_DEV_LOGIN=1
	// is set explicitly for a local run — never in the deployed defaults.
	DevLogin bool

	// CleanupAtUTC is the daily photo purge time, HH:MM UTC. Default 19:15
	// (02:15 WIB), matching the spec's CLEANUP_CRON.
	CleanupAtUTC string

	WebhookURL       string
	WebhookSecret    string
	TelegramBotToken string
	TelegramChatID   string
	// HTTPClient is used for the webhook and Telegram calls. Nil means
	// http.DefaultClient.
	HTTPClient *http.Client
}

// Service is the attendance module.
type Service struct {
	db     *sql.DB
	store  Storage
	nowFn  func() time.Time
	log    *slog.Logger
	admins map[string]bool
	oauth  GoogleOAuth
	public string
	secure bool

	cleanupAtUTC  string
	storageDriver string
	devLoginOn    bool

	notifier *notifier

	locCache sync.Map // timezone string -> *time.Location
}

// New builds the service. It does not start background workers; call Run in a
// goroutine to start the daily cleanup and outbox retry loops.
func New(cfg Config) *Service {
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	log := cfg.Log
	if log == nil {
		log = slog.Default()
	}
	admins := make(map[string]bool)
	for _, e := range cfg.AdminEmails {
		if e = strings.ToLower(strings.TrimSpace(e)); e != "" {
			admins[e] = true
		}
	}
	public := strings.TrimRight(strings.TrimSpace(cfg.PublicURL), "/")
	if public == "" {
		public = defaultPublicURL
	}
	cleanupAt := strings.TrimSpace(cfg.CleanupAtUTC)
	if cleanupAt == "" {
		cleanupAt = "19:15"
	}
	driver := strings.ToLower(strings.TrimSpace(cfg.StorageDriver))
	if driver == "" {
		driver = "local"
	}
	svc := &Service{
		db:            cfg.DB,
		store:         cfg.Storage,
		nowFn:         nowFn,
		log:           log,
		admins:        admins,
		oauth:         cfg.OAuth,
		public:        public,
		secure:        cfg.SecureCookies,
		cleanupAtUTC:  cleanupAt,
		storageDriver: driver,
		devLoginOn:    cfg.DevLogin,
		notifier:      newNotifier(cfg.WebhookURL, cfg.WebhookSecret, cfg.TelegramBotToken, cfg.TelegramChatID, cfg.HTTPClient),
	}
	return svc
}

func (s *Service) now() time.Time { return s.nowFn().UTC() }

func (s *Service) location(tz string) (*time.Location, error) {
	if v, ok := s.locCache.Load(tz); ok {
		return v.(*time.Location), nil
	}
	loc, err := time.LoadLocation(tz)
	if err != nil {
		return nil, fmt.Errorf("attendance: unknown timezone %q: %w", tz, err)
	}
	s.locCache.Store(tz, loc)
	return loc, nil
}

func newID() string { return uuid.NewString() }

// ---- Users ----

// User is an attendance account: a staff member or an admin, established by
// signing in with a Google account.
type User struct {
	ID           string   `json:"id"`
	GoogleSub    string   `json:"-"`
	Email        string   `json:"email"`
	FullName     string   `json:"full_name"`
	EmployeeCode string   `json:"employee_code"`
	Role         string   `json:"role"`
	Status       string   `json:"status"`
	OutletIDs    []string `json:"outlet_ids"`
	// ShiftIDs are the shifts the admin assigned this user to; OutletIDs is
	// derived from them (a user may check in at an outlet only through an
	// assigned, active shift).
	ShiftIDs []string `json:"shift_ids"`
	// HasAttendance reports whether any attendance row references this user.
	// Such users can have their access revoked but never deleted: the log is
	// the audit trail and its FK has no cascade.
	HasAttendance bool       `json:"has_attendance"`
	CreatedAt     time.Time  `json:"created_at"`
	UpdatedAt     time.Time  `json:"updated_at"`
	ApprovedAt    *time.Time `json:"approved_at,omitempty"`
	ApprovedBy    string     `json:"approved_by,omitempty"`
}

func (u User) IsAdmin() bool { return u.Role == RoleAdmin }

const userColumns = `id, google_sub, email, full_name, employee_code, role, status, created_at, updated_at, approved_at, approved_by`

type scanner interface {
	Scan(dest ...any) error
}

func scanUser(r scanner) (User, error) {
	var (
		u          User
		sub        sql.NullString
		code       sql.NullString
		approvedAt sql.NullInt64
		approvedBy sql.NullString
		createdAt  int64
		updatedAt  int64
	)
	if err := r.Scan(&u.ID, &sub, &u.Email, &u.FullName, &code, &u.Role, &u.Status,
		&createdAt, &updatedAt, &approvedAt, &approvedBy); err != nil {
		return User{}, err
	}
	u.GoogleSub = sub.String
	u.EmployeeCode = code.String
	u.CreatedAt = time.Unix(createdAt, 0).UTC()
	u.UpdatedAt = time.Unix(updatedAt, 0).UTC()
	if approvedAt.Valid {
		t := time.Unix(approvedAt.Int64, 0).UTC()
		u.ApprovedAt = &t
	}
	u.ApprovedBy = approvedBy.String
	u.OutletIDs = []string{}
	return u, nil
}

func (s *Service) userOutlets(ctx context.Context, userID string) ([]string, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT DISTINCT s.outlet_id FROM attendance_shift_staff ss
		   JOIN attendance_shifts s ON s.id = ss.shift_id
		  WHERE ss.user_id = ? ORDER BY s.outlet_id`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	ids := []string{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func (s *Service) withOutlets(ctx context.Context, u User) (User, error) {
	ids, err := s.userOutlets(ctx, u.ID)
	if err != nil {
		return User{}, err
	}
	shiftIDs, err := s.userShiftIDs(ctx, u.ID)
	if err != nil {
		return User{}, err
	}
	u.OutletIDs = ids
	u.ShiftIDs = shiftIDs
	return u, nil
}

// userWithOutlets loads a user and fills the derived outlet and shift ids.
func (s *Service) userWithOutlets(ctx context.Context, id string) (User, error) {
	u, err := s.UserByID(ctx, id)
	if err != nil {
		return User{}, err
	}
	return s.withOutlets(ctx, u)
}

// userShiftIDs lists the shifts assigned to a user.
func (s *Service) userShiftIDs(ctx context.Context, userID string) ([]string, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT shift_id FROM attendance_shift_staff WHERE user_id = ? ORDER BY shift_id`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	ids := []string{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// UserByID loads one attendance user.
func (s *Service) UserByID(ctx context.Context, id string) (User, error) {
	u, err := scanUser(s.db.QueryRowContext(ctx, `SELECT `+userColumns+` FROM attendance_users WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return User{}, errNotFound
	}
	if err != nil {
		return User{}, err
	}
	return s.withOutlets(ctx, u)
}

// SignInOrRegister turns a verified Google identity into an attendance user.
//
// A known google_sub keeps its row. A pre-registered (unbound) email is bound
// to this subject on first sign-in. A row whose email is already bound to a
// different Google subject is refused: a reassigned Workspace address must not
// inherit the previous employee's account. An unknown email becomes PENDING
// STAFF unless it is in the configured admin allowlist, in which case it is
// created ACTIVE ADMIN — that is what bootstraps the first administrator
// without a seed password.
func (s *Service) SignInOrRegister(ctx context.Context, ident GoogleIdentity) (User, error) {
	email := strings.ToLower(strings.TrimSpace(ident.Email))
	if ident.Sub == "" || email == "" || !ident.EmailVerified {
		return User{}, errors.New("attendance: unverified google identity")
	}
	now := s.now().Unix()

	// Existing row by google_sub, else by email (pre-registered or pending).
	u, err := scanUser(s.db.QueryRowContext(ctx,
		`SELECT `+userColumns+` FROM attendance_users WHERE google_sub = ?`, ident.Sub))
	if errors.Is(err, sql.ErrNoRows) {
		u, err = scanUser(s.db.QueryRowContext(ctx,
			`SELECT `+userColumns+` FROM attendance_users WHERE email = ?`, email))
		if err == nil && u.GoogleSub != "" && u.GoogleSub != ident.Sub {
			return User{}, errIdentityMismatch
		}
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return User{}, err
	}

	if errors.Is(err, sql.ErrNoRows) {
		u = User{
			ID:        newID(),
			GoogleSub: ident.Sub,
			Email:     email,
			FullName:  ident.Name,
			Role:      RoleStaff,
			Status:    StatusPending,
		}
		if s.admins[email] {
			u.Role = RoleAdmin
			u.Status = StatusActive
		}
		_, err = s.db.ExecContext(ctx, `
			INSERT INTO attendance_users (id, google_sub, email, full_name, employee_code, role, status, created_at, updated_at, approved_at)
			VALUES (?, ?, ?, ?, NULL, ?, ?, ?, ?, ?)`,
			u.ID, u.GoogleSub, u.Email, u.FullName, u.Role, u.Status, now, now, nullableUnix(u.Status == StatusActive, now))
		if err != nil {
			if store.IsConstraint(err) {
				// A concurrent first sign-in won the insert; read it back under
				// the same identity rules instead of trusting the race.
				return s.resolveSignInRace(ctx, ident, email)
			}
			return User{}, fmt.Errorf("attendance: insert user: %w", err)
		}
		return s.withOutlets(ctx, u)
	}

	// Existing user found by email. Its google_sub is either empty (bind it
	// now) or already equal to this subject; anything else was rejected above.
	if u.GoogleSub != "" && u.GoogleSub != ident.Sub {
		return User{}, errIdentityMismatch
	}
	newName := u.FullName
	if ident.Name != "" {
		newName = ident.Name
	}

	// The allowlist is a first-sign-in bootstrap only: a PENDING account is
	// admitted as ACTIVE ADMIN, but an explicit demotion or disable is never
	// undone by signing in again. Profile-only updates never write role or
	// status, so an admin's concurrent change is not overwritten by a login.
	if s.admins[email] && u.Status == StatusPending {
		if _, err := s.db.ExecContext(ctx, `
			UPDATE attendance_users
			   SET google_sub = COALESCE(NULLIF(google_sub, ''), ?), email = ?, full_name = ?,
			       role = ?, status = ?, approved_at = COALESCE(approved_at, ?), updated_at = ?
			 WHERE id = ? AND status = ? AND (google_sub IS NULL OR google_sub = '' OR google_sub = ?)`,
			ident.Sub, email, newName, RoleAdmin, StatusActive, now, now, u.ID, StatusPending, ident.Sub); err != nil {
			return User{}, fmt.Errorf("attendance: promote admin on sign-in: %w", err)
		}
	} else if _, err := s.db.ExecContext(ctx, `
		UPDATE attendance_users
		   SET google_sub = COALESCE(NULLIF(google_sub, ''), ?), email = ?, full_name = ?, updated_at = ?
		 WHERE id = ? AND (google_sub IS NULL OR google_sub = '' OR google_sub = ?)`,
		ident.Sub, email, newName, now, u.ID, ident.Sub); err != nil {
		return User{}, fmt.Errorf("attendance: update user on sign-in: %w", err)
	}

	// Reload the row: an admin may have changed role/status while this request
	// was in flight, and the fresh row is what the callback must authorize on.
	fresh, err := s.UserByID(ctx, u.ID)
	if err != nil {
		return User{}, err
	}
	return fresh, nil
}

// resolveSignInRace reads the row that won a concurrent first sign-in insert
// and applies the same identity-mismatch rule before refreshing its profile.
func (s *Service) resolveSignInRace(ctx context.Context, ident GoogleIdentity, email string) (User, error) {
	u, err := scanUser(s.db.QueryRowContext(ctx,
		`SELECT `+userColumns+` FROM attendance_users WHERE email = ?`, email))
	if err != nil {
		return User{}, err
	}
	if u.GoogleSub != "" && u.GoogleSub != ident.Sub {
		return User{}, errIdentityMismatch
	}
	now := s.now().Unix()
	newName := u.FullName
	if ident.Name != "" {
		newName = ident.Name
	}
	if _, err := s.db.ExecContext(ctx, `
		UPDATE attendance_users
		   SET google_sub = COALESCE(NULLIF(google_sub, ''), ?), full_name = ?, updated_at = ?
		 WHERE id = ? AND (google_sub IS NULL OR google_sub = '' OR google_sub = ?)`,
		ident.Sub, newName, now, u.ID, ident.Sub); err != nil {
		return User{}, err
	}
	return s.UserByID(ctx, u.ID)
}

func nullableUnix(ok bool, v int64) *int64 {
	if !ok {
		return nil
	}
	return &v
}

var (
	emailPattern       = regexp.MustCompile(`^[^@\s]+@[^@\s]+\.[^@\s]+$`)
	employeeCodeFormat = regexp.MustCompile(`^[A-Z0-9][A-Z0-9_-]{1,31}$`)
	outletCodeFormat   = regexp.MustCompile(`^[A-Z0-9][A-Z0-9_-]{1,31}$`)
)

// UserInput is the admin's create/update payload. Pointers so a PATCH can omit
// a field instead of zeroing it.
type UserInput struct {
	ConsoleOutlets []string  `json:"-"`
	Email          *string   `json:"email"`
	FullName       *string   `json:"full_name"`
	EmployeeCode   *string   `json:"employee_code"`
	Role           *string   `json:"role"`
	Status         *string   `json:"status"`
	OutletIDs      *[]string `json:"outlet_ids"`
	// ShiftIDs assigns particular shifts (each covers its outlet). When it
	// is omitted but OutletIDs is sent, the legacy outlet selection expands
	// to every shift of those outlets.
	ShiftIDs *[]string `json:"shift_ids"`
}

// CreateUser is the admin "register staff" action: the staff member's Google
// email becomes an account that can sign in. Status defaults to ACTIVE, because
// the act of registering it is the approval; Google proves ownership at sign-in.
func (s *Service) CreateUser(ctx context.Context, actorID string, in UserInput) (User, error) {
	if in.Email == nil {
		return User{}, apiErr(400, "EMAIL_REQUIRED", "A Google email address is required.")
	}
	email := strings.ToLower(strings.TrimSpace(*in.Email))
	if !emailPattern.MatchString(email) {
		return User{}, apiErr(400, "EMAIL_INVALID", "That is not a valid email address.")
	}
	role := RoleStaff
	if in.Role != nil {
		if *in.Role != RoleStaff && *in.Role != RoleAdmin {
			return User{}, apiErr(400, "ROLE_INVALID", "Role must be STAFF or ADMIN.")
		}
		role = *in.Role
	}
	status := StatusActive
	if in.Status != nil {
		if *in.Status != StatusPending && *in.Status != StatusActive && *in.Status != StatusDisabled {
			return User{}, apiErr(400, "STATUS_INVALID", "Status must be PENDING, ACTIVE or DISABLED.")
		}
		status = *in.Status
	}
	fullName := ""
	if in.FullName != nil {
		fullName = strings.TrimSpace(*in.FullName)
	}
	var code *string
	if in.EmployeeCode != nil {
		c := strings.ToUpper(strings.TrimSpace(*in.EmployeeCode))
		if c != "" {
			if !employeeCodeFormat.MatchString(c) {
				return User{}, apiErr(400, "EMPLOYEE_CODE_INVALID", "Employee code must be 2-32 characters, A-Z, 0-9, - or _.")
			}
			code = &c
		}
	}
	var shiftIDs []string
	if in.ShiftIDs != nil {
		ids, err := s.validShiftIDs(ctx, in.ShiftIDs)
		if err != nil {
			return User{}, err
		}
		shiftIDs = ids
	} else if in.OutletIDs != nil {
		outlets, err := s.validOutletIDs(ctx, in.OutletIDs)
		if err != nil {
			return User{}, err
		}
		ids, err := s.expandOutletShifts(ctx, outlets)
		if err != nil {
			return User{}, err
		}
		shiftIDs = ids
	}

	now := s.now().Unix()
	id := newID()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return User{}, err
	}
	defer tx.Rollback()
	var approvedBy any
	if status == StatusActive {
		approvedBy = approverRef(actorID)
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO attendance_users (id, google_sub, email, full_name, employee_code, role, status, created_at, updated_at, approved_at, approved_by)
		VALUES (?, NULL, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		id, email, fullName, code, role, status, now, now,
		nullableUnix(status == StatusActive, now), approvedBy); err != nil {
		if store.IsConstraint(err) {
			return User{}, apiErr(409, "EMAIL_TAKEN", "A user with that email or employee code already exists.")
		}
		return User{}, fmt.Errorf("attendance: insert user: %w", err)
	}
	if err := replaceShiftAssignments(ctx, tx, id, shiftIDs); err != nil {
		return User{}, err
	}
	if err := syncLegacyOutletAssignments(ctx, tx, id); err != nil {
		return User{}, err
	}
	if err := auditTx(ctx, tx, actorID, "user.create", "user", id, map[string]any{"email": email, "role": role, "status": status, "shift_ids": shiftIDs}); err != nil {
		return User{}, err
	}
	if err := tx.Commit(); err != nil {
		return User{}, err
	}
	return s.userWithOutlets(ctx, id)
}

// UpdateUser is the admin's edit/approve/assign action.
func (s *Service) UpdateUser(ctx context.Context, actorID, userID string, in UserInput) (User, error) {
	u, err := s.UserByID(ctx, userID)
	if err != nil {
		return User{}, err
	}
	original := u
	oldRole, oldStatus := u.Role, u.Status
	if in.Email != nil {
		email := strings.ToLower(strings.TrimSpace(*in.Email))
		if !emailPattern.MatchString(email) {
			return User{}, apiErr(400, "EMAIL_INVALID", "That is not a valid email address.")
		}
		u.Email = email
	}
	if in.FullName != nil {
		u.FullName = strings.TrimSpace(*in.FullName)
	}
	if in.EmployeeCode != nil {
		c := strings.ToUpper(strings.TrimSpace(*in.EmployeeCode))
		if c != "" && !employeeCodeFormat.MatchString(c) {
			return User{}, apiErr(400, "EMPLOYEE_CODE_INVALID", "Employee code must be 2-32 characters, A-Z, 0-9, - or _.")
		}
		u.EmployeeCode = c
	}
	if in.Role != nil {
		if *in.Role != RoleStaff && *in.Role != RoleAdmin {
			return User{}, apiErr(400, "ROLE_INVALID", "Role must be STAFF or ADMIN.")
		}
		u.Role = *in.Role
	}
	if in.Status != nil {
		if *in.Status != StatusPending && *in.Status != StatusActive && *in.Status != StatusDisabled {
			return User{}, apiErr(400, "STATUS_INVALID", "Status must be PENDING, ACTIVE or DISABLED.")
		}
		u.Status = *in.Status
	}
	shiftIDs := u.ShiftIDs
	assignmentsChanged := false
	if in.ShiftIDs != nil {
		shiftIDs, err = s.validShiftIDs(ctx, in.ShiftIDs)
		if err != nil {
			return User{}, err
		}
		assignmentsChanged = true
	} else if in.OutletIDs != nil {
		outlets, err := s.validOutletIDs(ctx, in.OutletIDs)
		if err != nil {
			return User{}, err
		}
		shiftIDs, err = s.expandOutletShifts(ctx, outlets)
		if err != nil {
			return User{}, err
		}
		assignmentsChanged = true
	}

	now := s.now().Unix()
	var approvedAt any
	if u.ApprovedAt != nil {
		approvedAt = u.ApprovedAt.Unix()
	} else if u.Status == StatusActive {
		approvedAt = now
	}
	var approvedBy any
	if u.ApprovedBy != "" {
		approvedBy = u.ApprovedBy
	} else if u.Status == StatusActive && actorID != "" {
		approvedBy = approverRef(actorID)
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return User{}, err
	}
	defer tx.Rollback()
	if in.ConsoleOutlets != nil {
		if in.Email != nil || in.Role != nil || in.OutletIDs != nil {
			return User{}, ErrStaffScope
		}
		if err := checkStaffScope(ctx, tx, original, in.ConsoleOutlets, in.Status != nil); err != nil {
			return User{}, err
		}
	}
	if _, err := tx.ExecContext(ctx, `
		UPDATE attendance_users
		   SET email = ?, full_name = ?, employee_code = NULLIF(?, ''), role = ?, status = ?,
		       approved_at = ?, approved_by = ?, updated_at = ?
		 WHERE id = ?`,
		u.Email, u.FullName, u.EmployeeCode, u.Role, u.Status, approvedAt, approvedBy, now, u.ID); err != nil {
		if store.IsConstraint(err) {
			return User{}, apiErr(409, "EMAIL_TAKEN", "A user with that email or employee code already exists.")
		}
		return User{}, fmt.Errorf("attendance: update user: %w", err)
	}
	if u.Role != oldRole || u.Status != oldStatus {
		// A role or active-state change ends every existing session: a
		// promotion must not upgrade an old staff cookie to admin, and a
		// disable-then-re-enable must not revive old cookies.
		if _, err := tx.ExecContext(ctx, `DELETE FROM attendance_sessions WHERE user_id = ?`, u.ID); err != nil {
			return User{}, err
		}
	}
	if assignmentsChanged && in.ConsoleOutlets != nil {
		if err := replaceScopedShifts(ctx, tx, u.ID, in.ConsoleOutlets, shiftIDs); err != nil {
			return User{}, err
		}
	} else if assignmentsChanged {
		if err := replaceShiftAssignments(ctx, tx, u.ID, shiftIDs); err != nil {
			return User{}, err
		}
		if err := syncLegacyOutletAssignments(ctx, tx, u.ID); err != nil {
			return User{}, err
		}
	}
	if assignmentsChanged {
		meta := map[string]any{"role": u.Role, "status": u.Status, "employee_code": u.EmployeeCode, "shift_ids": shiftIDs}
		if err := auditTx(ctx, tx, actorID, "user.update", "user", u.ID, meta); err != nil {
			return User{}, err
		}
	} else {
		meta := map[string]any{"role": u.Role, "status": u.Status, "employee_code": u.EmployeeCode, "shift_ids": shiftIDs}
		if err := auditTx(ctx, tx, actorID, "user.update", "user", u.ID, meta); err != nil {
			return User{}, err
		}
	}
	if err := tx.Commit(); err != nil {
		return User{}, err
	}
	return s.userWithOutlets(ctx, u.ID)
}

// Console labels belong in audit logs but cannot reference attendance_users.
func approverRef(id string) any {
	if id == "" || strings.HasPrefix(id, "admin:") {
		return nil
	}
	return id
}

// RevokeUserAccess is the admin's "revoke access" action. It ends every
// session, removes all outlet assignments and disables the account; the
// attendance logs stay untouched (check-ins are permanent evidence). The
// admin can re-activate the account later.
func (s *Service) RevokeUserAccess(ctx context.Context, actorID, userID string) (User, error) {
	return s.RevokeOutletStaff(ctx, actorID, userID, nil)
}
func (s *Service) RevokeOutletStaff(ctx context.Context, actorID, userID string, scopeIDs []string) (User, error) {
	u, err := s.UserByID(ctx, userID)
	if err != nil {
		return User{}, err
	}
	if actorID != "" && u.ID == actorID {
		return User{}, apiErr(409, "CANNOT_REVOKE_SELF", "You cannot revoke your own access.")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return User{}, err
	}
	defer tx.Rollback()
	if scopeIDs != nil {
		if err := checkStaffScope(ctx, tx, u, scopeIDs, true); err != nil {
			return User{}, err
		}
	}
	if err := guardLastAdmin(ctx, tx, u, "at least one active admin must remain"); err != nil {
		return User{}, err
	}
	now := s.now().Unix()
	sessRes, err := tx.ExecContext(ctx, `DELETE FROM attendance_sessions WHERE user_id = ?`, u.ID)
	if err != nil {
		return User{}, err
	}
	outRes, err := tx.ExecContext(ctx, `DELETE FROM attendance_outlet_assignments WHERE user_id = ?`, u.ID)
	if err != nil {
		return User{}, err
	}
	shiftRes, err := tx.ExecContext(ctx, `DELETE FROM attendance_shift_staff WHERE user_id = ?`, u.ID)
	if err != nil {
		return User{}, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE attendance_users SET status = ?, updated_at = ? WHERE id = ?`, StatusDisabled, now, u.ID); err != nil {
		return User{}, err
	}
	sessions, _ := sessRes.RowsAffected()
	outlets, _ := outRes.RowsAffected()
	shiftsCleared, _ := shiftRes.RowsAffected()
	if err := auditTx(ctx, tx, actorID, "user.revoke_access", "user", u.ID, map[string]any{
		"email": u.Email, "role": u.Role, "sessions_revoked": sessions, "outlets_cleared": outlets, "shifts_cleared": shiftsCleared,
	}); err != nil {
		return User{}, err
	}
	if err := tx.Commit(); err != nil {
		return User{}, err
	}
	return s.userWithOutlets(ctx, u.ID)
}

// DeleteUser permanently removes an account that has never attended. A user
// with attendance rows cannot be deleted — those rows are the permanent log
// and hold a foreign key to the account — so revoke access instead.
func (s *Service) DeleteUser(ctx context.Context, actorID, userID string) error {
	u, err := s.UserByID(ctx, userID)
	if err != nil {
		return err
	}
	if actorID != "" && u.ID == actorID {
		return apiErr(409, "CANNOT_DELETE_SELF", "You cannot permanently delete your own account.")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := guardLastAdmin(ctx, tx, u, "at least one active admin must remain"); err != nil {
		return err
	}
	var one int
	err = tx.QueryRowContext(ctx, `SELECT 1 FROM attendance_logs WHERE user_id = ? LIMIT 1`, u.ID).Scan(&one)
	if err == nil {
		return apiErr(409, "USER_HAS_ATTENDANCE", "This user has attendance records; revoke access instead.")
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if err := auditTx(ctx, tx, actorID, "user.delete", "user", u.ID, map[string]any{
		"email": u.Email, "role": u.Role, "status": u.Status,
	}); err != nil {
		return err
	}
	// An admin may have approved other accounts; the approver column is a
	// foreign key, so clear those references before removing this row.
	if _, err := tx.ExecContext(ctx, `UPDATE attendance_users SET approved_by = NULL WHERE approved_by = ?`, u.ID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM attendance_users WHERE id = ?`, u.ID); err != nil {
		if store.IsConstraint(err) {
			return apiErr(409, "USER_HAS_ATTENDANCE", "This user has attendance records; revoke access instead.")
		}
		return fmt.Errorf("attendance: delete user: %w", err)
	}
	return tx.Commit()
}

// guardLastAdmin refuses to remove the only ACTIVE admin, which would lock
// every admin page (including Staf) out of the installation.
func guardLastAdmin(ctx context.Context, tx *sql.Tx, u User, msg string) error {
	if u.Role != RoleAdmin || u.Status != StatusActive {
		return nil
	}
	var others int
	if err := tx.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM attendance_users WHERE role = ? AND status = ? AND id <> ?`,
		RoleAdmin, StatusActive, u.ID).Scan(&others); err != nil {
		return err
	}
	if others == 0 {
		return apiErr(409, "LAST_ADMIN", msg)
	}
	return nil
}

func (s *Service) validOutletIDs(ctx context.Context, ids *[]string) ([]string, error) {
	if ids == nil {
		return nil, nil
	}
	seen := map[string]bool{}
	out := make([]string, 0, len(*ids))
	for _, id := range *ids {
		if id == "" || seen[id] {
			continue
		}
		var one int
		err := s.db.QueryRowContext(ctx, `SELECT 1 FROM outlets WHERE id = ?`, id).Scan(&one)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, apiErrDetails(400, "OUTLET_NOT_FOUND", "One of the selected outlets does not exist.", map[string]any{"outlet_id": id})
		}
		if err != nil {
			return nil, err
		}
		seen[id] = true
		out = append(out, id)
	}
	return out, nil
}

// ListUsers returns every attendance user, pending first.
func (s *Service) ListUsers(ctx context.Context) ([]User, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+userColumns+` FROM attendance_users
		ORDER BY CASE status WHEN 'PENDING' THEN 0 WHEN 'ACTIVE' THEN 1 ELSE 2 END, LOWER(full_name), email`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	users := []User{}
	for rows.Next() {
		u, err := scanUser(rows)
		if err != nil {
			return nil, err
		}
		users = append(users, u)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	attended := map[string]bool{}
	arows, err := s.db.QueryContext(ctx, `SELECT DISTINCT user_id FROM attendance_logs`)
	if err != nil {
		return nil, err
	}
	for arows.Next() {
		var id string
		if err := arows.Scan(&id); err != nil {
			arows.Close()
			return nil, err
		}
		attended[id] = true
	}
	if err := arows.Err(); err != nil {
		arows.Close()
		return nil, err
	}
	arows.Close()
	for i := range users {
		full, err := s.withOutlets(ctx, users[i])
		if err != nil {
			return nil, err
		}
		full.HasAttendance = attended[full.ID]
		users[i] = full
	}
	return users, nil
}

// ---- Sessions ----

// CreateSession issues an opaque session token and records only its SHA-256.
// Staff sessions last 12 hours, admin sessions 8.
func (s *Service) CreateSession(ctx context.Context, user User) (string, time.Time, error) {
	ttl := staffSessionTTL
	if user.IsAdmin() {
		ttl = adminSessionTTL
	}
	token, err := RandomURLToken(32)
	if err != nil {
		return "", time.Time{}, err
	}
	now := s.now()
	expires := now.Add(ttl)
	if _, err := s.db.ExecContext(ctx,
		`INSERT INTO attendance_sessions (token_hash, user_id, created_at, expires_at) VALUES (?, ?, ?, ?)`,
		hexSHA256(token), user.ID, now.Unix(), expires.Unix()); err != nil {
		return "", time.Time{}, err
	}
	// Opportunistic sweep: expired sessions have no reason to stay.
	_, _ = s.db.ExecContext(ctx, `DELETE FROM attendance_sessions WHERE expires_at <= ?`, now.Unix())
	return token, expires, nil
}

// UserBySession resolves a cookie value to an ACTIVE user.
func (s *Service) UserBySession(ctx context.Context, token string) (User, error) {
	if token == "" {
		return User{}, errUnauthenticated
	}
	var userID string
	var expires int64
	err := s.db.QueryRowContext(ctx,
		`SELECT user_id, expires_at FROM attendance_sessions WHERE token_hash = ?`, hexSHA256(token)).
		Scan(&userID, &expires)
	if errors.Is(err, sql.ErrNoRows) {
		return User{}, errUnauthenticated
	}
	if err != nil {
		return User{}, err
	}
	if expires <= s.now().Unix() {
		_, _ = s.db.ExecContext(ctx, `DELETE FROM attendance_sessions WHERE token_hash = ?`, hexSHA256(token))
		return User{}, errUnauthenticated
	}
	u, err := s.UserByID(ctx, userID)
	if err != nil {
		return User{}, err
	}
	if u.Status != StatusActive {
		return User{}, apiErr(403, "ACCOUNT_INACTIVE", "Your account is not active.")
	}
	return u, nil
}

// DeleteSession ends one session. Unknown tokens are not an error.
func (s *Service) DeleteSession(ctx context.Context, token string) error {
	if token == "" {
		return nil
	}
	_, err := s.db.ExecContext(ctx, `DELETE FROM attendance_sessions WHERE token_hash = ?`, hexSHA256(token))
	return err
}

// ---- Outlets ----

// Outlet is one geofenced photobox outlet with its shift rule.
type Outlet struct {
	ID                       string  `json:"id"`
	Code                     string  `json:"code"`
	Name                     string  `json:"name"`
	Address                  string  `json:"address"`
	Latitude                 float64 `json:"latitude"`
	Longitude                float64 `json:"longitude"`
	RadiusMeters             int     `json:"radius_meters"`
	MaxAccuracyMeters        int     `json:"max_accuracy_meters"`
	Timezone                 string  `json:"timezone"`
	ShiftStartTime           string  `json:"shift_start_time"`
	GraceMinutes             int     `json:"grace_minutes"`
	CheckinOpenBeforeMinutes int     `json:"checkin_open_before_minutes"`
	CheckinCloseAfterMinutes int     `json:"checkin_close_after_minutes"`
	RequireCheckout          bool    `json:"require_checkout"`
	IsActive                 bool    `json:"is_active"`
	// Shifts are the outlet's shift list; populated on admin responses.
	Shifts    []Shift   `json:"shifts,omitempty"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

const outletColumns = `id, code, name, address, latitude, longitude, radius_meters, max_accuracy_meters, timezone,
	shift_start_time, grace_minutes, checkin_open_before_minutes, checkin_close_after_minutes, require_checkout,
	is_active, created_at, updated_at`

func scanOutlet(r scanner) (Outlet, error) {
	var (
		o              Outlet
		require, activ int
		created, upd   int64
	)
	if err := r.Scan(&o.ID, &o.Code, &o.Name, &o.Address, &o.Latitude, &o.Longitude, &o.RadiusMeters,
		&o.MaxAccuracyMeters, &o.Timezone, &o.ShiftStartTime, &o.GraceMinutes,
		&o.CheckinOpenBeforeMinutes, &o.CheckinCloseAfterMinutes, &require, &activ,
		&created, &upd); err != nil {
		return Outlet{}, err
	}
	o.RequireCheckout = require != 0
	o.IsActive = activ != 0
	o.CreatedAt = time.Unix(created, 0).UTC()
	o.UpdatedAt = time.Unix(upd, 0).UTC()
	return o, nil
}

// OutletInput is the admin's create/update payload. Pointers make a PATCH
// partial; omitted fields keep their current value.
type OutletInput struct {
	Code                     *string  `json:"code"`
	Name                     *string  `json:"name"`
	Address                  *string  `json:"address"`
	Latitude                 *float64 `json:"latitude"`
	Longitude                *float64 `json:"longitude"`
	RadiusMeters             *int     `json:"radius_meters"`
	MaxAccuracyMeters        *int     `json:"max_accuracy_meters"`
	Timezone                 *string  `json:"timezone"`
	ShiftStartTime           *string  `json:"shift_start_time"`
	GraceMinutes             *int     `json:"grace_minutes"`
	CheckinOpenBeforeMinutes *int     `json:"checkin_open_before_minutes"`
	CheckinCloseAfterMinutes *int     `json:"checkin_close_after_minutes"`
	RequireCheckout          *bool    `json:"require_checkout"`
	IsActive                 *bool    `json:"is_active"`
	// Shifts is honored on create only: the initial shifts for the outlet. An
	// empty or omitted list derives a default "Shift 1" from the legacy
	// single-shift fields above (so older clients keep working).
	Shifts *[]ShiftInput `json:"shifts"`
}

// DefaultOutlet is the spec's default outlet: 75 m radius, 100 m max GPS
// accuracy, an 11:00 shift in Asia/Jakarta, a 3-hour opening window and a
// 6-hour closing window.
func DefaultOutlet() Outlet {
	return Outlet{
		RadiusMeters:             75,
		MaxAccuracyMeters:        100,
		Timezone:                 "Asia/Jakarta",
		ShiftStartTime:           "11:00",
		GraceMinutes:             0,
		CheckinOpenBeforeMinutes: 180,
		CheckinCloseAfterMinutes: 360,
		RequireCheckout:          false,
		IsActive:                 true,
	}
}

func applyOutlet(in OutletInput, o Outlet) Outlet {
	if in.Code != nil {
		o.Code = strings.ToUpper(strings.TrimSpace(*in.Code))
	}
	if in.Name != nil {
		o.Name = strings.TrimSpace(*in.Name)
	}
	if in.Address != nil {
		o.Address = strings.TrimSpace(*in.Address)
	}
	if in.Latitude != nil {
		o.Latitude = *in.Latitude
	}
	if in.Longitude != nil {
		o.Longitude = *in.Longitude
	}
	if in.RadiusMeters != nil {
		o.RadiusMeters = *in.RadiusMeters
	}
	if in.MaxAccuracyMeters != nil {
		o.MaxAccuracyMeters = *in.MaxAccuracyMeters
	}
	if in.Timezone != nil {
		o.Timezone = strings.TrimSpace(*in.Timezone)
	}
	if in.ShiftStartTime != nil {
		o.ShiftStartTime = strings.TrimSpace(*in.ShiftStartTime)
	}
	if in.GraceMinutes != nil {
		o.GraceMinutes = *in.GraceMinutes
	}
	if in.CheckinOpenBeforeMinutes != nil {
		o.CheckinOpenBeforeMinutes = *in.CheckinOpenBeforeMinutes
	}
	if in.CheckinCloseAfterMinutes != nil {
		o.CheckinCloseAfterMinutes = *in.CheckinCloseAfterMinutes
	}
	if in.RequireCheckout != nil {
		o.RequireCheckout = *in.RequireCheckout
	}
	if in.IsActive != nil {
		o.IsActive = *in.IsActive
	}
	return o
}

func (s *Service) validateOutlet(o Outlet) error {
	if !outletCodeFormat.MatchString(o.Code) {
		return apiErr(400, "OUTLET_CODE_INVALID", "Outlet code must be 2-32 characters, A-Z, 0-9, - or _.")
	}
	if o.Name == "" {
		return apiErr(400, "OUTLET_NAME_REQUIRED", "Outlet name is required.")
	}
	if o.Latitude < -90 || o.Latitude > 90 || o.Longitude < -180 || o.Longitude > 180 {
		return apiErr(400, "OUTLET_COORDINATES_INVALID", "Latitude must be within -90..90 and longitude within -180..180.")
	}
	if o.RadiusMeters < 20 || o.RadiusMeters > 500 {
		return apiErr(400, "RADIUS_INVALID", "Radius must be between 20 and 500 metres.")
	}
	if o.MaxAccuracyMeters < 20 || o.MaxAccuracyMeters > 300 {
		return apiErr(400, "MAX_ACCURACY_INVALID", "Max GPS accuracy must be between 20 and 300 metres.")
	}
	if o.GraceMinutes < 0 || o.GraceMinutes > 60 {
		return apiErr(400, "GRACE_MINUTES_INVALID", "Grace minutes must be between 0 and 60.")
	}
	if o.CheckinOpenBeforeMinutes < 0 || o.CheckinOpenBeforeMinutes > 720 {
		return apiErr(400, "OPEN_BEFORE_INVALID", "Check-in open-before minutes must be between 0 and 720.")
	}
	if o.CheckinCloseAfterMinutes < 0 || o.CheckinCloseAfterMinutes > 720 {
		return apiErr(400, "CLOSE_AFTER_INVALID", "Check-in close-after minutes must be between 0 and 720.")
	}
	if _, _, _, err := ParseShiftStart(o.ShiftStartTime); err != nil {
		return apiErr(400, "SHIFT_START_INVALID", "Shift start must be HH:MM (24-hour).")
	}
	if _, err := time.LoadLocation(o.Timezone); err != nil {
		return apiErr(400, "TIMEZONE_INVALID", "Timezone must be a valid IANA name, e.g. Asia/Jakarta.")
	}
	// An overnight window is out of scope; refuse a configuration whose opening
	// or closing crosses local midnight, rather than letting it evaluate wrong.
	h, m, sec, _ := ParseShiftStart(o.ShiftStartTime)
	day := (h*3600 + m*60 + sec)
	if day-o.CheckinOpenBeforeMinutes*60 < 0 {
		return apiErr(400, "SHIFT_WINDOW_CROSSES_MIDNIGHT", "The shift window opening crosses midnight; overnight shifts are out of scope.")
	}
	if day+o.CheckinCloseAfterMinutes*60 >= 24*3600 {
		return apiErr(400, "SHIFT_WINDOW_CROSSES_MIDNIGHT", "The shift window closing crosses midnight; overnight shifts are out of scope.")
	}
	return nil
}

// ListOutlets returns every outlet.
func (s *Service) ListOutlets(ctx context.Context) ([]Outlet, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+outletColumns+` FROM outlets ORDER BY LOWER(name), id`)
	if err != nil {
		return nil, err
	}
	out := []Outlet{}
	for rows.Next() {
		o, err := scanOutlet(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		out = append(out, o)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	for i := range out {
		if err := s.attachShifts(ctx, &out[i]); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// OutletByID loads one outlet.
func (s *Service) OutletByID(ctx context.Context, id string) (Outlet, error) {
	o, err := scanOutlet(s.db.QueryRowContext(ctx, `SELECT `+outletColumns+` FROM outlets WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return Outlet{}, errOutletNotFound
	}
	return o, err
}

// defaultShiftFromLegacy derives the first shift for callers that still send
// only the old single-shift outlet fields: start = shift_start_time, end =
// start + checkin_close_after_minutes, grace = grace_minutes.
func defaultShiftFromLegacy(o Outlet) Shift {
	startMin, _ := hhmmMinutes(o.ShiftStartTime)
	endMin := startMin + o.CheckinCloseAfterMinutes
	if endMin <= startMin {
		endMin = startMin + 1
	}
	if endMin > 23*60+59 {
		endMin = 23*60 + 59
	}
	return Shift{
		Name: "Shift 1", StartTime: formatHHMM(startMin), EndTime: formatHHMM(endMin),
		GraceMinutes: o.GraceMinutes, Days: daysFromMask(allDaysMask), IsActive: true,
	}
}

// CreateOutlet validates and inserts an outlet with its initial shifts in one
// transaction. Shifts supplied in `shifts` replace the legacy default.
func (s *Service) CreateOutlet(ctx context.Context, actorID string, in OutletInput) (Outlet, error) {
	o := applyOutlet(in, DefaultOutlet())
	o.ID = newID()
	if err := s.validateOutlet(o); err != nil {
		return Outlet{}, err
	}
	specs := []Shift{}
	if in.Shifts != nil && len(*in.Shifts) > 0 {
		if len(*in.Shifts) > 12 {
			return Outlet{}, apiErr(400, "SHIFT_LIMIT", "An outlet can have at most 12 shifts.")
		}
		seen := map[string]bool{}
		for _, si := range *in.Shifts {
			sh := applyShiftInput(Shift{OutletID: o.ID, Days: daysFromMask(allDaysMask), IsActive: true}, si)
			if err := validateShift(sh, o.CheckinOpenBeforeMinutes); err != nil {
				return Outlet{}, err
			}
			key := strings.ToLower(sh.Name)
			if seen[key] {
				return Outlet{}, apiErr(409, "SHIFT_NAME_TAKEN", "Each shift needs its own name.")
			}
			seen[key] = true
			sh.ID = newID()
			specs = append(specs, sh)
		}
	} else {
		sh := defaultShiftFromLegacy(o)
		if err := validateShift(sh, o.CheckinOpenBeforeMinutes); err != nil {
			return Outlet{}, err
		}
		sh.ID = newID()
		specs = append(specs, sh)
	}
	now := s.now().Unix()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Outlet{}, err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO outlets (id, code, name, address, latitude, longitude, radius_meters, max_accuracy_meters,
			timezone, shift_start_time, grace_minutes, checkin_open_before_minutes, checkin_close_after_minutes,
			require_checkout, is_active, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		o.ID, o.Code, o.Name, o.Address, o.Latitude, o.Longitude, o.RadiusMeters, o.MaxAccuracyMeters,
		o.Timezone, o.ShiftStartTime, o.GraceMinutes, o.CheckinOpenBeforeMinutes, o.CheckinCloseAfterMinutes,
		boolInt(o.RequireCheckout), boolInt(o.IsActive), now, now); err != nil {
		if store.IsConstraint(err) {
			return Outlet{}, apiErr(409, "OUTLET_CODE_TAKEN", "An outlet with that code already exists.")
		}
		return Outlet{}, fmt.Errorf("attendance: insert outlet: %w", err)
	}
	names := make([]string, 0, len(specs))
	for _, sh := range specs {
		mask, _ := maskFromDays(sh.Days)
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO attendance_shifts (id, outlet_id, name, start_time, end_time, grace_minutes, days_mask, is_active, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			sh.ID, o.ID, sh.Name, sh.StartTime, sh.EndTime, sh.GraceMinutes, mask, boolInt(sh.IsActive), now, now); err != nil {
			if store.IsConstraint(err) {
				return Outlet{}, apiErr(409, "SHIFT_NAME_TAKEN", "Each shift needs its own name.")
			}
			return Outlet{}, fmt.Errorf("attendance: insert outlet shift: %w", err)
		}
		names = append(names, sh.Name)
	}
	if err := syncOutletLegacyShift(ctx, tx, o.ID); err != nil {
		return Outlet{}, err
	}
	if err := auditTx(ctx, tx, actorID, "outlet.create", "outlet", o.ID, map[string]any{
		"code": o.Code, "radius_meters": o.RadiusMeters, "shifts": names,
	}); err != nil {
		return Outlet{}, err
	}
	if err := tx.Commit(); err != nil {
		return Outlet{}, err
	}
	return s.outletWithShifts(ctx, o.ID)
}

// UpdateOutlet applies a partial update, re-validates the whole configuration
// and records the before/after in the audit log.
func (s *Service) UpdateOutlet(ctx context.Context, actorID, id string, in OutletInput) (Outlet, error) {
	cur, err := s.OutletByID(ctx, id)
	if err != nil {
		return Outlet{}, err
	}
	next := applyOutlet(in, cur)
	if err := s.validateOutlet(next); err != nil {
		return Outlet{}, err
	}
	now := s.now().Unix()
	result, err := s.db.ExecContext(ctx, `
		UPDATE outlets SET code = ?, name = ?, address = ?, latitude = ?, longitude = ?,
			radius_meters = ?, max_accuracy_meters = ?, timezone = ?, shift_start_time = ?, grace_minutes = ?,
			checkin_open_before_minutes = ?, checkin_close_after_minutes = ?, require_checkout = ?, is_active = ?,
			updated_at = ?
		 WHERE id = ? AND (instr(?, '_') = 0 OR NOT EXISTS (
             SELECT 1 FROM booths WHERE outlet_id = outlets.id AND revoked_at IS NULL))`,
		next.Code, next.Name, next.Address, next.Latitude, next.Longitude, next.RadiusMeters, next.MaxAccuracyMeters,
		next.Timezone, next.ShiftStartTime, next.GraceMinutes, next.CheckinOpenBeforeMinutes, next.CheckinCloseAfterMinutes,
		boolInt(next.RequireCheckout), boolInt(next.IsActive), now, id, next.Code)
	if err != nil {
		if store.IsConstraint(err) {
			return Outlet{}, apiErr(409, "OUTLET_CODE_TAKEN", "An outlet with that code already exists.")
		}
		return Outlet{}, fmt.Errorf("attendance: update outlet: %w", err)
	}
	// Frame reports use lowercase outlet slugs. Keep attendance-only codes
	// unrestricted until a booth is assigned.
	if n, _ := result.RowsAffected(); n == 0 {
		return Outlet{}, apiErr(409, "BOOTH_OUTLET_CODE", "Use a dash instead of an underscore for an outlet with an active booth.")
	}
	_ = s.audit(ctx, actorID, "outlet.update", "outlet", id, map[string]any{
		"code": next.Code, "radius_meters": next.RadiusMeters, "max_accuracy_meters": next.MaxAccuracyMeters,
		"is_active": next.IsActive, "checkin_open_before_minutes": next.CheckinOpenBeforeMinutes,
	})
	return s.outletWithShifts(ctx, id)
}

// DeleteOutlet only removes unused outlets. Assigned staff and attendance
// history must survive, even when assignments would otherwise cascade.
func (s *Service) DeleteOutlet(ctx context.Context, actorID, id string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var logged, assigned, apps, grants, rooms, booths bool
	err = tx.QueryRowContext(ctx, `SELECT
 EXISTS(SELECT 1 FROM attendance_logs WHERE outlet_id = ?1),
 EXISTS(SELECT 1 FROM attendance_outlet_assignments WHERE outlet_id = ?1)
 OR EXISTS(SELECT 1 FROM attendance_shift_staff ss JOIN attendance_shifts sh
 ON sh.id = ss.shift_id WHERE sh.outlet_id = ?1),
 EXISTS(SELECT 1 FROM outlet_apps WHERE outlet_id = ?1),
 EXISTS(SELECT 1 FROM outlet_grants WHERE outlet_id=?1),
 EXISTS(SELECT 1 FROM booking_resources WHERE outlet_id=?1),
 EXISTS(SELECT 1 FROM booths WHERE outlet_id=?1)
 FROM outlets WHERE id = ?1`, id).Scan(&logged, &assigned, &apps, &grants, &rooms, &booths)
	if errors.Is(err, sql.ErrNoRows) {
		return errOutletNotFound
	}
	if err != nil {
		return err
	}
	if apps {
		return apiErr(409, "OUTLET_HAS_APPS", "Outlet has installed apps.")
	}
	if grants {
		return apiErr(409, "OUTLET_HAS_GRANTS", "Outlet has grants.")
	}
	if rooms {
		return apiErr(409, "OUTLET_HAS_ROOMS", "Outlet has rooms.")
	}
	if booths {
		return apiErr(409, "OUTLET_HAS_BOOTHS", "Outlet has booths.")
	}
	if logged {
		return apiErr(409, "OUTLET_HAS_ATTENDANCE", "Outlet has attendance records.")
	}
	if assigned {
		return apiErr(409, "OUTLET_HAS_STAFF", "Outlet has assigned staff.")
	}
	if _, err = tx.ExecContext(ctx, `DELETE FROM outlets WHERE id = ?`, id); err != nil {
		if store.IsConstraint(err) {
			return apiErr(409, "OUTLET_IN_USE", "Outlet is still in use.")
		}
		return err
	}
	if err = auditTx(ctx, tx, actorID, "outlet.delete", "outlet", id, nil); err != nil {
		return err
	}
	return tx.Commit()
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// isAssigned reports whether the user has an active shift at the outlet.
func (s *Service) isAssigned(ctx context.Context, userID, outletID string) (bool, error) {
	var one int
	err := s.db.QueryRowContext(ctx,
		`SELECT 1 FROM attendance_shift_staff ss JOIN attendance_shifts s ON s.id = ss.shift_id
		  WHERE ss.user_id = ? AND s.outlet_id = ? AND s.is_active = 1 LIMIT 1`, userID, outletID).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

// ---- Audit ----

func (s *Service) audit(ctx context.Context, actorID, action, entityType, entityID string, metadata any) error {
	return auditTx(ctx, s.db, actorID, action, entityType, entityID, metadata)
}

type execer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

func auditTx(ctx context.Context, q execer, actorID, action, entityType, entityID string, metadata any) error {
	var meta any
	if metadata != nil {
		b, err := json.Marshal(metadata)
		if err != nil {
			return err
		}
		meta = string(b)
	}
	var actor any
	if actorID != "" {
		actor = actorID
	}
	_, err := q.ExecContext(ctx,
		`INSERT INTO attendance_audit_logs (id, actor_user_id, action, entity_type, entity_id, metadata, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?)`,
		newID(), actor, action, entityType, entityID, meta, time.Now().UTC().Unix())
	return err
}
