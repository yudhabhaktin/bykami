package booking

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"strings"
	"unicode/utf8"
)

// Admin pricing master-data writes.
//
// Every mutation runs in one transaction with its catalog_changes row; a stale
// revision is refused before anything is written, and price/unit/display
// changes need a second (confirmed) request so a manager sees old → new and any
// risky jump before it takes effect. Existing bookings keep their own snapshot.

var (
	ErrStaleCatalogRevision = errors.New("booking: catalog revision is stale")
	ErrPackageNameRequired  = errors.New("booking: package name is required")
	ErrPackageNameTooLong   = errors.New("booking: package name is too long")
	ErrPackageNameTaken     = errors.New("booking: package name already used in group")
	ErrDescriptionTooLong   = errors.New("booking: package description is too long")
	ErrPrintsOutOfRange     = errors.New("booking: prints included is out of range")
	ErrPriceTooLow          = errors.New("booking: price is too low")
	ErrPriceTooHigh         = errors.New("booking: price is too high")
	ErrDurationOutOfRange   = errors.New("booking: duration is out of range")
	ErrHeadcountOutOfRange  = errors.New("booking: headcount is out of range")
	ErrHeadcountOrder       = errors.New("booking: headcount minimum exceeds maximum")
	ErrReasonTooLong        = errors.New("booking: change reason is too long")
	ErrPriceDisplayInvalid  = errors.New("booking: price display is unknown")
	ErrPriceDisplayLocked   = errors.New("booking: shown price is locked for web packages")
	ErrOrderEdge            = errors.New("booking: package is already at the edge of its group")
)

const (
	minShownPrice = 1_000
	maxPrice      = 10_000_000
)

// PackageEdit is one manager save from /master-data. Confirm must be true
// before a price/unit/display change is applied.
type PackageEdit struct {
	Name            string
	Description     string
	PrintsIncluded  *int
	PriceIDR        int64
	PricePerPerson  bool
	PriceDisplay    string
	DurationMinutes int
	HeadcountMin    int
	HeadcountMax    int
	Reason          string
	Operator        string
	Rev             int64
	Confirm         bool
}

// PackageEditResult reports what a save would do (NeedsConfirm) or did.
type PackageEditResult struct {
	NeedsConfirm        bool
	Applied             bool
	Current             Service
	Proposed            Service
	OldLabel            string
	NewLabel            string
	PercentText         string
	Warning             bool
	PriceChanged        bool
	DetailsChanged      bool
	Details             []string
	UpcomingBookings    int
	UpcomingOutsideBand int
}

func equalIntPtr(a, b *int) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

func validatePackageEdit(current Service, edit PackageEdit) (Service, Service, []string, error) {
	proposed := current
	name := strings.TrimSpace(edit.Name)
	if name == "" {
		return Service{}, Service{}, nil, ErrPackageNameRequired
	}
	if utf8.RuneCountInString(name) > 40 {
		return Service{}, Service{}, nil, ErrPackageNameTooLong
	}
	description := strings.TrimSpace(edit.Description)
	if utf8.RuneCountInString(description) > 200 {
		return Service{}, Service{}, nil, ErrDescriptionTooLong
	}
	if edit.PrintsIncluded != nil && (*edit.PrintsIncluded < 0 || *edit.PrintsIncluded > 50) {
		return Service{}, Service{}, nil, ErrPrintsOutOfRange
	}
	if edit.DurationMinutes < 5 || edit.DurationMinutes > 480 {
		return Service{}, Service{}, nil, ErrDurationOutOfRange
	}
	if edit.HeadcountMin < 1 || edit.HeadcountMin > 50 || edit.HeadcountMax < 1 || edit.HeadcountMax > 50 {
		return Service{}, Service{}, nil, ErrHeadcountOutOfRange
	}
	if edit.HeadcountMin > edit.HeadcountMax {
		return Service{}, Service{}, nil, ErrHeadcountOrder
	}
	reason := strings.TrimSpace(edit.Reason)
	if utf8.RuneCountInString(reason) > 200 {
		return Service{}, Service{}, nil, ErrReasonTooLong
	}

	display := edit.PriceDisplay
	if current.BookingMode != ModeChat {
		if display == "" {
			display = DisplayShown
		}
		if display != DisplayShown {
			return Service{}, Service{}, nil, ErrPriceDisplayLocked
		}
	} else {
		if display == "" {
			display = current.PriceDisplay
		}
		if display != DisplayShown && display != DisplayQuote {
			return Service{}, Service{}, nil, ErrPriceDisplayInvalid
		}
	}
	if display == DisplayQuote {
		if edit.PriceIDR < 0 {
			return Service{}, Service{}, nil, ErrPriceTooLow
		}
	} else if edit.PriceIDR < minShownPrice {
		return Service{}, Service{}, nil, ErrPriceTooLow
	}
	if edit.PriceIDR > maxPrice {
		return Service{}, Service{}, nil, ErrPriceTooHigh
	}

	proposed.Name = name
	proposed.Description = description
	if edit.PrintsIncluded != nil {
		v := *edit.PrintsIncluded
		proposed.PrintsIncluded = &v
	} else {
		proposed.PrintsIncluded = nil
	}
	proposed.PriceIDR = edit.PriceIDR
	proposed.PricePerPerson = edit.PricePerPerson
	proposed.PriceDisplay = display
	proposed.DurationMinutes = edit.DurationMinutes
	proposed.HeadcountMin = edit.HeadcountMin
	proposed.HeadcountMax = edit.HeadcountMax
	if display == DisplayQuote {
		proposed.PriceStatus = PriceStatusQuote
	} else {
		proposed.PriceStatus = current.PriceStatus
		if proposed.PriceStatus == PriceStatusQuote {
			proposed.PriceStatus = PriceStatusUnverified
		}
	}

	var details []string
	if proposed.Name != current.Name {
		details = append(details, "name")
	}
	if proposed.Description != current.Description {
		details = append(details, "description")
	}
	if !equalIntPtr(proposed.PrintsIncluded, current.PrintsIncluded) {
		details = append(details, "prints_included")
	}
	if proposed.DurationMinutes != current.DurationMinutes {
		details = append(details, "duration_minutes")
	}
	if proposed.HeadcountMin != current.HeadcountMin || proposed.HeadcountMax != current.HeadcountMax {
		details = append(details, "headcount")
	}
	return current, proposed, details, nil
}

func priceChangePercent(oldPrice, newPrice int64) string {
	if oldPrice <= 0 {
		if newPrice <= 0 {
			return "0%"
		}
		return "baru (+100%)"
	}
	p := int(math.Round(float64(newPrice-oldPrice) * 100 / float64(oldPrice)))
	if p > 0 {
		return fmt.Sprintf("+%d%%", p)
	}
	return fmt.Sprintf("%d%%", p)
}

func priceChangeNeedsWarning(oldPrice, newPrice int64, display string) bool {
	if newPrice > 0 && newPrice < 5_000 {
		return true
	}
	if display == DisplayQuote && newPrice == 0 {
		return false
	}
	if oldPrice <= 0 {
		return newPrice > 0
	}
	diff := newPrice - oldPrice
	if diff < 0 {
		diff = -diff
	}
	return diff*100 > oldPrice*50
}

func (d *Desk) maxCatalogChanges(ctx context.Context, q rowQuerier) (int64, error) {
	var rev int64
	if err := q.QueryRowContext(ctx, `SELECT COALESCE(MAX(id), 0) FROM catalog_changes`).Scan(&rev); err != nil {
		return 0, fmt.Errorf("booking: catalog revision: %w", err)
	}
	return rev, nil
}

func insertCatalogChange(ctx context.Context, tx *sql.Tx, at int64, operator, packageID, serviceID, kind, beforeJSON, afterJSON, reason string) error {
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO catalog_changes
		   (at, operator, package_id, service_id, kind, before_json, after_json, reason)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		at, operator, packageID, serviceID, kind, beforeJSON, afterJSON, reason); err != nil {
		return fmt.Errorf("booking: catalog change: %w", err)
	}
	return nil
}

func (d *Desk) upcomingForService(ctx context.Context, q rowQuerier, serviceID string, minHeads, maxHeads int, from int64) (int, int, error) {
	var total, outside int
	err := q.QueryRowContext(ctx,
		`SELECT COUNT(*), COALESCE(SUM(CASE WHEN headcount < ? OR headcount > ? THEN 1 ELSE 0 END), 0)
		 FROM bookings
		 WHERE service_id = ? AND status = 'confirmed' AND starts_at >= ?`,
		minHeads, maxHeads, serviceID, from).Scan(&total, &outside)
	if err != nil {
		return 0, 0, fmt.Errorf("booking: upcoming bookings: %w", err)
	}
	return total, outside, nil
}

// EditPackage validates and either previews a price change or applies the
// whole edit atomically. A preview performs no write at all.
func (d *Desk) EditPackage(ctx context.Context, serviceID string, edit PackageEdit) (PackageEditResult, error) {
	operator := strings.TrimSpace(edit.Operator)
	if operator == "" {
		operator = "unknown"
	}
	reason := strings.TrimSpace(edit.Reason)
	if utf8.RuneCountInString(reason) > 200 {
		return PackageEditResult{}, ErrReasonTooLong
	}

	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return PackageEditResult{}, fmt.Errorf("booking: begin: %w", err)
	}
	defer tx.Rollback()

	rev, err := d.maxCatalogChanges(ctx, tx)
	if err != nil {
		return PackageEditResult{}, err
	}
	if edit.Rev != rev {
		return PackageEditResult{}, ErrStaleCatalogRevision
	}
	current, err := serviceByID(ctx, tx, serviceID)
	if err != nil {
		return PackageEditResult{}, err
	}
	current, proposed, details, err := validatePackageEdit(current, edit)
	if err != nil {
		return PackageEditResult{}, err
	}

	var duplicate int
	if err := tx.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM catalog_packages
		 WHERE group_id = ? AND lower(name) = lower(?) AND id <> ?`,
		current.GroupID, proposed.Name, current.PackageID).Scan(&duplicate); err != nil {
		return PackageEditResult{}, fmt.Errorf("booking: package name check: %w", err)
	}
	if duplicate > 0 {
		return PackageEditResult{}, ErrPackageNameTaken
	}

	now := d.now().UTC().Unix()
	upcoming, outside, err := d.upcomingForService(ctx, tx, serviceID,
		proposed.HeadcountMin, proposed.HeadcountMax, now)
	if err != nil {
		return PackageEditResult{}, err
	}

	priceChanged := proposed.PriceIDR != current.PriceIDR ||
		proposed.PricePerPerson != current.PricePerPerson ||
		proposed.PriceDisplay != current.PriceDisplay
	detailsChanged := len(details) > 0

	result := PackageEditResult{
		Current:             current,
		Proposed:            proposed,
		OldLabel:            pricingConfirmLabel(current),
		NewLabel:            pricingConfirmLabel(proposed),
		PercentText:         priceChangePercent(current.PriceIDR, proposed.PriceIDR),
		Warning:             priceChangeNeedsWarning(current.PriceIDR, proposed.PriceIDR, proposed.PriceDisplay),
		PriceChanged:        priceChanged,
		DetailsChanged:      detailsChanged,
		Details:             details,
		UpcomingBookings:    upcoming,
		UpcomingOutsideBand: outside,
	}

	if priceChanged && !edit.Confirm {
		result.NeedsConfirm = true
		return result, nil
	}

	beforeJSON, err := marshalState(current.state())
	if err != nil {
		return PackageEditResult{}, err
	}
	afterJSON, err := marshalState(proposed.state())
	if err != nil {
		return PackageEditResult{}, err
	}

	if detailsChanged {
		var prints any
		if proposed.PrintsIncluded != nil {
			prints = *proposed.PrintsIncluded
		}
		if _, err := tx.ExecContext(ctx,
			`UPDATE catalog_packages
			    SET name = ?, description = ?, prints_included = ?, updated_at = ?
			  WHERE id = ?`,
			proposed.Name, proposed.Description, prints, now, current.PackageID); err != nil {
			return PackageEditResult{}, fmt.Errorf("booking: update package: %w", err)
		}
	}

	headcountChanged := proposed.HeadcountMin != current.HeadcountMin ||
		proposed.HeadcountMax != current.HeadcountMax
	offerChanged := priceChanged ||
		proposed.DurationMinutes != current.DurationMinutes ||
		headcountChanged
	if offerChanged {
		perPerson := 0
		if proposed.PricePerPerson {
			perPerson = 1
		}
		if _, err := tx.ExecContext(ctx,
			`UPDATE booking_services
			    SET price_idr = ?, price_per_person = ?, price_display = ?,
			        duration_minutes = ?, headcount_min = ?, headcount_max = ?
			  WHERE id = ?`,
			proposed.PriceIDR, perPerson, proposed.PriceDisplay,
			proposed.DurationMinutes, proposed.HeadcountMin, proposed.HeadcountMax,
			current.ID); err != nil {
			return PackageEditResult{}, fmt.Errorf("booking: update offer: %w", err)
		}
	}

	// Two log rows when both changed: details first, then price, so the latest
	// row for a save that includes a price is the price (verification) row.
	if detailsChanged {
		if err := insertCatalogChange(ctx, tx, now, operator, current.PackageID, current.ID,
			"details", beforeJSON, afterJSON, reason); err != nil {
			return PackageEditResult{}, err
		}
	}
	if priceChanged {
		if err := insertCatalogChange(ctx, tx, now, operator, current.PackageID, current.ID,
			"price", beforeJSON, afterJSON, reason); err != nil {
			return PackageEditResult{}, err
		}
	}
	if !detailsChanged && !priceChanged {
		// Saving an untouched form is the manager's confirmation of the
		// current price; it marks the offer verified without changing values.
		if err := insertCatalogChange(ctx, tx, now, operator, current.PackageID, current.ID,
			"confirm", beforeJSON, afterJSON, reason); err != nil {
			return PackageEditResult{}, err
		}
	}

	if err := tx.Commit(); err != nil {
		return PackageEditResult{}, fmt.Errorf("booking: commit: %w", err)
	}
	result.Applied = true
	return result, nil
}

func pricingConfirmLabel(s Service) string {
	if s.PriceDisplay == DisplayQuote {
		return fmt.Sprintf("Tanya harga (acuan internal %s)", FormatRupiah(s.PriceIDR))
	}
	return s.PriceLabel()
}

// ConfirmPrice marks an untouched price as owner-confirmed without changing it.
func (d *Desk) ConfirmPrice(ctx context.Context, serviceID, operator string, rev int64, reason string) error {
	operator = strings.TrimSpace(operator)
	if operator == "" {
		operator = "unknown"
	}
	reason = strings.TrimSpace(reason)
	if utf8.RuneCountInString(reason) > 200 {
		return ErrReasonTooLong
	}
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("booking: begin: %w", err)
	}
	defer tx.Rollback()
	currentRev, err := d.maxCatalogChanges(ctx, tx)
	if err != nil {
		return err
	}
	if rev != currentRev {
		return ErrStaleCatalogRevision
	}
	current, err := serviceByID(ctx, tx, serviceID)
	if err != nil {
		return err
	}
	state, err := marshalState(current.state())
	if err != nil {
		return err
	}
	if err := insertCatalogChange(ctx, tx, d.now().UTC().Unix(), operator,
		current.PackageID, current.ID, "confirm", state, state, reason); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("booking: commit: %w", err)
	}
	return nil
}

// SetPackageActive deactivates or reactivates an offer without deleting it.
func (d *Desk) SetPackageActive(ctx context.Context, serviceID, operator string, rev int64, active bool, reason string) error {
	operator = strings.TrimSpace(operator)
	if operator == "" {
		operator = "unknown"
	}
	reason = strings.TrimSpace(reason)
	if utf8.RuneCountInString(reason) > 200 {
		return ErrReasonTooLong
	}
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("booking: begin: %w", err)
	}
	defer tx.Rollback()
	currentRev, err := d.maxCatalogChanges(ctx, tx)
	if err != nil {
		return err
	}
	if rev != currentRev {
		return ErrStaleCatalogRevision
	}
	current, err := serviceByID(ctx, tx, serviceID)
	if err != nil {
		return err
	}
	if current.Active == active {
		return nil
	}
	proposed := current
	proposed.Active = active
	v := 0
	if active {
		v = 1
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE booking_services SET active = ? WHERE id = ?`, v, current.ID); err != nil {
		return fmt.Errorf("booking: update active: %w", err)
	}
	beforeJSON, err := marshalState(current.state())
	if err != nil {
		return err
	}
	afterJSON, err := marshalState(proposed.state())
	if err != nil {
		return err
	}
	if err := insertCatalogChange(ctx, tx, d.now().UTC().Unix(), operator,
		current.PackageID, current.ID, "active", beforeJSON, afterJSON, reason); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("booking: commit: %w", err)
	}
	return nil
}

// MovePackage swaps a package one position up or down within its catalogue
// group and renumbers the group's order_index contiguously.
func (d *Desk) MovePackage(ctx context.Context, serviceID, operator string, rev int64, up bool, reason string) error {
	operator = strings.TrimSpace(operator)
	if operator == "" {
		operator = "unknown"
	}
	reason = strings.TrimSpace(reason)
	if utf8.RuneCountInString(reason) > 200 {
		return ErrReasonTooLong
	}
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("booking: begin: %w", err)
	}
	defer tx.Rollback()
	currentRev, err := d.maxCatalogChanges(ctx, tx)
	if err != nil {
		return err
	}
	if rev != currentRev {
		return ErrStaleCatalogRevision
	}
	current, err := serviceByID(ctx, tx, serviceID)
	if err != nil {
		return err
	}
	rows, err := tx.QueryContext(ctx,
		`SELECT id FROM catalog_packages WHERE group_id = ? ORDER BY order_index, id`,
		current.GroupID)
	if err != nil {
		return fmt.Errorf("booking: package order: %w", err)
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return fmt.Errorf("booking: package order: %w", err)
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return fmt.Errorf("booking: package order: %w", err)
	}
	rows.Close()
	pos := -1
	for i, id := range ids {
		if id == current.PackageID {
			pos = i
			break
		}
	}
	if pos < 0 {
		return ErrPackageNotFound
	}
	target := pos - 1
	if !up {
		target = pos + 1
	}
	if target < 0 || target >= len(ids) {
		return ErrOrderEdge
	}
	ids[pos], ids[target] = ids[target], ids[pos]
	now := d.now().UTC().Unix()
	for i, id := range ids {
		if _, err := tx.ExecContext(ctx,
			`UPDATE catalog_packages SET order_index = ?, updated_at = ? WHERE id = ?`,
			i, now, id); err != nil {
			return fmt.Errorf("booking: reorder package: %w", err)
		}
	}
	proposed := current
	proposed.OrderIndex = target
	beforeJSON, err := marshalState(current.state())
	if err != nil {
		return err
	}
	afterJSON, err := marshalState(proposed.state())
	if err != nil {
		return err
	}
	if err := insertCatalogChange(ctx, tx, now, operator,
		current.PackageID, current.ID, "order", beforeJSON, afterJSON, reason); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("booking: commit: %w", err)
	}
	return nil
}
