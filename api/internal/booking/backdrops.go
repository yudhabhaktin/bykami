package booking

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"
)

// Backdrop admin and the console's master-data page.
//
// The catalogue and the per-package order are facts about the studio, not
// constants in a seed file. These methods are the only write path: they keep
// names unique (case-insensitively, including withdrawn rows), generate a slug
// once and never change it, never delete a wall, and renumber a package's
// order_index inside one transaction so a moved option cannot leave a gap.
const maxBackdropsPerPackage = 12

var (
	ErrBackdropNameRequired   = errors.New("booking: backdrop name is required")
	ErrBackdropNameTooLong    = errors.New("booking: backdrop name is too long")
	ErrBackdropNotFound       = errors.New("booking: backdrop not found")
	ErrBackdropInactive       = errors.New("booking: backdrop is inactive")
	ErrPackageNotFound        = errors.New("booking: package not found")
	ErrPackageBackdropLimit   = errors.New("booking: package has too many backdrops")
	ErrPackageBackdropExists  = errors.New("booking: package already offers that backdrop")
	ErrPackageBackdropMissing = errors.New("booking: package does not offer that backdrop")
	ErrPackageBackdropEdge    = errors.New("booking: backdrop is already at the edge")
)

// BackdropNameConflictError reports which row already owns a name. The console
// turns this into a message naming the inactive backdrop when that is the one
// blocking the add/rename, instead of just saying "duplicate".
type BackdropNameConflictError struct {
	ID     string
	Name   string
	Active bool
}

func (e *BackdropNameConflictError) Error() string {
	return fmt.Sprintf("booking: backdrop name %q is already used by %s", e.Name, e.ID)
}

// BackdropAdmin is one row of the master-data catalogue.
type BackdropAdmin struct {
	ID           string
	Name         string
	Active       bool
	PackageCount int
	BookingCount int
}

// PackageBackdropConfig is one assigned backdrop, including inactive walls so
// the console can show them as hidden instead of silently dropping them.
type PackageBackdropConfig struct {
	ID     string
	Name   string
	Active bool
}

// BackdropPackageConfig is a bookable package and its ordered picker options.
type BackdropPackageConfig struct {
	ID          string
	Name        string
	ServiceLine string
	BookingMode string
	Backdrops   []PackageBackdropConfig
}

// BackdropMaster is everything the master-data page needs in one read.
type BackdropMaster struct {
	Backdrops []BackdropAdmin
	Packages  []BackdropPackageConfig
}

func cleanBackdropName(raw string) (string, error) {
	name := strings.TrimSpace(raw)
	if name == "" {
		return "", ErrBackdropNameRequired
	}
	if utf8.RuneCountInString(name) > 40 {
		return "", ErrBackdropNameTooLong
	}
	return name, nil
}

// backdropSlug makes an id that satisfies booking_backdrops_id_is_a_slug:
// lower-case ASCII letters/digits separated by single hyphens.
func backdropSlug(name string) string {
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(name) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			if dash && b.Len() > 0 {
				b.WriteByte('-')
			}
			dash = false
			b.WriteRune(r)
		default:
			dash = true
		}
	}
	slug := strings.Trim(b.String(), "-")
	if len(slug) > 32 {
		slug = strings.TrimRight(slug[:32], "-")
	}
	if slug == "" {
		slug = "background"
	}
	return slug
}

// BackdropMaster reads the whole catalogue, usage counts and per-package order.
// Two queries only, because the store pool has a single connection and issuing
// a per-package query while another result set is open would deadlock it.
func (d *Desk) BackdropMaster(ctx context.Context) (BackdropMaster, error) {
	catalog, err := d.db.QueryContext(ctx,
		`SELECT b.id, b.name, b.active,
		        (SELECT COUNT(*) FROM booking_service_backdrops sb WHERE sb.backdrop_id = b.id),
		        (SELECT COUNT(*) FROM bookings bk WHERE bk.backdrop_id = b.id)
		 FROM booking_backdrops b
		 ORDER BY b.active DESC, b.name COLLATE NOCASE, b.id`)
	if err != nil {
		return BackdropMaster{}, fmt.Errorf("booking: backdrop catalogue: %w", err)
	}
	var out BackdropMaster
	for catalog.Next() {
		var row BackdropAdmin
		var active int
		if err := catalog.Scan(&row.ID, &row.Name, &active, &row.PackageCount, &row.BookingCount); err != nil {
			catalog.Close()
			return BackdropMaster{}, fmt.Errorf("booking: backdrop catalogue: %w", err)
		}
		row.Active = active != 0
		out.Backdrops = append(out.Backdrops, row)
	}
	if err := catalog.Err(); err != nil {
		catalog.Close()
		return BackdropMaster{}, fmt.Errorf("booking: backdrop catalogue: %w", err)
	}
	catalog.Close()

	rows, err := d.db.QueryContext(ctx,
		`SELECT s.id, p.name, s.service_line, s.booking_mode
		 FROM booking_services s
		 JOIN catalog_packages p ON p.id = s.package_id
		 JOIN catalog_groups g ON g.id = p.group_id
		 LEFT JOIN catalog_groups pg ON pg.id = g.parent_id
		 JOIN booking_resources r ON r.id = s.resource_id
		 WHERE s.active = 1 AND r.active = 1 AND s.booking_mode = 'web'
		 ORDER BY COALESCE(pg.order_index, g.order_index),
		          CASE WHEN pg.id IS NULL THEN 0 ELSE 1 END,
		          g.order_index, p.order_index, p.id`)
	if err != nil {
		return BackdropMaster{}, fmt.Errorf("booking: backdrop packages: %w", err)
	}
	index := map[string]int{}
	for rows.Next() {
		var p BackdropPackageConfig
		if err := rows.Scan(&p.ID, &p.Name, &p.ServiceLine, &p.BookingMode); err != nil {
			rows.Close()
			return BackdropMaster{}, fmt.Errorf("booking: backdrop packages: %w", err)
		}
		index[p.ID] = len(out.Packages)
		out.Packages = append(out.Packages, p)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return BackdropMaster{}, fmt.Errorf("booking: backdrop packages: %w", err)
	}
	rows.Close()

	assigned, err := d.db.QueryContext(ctx,
		`SELECT sb.service_id, k.id, k.name, k.active
		 FROM booking_service_backdrops sb
		 JOIN booking_backdrops k ON k.id = sb.backdrop_id
		 JOIN booking_services s ON s.id = sb.service_id
		 WHERE s.active = 1
		 ORDER BY sb.service_id, sb.order_index, k.id`)
	if err != nil {
		return BackdropMaster{}, fmt.Errorf("booking: backdrop assignments: %w", err)
	}
	defer assigned.Close()
	for assigned.Next() {
		var service, id, name string
		var active int
		if err := assigned.Scan(&service, &id, &name, &active); err != nil {
			return BackdropMaster{}, fmt.Errorf("booking: backdrop assignments: %w", err)
		}
		if i, ok := index[service]; ok {
			out.Packages[i].Backdrops = append(out.Packages[i].Backdrops, PackageBackdropConfig{ID: id, Name: name, Active: active != 0})
		}
	}
	if err := assigned.Err(); err != nil {
		return BackdropMaster{}, fmt.Errorf("booking: backdrop assignments: %w", err)
	}
	return out, nil
}

// AddBackdrop creates a new active backdrop. The id is generated once from the
// name and stays stable even if the display name is later changed.
func (d *Desk) AddBackdrop(ctx context.Context, rawName string) (BackdropAdmin, error) {
	name, err := cleanBackdropName(rawName)
	if err != nil {
		return BackdropAdmin{}, err
	}
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return BackdropAdmin{}, fmt.Errorf("booking: begin: %w", err)
	}
	defer tx.Rollback()

	var existing BackdropAdmin
	var active int
	err = tx.QueryRowContext(ctx,
		`SELECT id, name, active FROM booking_backdrops WHERE lower(name) = lower(?) LIMIT 1`, name,
	).Scan(&existing.ID, &existing.Name, &active)
	if err == nil {
		existing.Active = active != 0
		return BackdropAdmin{}, &BackdropNameConflictError{ID: existing.ID, Name: existing.Name, Active: existing.Active}
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return BackdropAdmin{}, fmt.Errorf("booking: backdrop name: %w", err)
	}

	base := backdropSlug(name)
	id := base
	for suffix := 2; ; suffix++ {
		var taken int
		if err := tx.QueryRowContext(ctx,
			`SELECT COUNT(*) FROM booking_backdrops WHERE id = ?`, id).Scan(&taken); err != nil {
			return BackdropAdmin{}, fmt.Errorf("booking: backdrop slug: %w", err)
		}
		if taken == 0 {
			break
		}
		stem := base
		if len(stem) > 27 {
			stem = strings.TrimRight(stem[:27], "-")
		}
		id = fmt.Sprintf("%s-%d", stem, suffix)
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO booking_backdrops (id, name, active, created_at) VALUES (?, ?, 1, ?)`,
		id, name, d.now().UTC().Unix()); err != nil {
		return BackdropAdmin{}, fmt.Errorf("booking: add backdrop: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return BackdropAdmin{}, fmt.Errorf("booking: commit: %w", err)
	}
	return BackdropAdmin{ID: id, Name: name, Active: true}, nil
}

// RenameBackdrop changes the display name, leaving the slug untouched. Existing
// bookings join through the slug and therefore show the new name immediately.
func (d *Desk) RenameBackdrop(ctx context.Context, id, rawName string) error {
	name, err := cleanBackdropName(rawName)
	if err != nil {
		return err
	}
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("booking: begin: %w", err)
	}
	defer tx.Rollback()

	var exists int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM booking_backdrops WHERE id = ?`, id).Scan(&exists); err != nil {
		return fmt.Errorf("booking: backdrop: %w", err)
	}
	if exists == 0 {
		return ErrBackdropNotFound
	}
	var other BackdropAdmin
	var active int
	err = tx.QueryRowContext(ctx,
		`SELECT id, name, active FROM booking_backdrops WHERE lower(name) = lower(?) AND id <> ? LIMIT 1`, name, id,
	).Scan(&other.ID, &other.Name, &active)
	if err == nil {
		other.Active = active != 0
		return &BackdropNameConflictError{ID: other.ID, Name: other.Name, Active: other.Active}
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("booking: backdrop name: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE booking_backdrops SET name = ? WHERE id = ?`, name, id); err != nil {
		return fmt.Errorf("booking: rename backdrop: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("booking: commit: %w", err)
	}
	return nil
}

// SetBackdropActive withdraws or restores a wall without deleting its history.
func (d *Desk) SetBackdropActive(ctx context.Context, id string, active bool) error {
	v := 0
	if active {
		v = 1
	}
	res, err := d.db.ExecContext(ctx, `UPDATE booking_backdrops SET active = ? WHERE id = ?`, v, id)
	if err != nil {
		return fmt.Errorf("booking: backdrop active: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("booking: backdrop active: %w", err)
	}
	if n == 0 {
		return ErrBackdropNotFound
	}
	return nil
}

func (d *Desk) packageExists(ctx context.Context, tx *sql.Tx, serviceID string) error {
	var mode string
	err := tx.QueryRowContext(ctx,
		`SELECT booking_mode FROM booking_services WHERE id = ? AND active = 1`, serviceID).Scan(&mode)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrPackageNotFound
	}
	if err != nil {
		return fmt.Errorf("booking: package: %w", err)
	}
	if mode != ModeWeb {
		return ErrPackageNotFound
	}
	return nil
}

// renumberPackageBackdrops rewrites order_index as 0..n-1 in the current order.
func renumberPackageBackdrops(ctx context.Context, tx *sql.Tx, serviceID string) error {
	rows, err := tx.QueryContext(ctx,
		`SELECT backdrop_id FROM booking_service_backdrops WHERE service_id = ? ORDER BY order_index, backdrop_id`,
		serviceID)
	if err != nil {
		return fmt.Errorf("booking: reorder backdrops: %w", err)
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return fmt.Errorf("booking: reorder backdrops: %w", err)
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return fmt.Errorf("booking: reorder backdrops: %w", err)
	}
	rows.Close()
	for i, id := range ids {
		if _, err := tx.ExecContext(ctx,
			`UPDATE booking_service_backdrops SET order_index = ? WHERE service_id = ? AND backdrop_id = ?`,
			i, serviceID, id); err != nil {
			return fmt.Errorf("booking: reorder backdrops: %w", err)
		}
	}
	return nil
}

// AddPackageBackdrop appends an active wall to a package's dropdown.
func (d *Desk) AddPackageBackdrop(ctx context.Context, serviceID, backdropID string) error {
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("booking: begin: %w", err)
	}
	defer tx.Rollback()
	if err := d.packageExists(ctx, tx, serviceID); err != nil {
		return err
	}
	var active int
	err = tx.QueryRowContext(ctx, `SELECT active FROM booking_backdrops WHERE id = ?`, backdropID).Scan(&active)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrBackdropNotFound
	}
	if err != nil {
		return fmt.Errorf("booking: backdrop: %w", err)
	}
	if active == 0 {
		return ErrBackdropInactive
	}
	var exists int
	if err := tx.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM booking_service_backdrops WHERE service_id = ? AND backdrop_id = ?`,
		serviceID, backdropID).Scan(&exists); err != nil {
		return fmt.Errorf("booking: package backdrop: %w", err)
	}
	if exists > 0 {
		return ErrPackageBackdropExists
	}
	var count int
	if err := tx.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM booking_service_backdrops WHERE service_id = ?`, serviceID).Scan(&count); err != nil {
		return fmt.Errorf("booking: package backdrop count: %w", err)
	}
	if count >= maxBackdropsPerPackage {
		return ErrPackageBackdropLimit
	}
	var next int
	if err := tx.QueryRowContext(ctx,
		`SELECT COALESCE(MAX(order_index) + 1, 0) FROM booking_service_backdrops WHERE service_id = ?`, serviceID).Scan(&next); err != nil {
		return fmt.Errorf("booking: package backdrop order: %w", err)
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO booking_service_backdrops (service_id, backdrop_id, order_index) VALUES (?, ?, ?)`,
		serviceID, backdropID, next); err != nil {
		return fmt.Errorf("booking: add package backdrop: %w", err)
	}
	if err := renumberPackageBackdrops(ctx, tx, serviceID); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("booking: commit: %w", err)
	}
	return nil
}

// RemovePackageBackdrop takes a wall out of one package's dropdown. Historical
// bookings keep pointing at the backdrop row, so they stay readable.
func (d *Desk) RemovePackageBackdrop(ctx context.Context, serviceID, backdropID string) error {
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("booking: begin: %w", err)
	}
	defer tx.Rollback()
	if err := d.packageExists(ctx, tx, serviceID); err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx,
		`DELETE FROM booking_service_backdrops WHERE service_id = ? AND backdrop_id = ?`, serviceID, backdropID)
	if err != nil {
		return fmt.Errorf("booking: remove package backdrop: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("booking: remove package backdrop: %w", err)
	}
	if n == 0 {
		return ErrPackageBackdropMissing
	}
	if err := renumberPackageBackdrops(ctx, tx, serviceID); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("booking: commit: %w", err)
	}
	return nil
}

// MovePackageBackdrop swaps a wall one position up or down in its package.
func (d *Desk) MovePackageBackdrop(ctx context.Context, serviceID, backdropID string, up bool) error {
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("booking: begin: %w", err)
	}
	defer tx.Rollback()
	if err := d.packageExists(ctx, tx, serviceID); err != nil {
		return err
	}
	rows, err := tx.QueryContext(ctx,
		`SELECT backdrop_id FROM booking_service_backdrops WHERE service_id = ? ORDER BY order_index, backdrop_id`,
		serviceID)
	if err != nil {
		return fmt.Errorf("booking: move backdrop: %w", err)
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return fmt.Errorf("booking: move backdrop: %w", err)
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return fmt.Errorf("booking: move backdrop: %w", err)
	}
	rows.Close()
	pos := -1
	for i, id := range ids {
		if id == backdropID {
			pos = i
			break
		}
	}
	if pos < 0 {
		return ErrPackageBackdropMissing
	}
	target := pos - 1
	if !up {
		target = pos + 1
	}
	if target < 0 || target >= len(ids) {
		return ErrPackageBackdropEdge
	}
	ids[pos], ids[target] = ids[target], ids[pos]
	for i, id := range ids {
		if _, err := tx.ExecContext(ctx,
			`UPDATE booking_service_backdrops SET order_index = ? WHERE service_id = ? AND backdrop_id = ?`,
			i, serviceID, id); err != nil {
			return fmt.Errorf("booking: move backdrop: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("booking: commit: %w", err)
	}
	return nil
}
