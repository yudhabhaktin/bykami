package attendance

import (
	"context"
	"time"
)

// OutletApp exposes only installation metadata to the console.
type OutletApp struct {
	App, UpdatedBy string
	Enabled        bool
	UpdatedAt      time.Time
}

func (s *Service) OutletApps(ctx context.Context, id string) ([]OutletApp, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT app,enabled,updated_at,updated_by FROM outlet_apps WHERE outlet_id=? ORDER BY app", id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var apps []OutletApp
	for rows.Next() {
		var a OutletApp
		var updated int64
		if err := rows.Scan(&a.App, &a.Enabled, &updated, &a.UpdatedBy); err != nil {
			return nil, err
		}
		a.UpdatedAt = time.Unix(updated, 0).UTC()
		apps = append(apps, a)
	}
	return apps, rows.Err()
}

type OutletUsage struct {
	Staff, Rooms, Grants int
	FirstDate            string
}

// OutletUsage counts each person once across legacy and shift assignments.
func (s *Service) OutletUsage(ctx context.Context) (map[string]OutletUsage, error) {
	rows, err := s.db.QueryContext(ctx, `
 WITH assigned AS (
 SELECT outlet_id,user_id FROM attendance_outlet_assignments
 UNION SELECT sh.outlet_id,ss.user_id FROM attendance_shift_staff ss JOIN attendance_shifts sh ON sh.id=ss.shift_id
 ), history AS (
 SELECT outlet_id,MIN(attendance_date) first_date FROM attendance_logs GROUP BY outlet_id
 )
 SELECT o.id,COUNT(a.user_id),COALESCE(h.first_date,''),
 (SELECT COUNT(*) FROM booking_resources r WHERE r.outlet_id=o.id),
 (SELECT COUNT(*) FROM outlet_grants g WHERE g.outlet_id=o.id)
 FROM outlets o
 LEFT JOIN assigned a ON a.outlet_id=o.id LEFT JOIN history h ON h.outlet_id=o.id GROUP BY o.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	usage := make(map[string]OutletUsage)
	for rows.Next() {
		var id string
		var u OutletUsage
		if err := rows.Scan(&id, &u.Staff, &u.FirstDate, &u.Rooms, &u.Grants); err != nil {
			return nil, err
		}
		usage[id] = u
	}
	return usage, rows.Err()
}
