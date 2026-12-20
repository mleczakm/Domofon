package store

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"
)

// JobPush is a job that sends the Web Push message of a notification (ref = notification id).
const JobPush = "push"

// MaxPushDevices is how many devices one account may register.
const MaxPushDevices = 10

// MaxPushFailures is how many failures in a row switch a device off.
const MaxPushFailures = 5

// PushDevice is a browser profile that agreed to notifications.
type PushDevice struct {
	ID         int64
	Endpoint   string
	P256dh     string
	Auth       string
	UserAgent  string
	CreatedAt  time.Time
	LastOKAt   time.Time
	FailCount  int
	DisabledAt time.Time
}

// Active reports whether messages are still sent to the device.
func (d PushDevice) Active() bool { return d.DisabledAt.IsZero() }

// ErrTooManyDevices is returned when an account has registered the most devices it may.
var ErrTooManyDevices = errors.New("too many push devices")

// SavePush registers a device. The same endpoint again updates the row; an endpoint that belonged to another
// account moves to this one (the browser profile now belongs to the person who is signed in there).
func (s *Store) SavePush(ctx context.Context, userID int64, endpoint, p256dh, auth, userAgent string) (PushDevice, error) {
	userAgent = strings.TrimSpace(userAgent)
	if r := []rune(userAgent); len(r) > 200 {
		userAgent = string(r[:200])
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return PushDevice{}, err
	}
	defer func() { _ = tx.Rollback() }()
	var owner int64
	err = tx.QueryRowContext(ctx, `SELECT user_id FROM push_subscriptions WHERE endpoint = ?`, endpoint).Scan(&owner)
	switch {
	case err == nil:
		if _, err := tx.ExecContext(ctx, `UPDATE push_subscriptions SET user_id = ?, p256dh = ?, auth = ?, user_agent = ?, fail_count = 0, disabled_at = NULL WHERE endpoint = ?`,
			userID, p256dh, auth, userAgent, endpoint); err != nil {
			return PushDevice{}, err
		}
	default:
		var n int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM push_subscriptions WHERE user_id = ?`, userID).Scan(&n); err != nil {
			return PushDevice{}, err
		}
		if n >= MaxPushDevices {
			return PushDevice{}, ErrTooManyDevices
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO push_subscriptions (user_id, endpoint, p256dh, auth, user_agent, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
			userID, endpoint, p256dh, auth, userAgent, s.ts()); err != nil {
			return PushDevice{}, err
		}
	}
	if err := tx.Commit(); err != nil {
		return PushDevice{}, err
	}
	return s.pushByEndpoint(ctx, endpoint)
}

const pushCols = `id, endpoint, p256dh, auth, user_agent, created_at, COALESCE(last_ok_at, ''), fail_count, COALESCE(disabled_at, '')`

func scanPush(r interface{ Scan(...any) error }) (PushDevice, error) {
	var d PushDevice
	var created, ok, off string
	err := r.Scan(&d.ID, &d.Endpoint, &d.P256dh, &d.Auth, &d.UserAgent, &created, &ok, &d.FailCount, &off)
	d.CreatedAt = ParseTime(created)
	if ok != "" {
		d.LastOKAt = ParseTime(ok)
	}
	if off != "" {
		d.DisabledAt = ParseTime(off)
	}
	return d, err
}

func (s *Store) pushByEndpoint(ctx context.Context, endpoint string) (PushDevice, error) {
	d, err := scanPush(s.DB.QueryRowContext(ctx, `SELECT `+pushCols+` FROM push_subscriptions WHERE endpoint = ?`, endpoint))
	return d, notFound(err)
}

// PushDevices lists the devices of an account (disabled ones too, so the person sees them and can remove them).
func (s *Store) PushDevices(ctx context.Context, userID int64) ([]PushDevice, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT `+pushCols+` FROM push_subscriptions WHERE user_id = ? ORDER BY id`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []PushDevice
	for rows.Next() {
		d, err := scanPush(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// DeletePush removes a device of the account, by endpoint or by id.
func (s *Store) DeletePush(ctx context.Context, userID int64, endpointOrID string) (bool, error) {
	var res interface{ RowsAffected() (int64, error) }
	var err error
	if id, perr := strconv.ParseInt(endpointOrID, 10, 64); perr == nil {
		res, err = s.DB.ExecContext(ctx, `DELETE FROM push_subscriptions WHERE id = ? AND user_id = ?`, id, userID)
	} else {
		res, err = s.DB.ExecContext(ctx, `DELETE FROM push_subscriptions WHERE endpoint = ? AND user_id = ?`, endpointOrID, userID)
	}
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// PushDelivered records a successful delivery.
func (s *Store) PushDelivered(ctx context.Context, id int64) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE push_subscriptions SET last_ok_at = ?, fail_count = 0 WHERE id = ?`, s.ts(), id)
	return err
}

// PushFailed counts a failure; after MaxPushFailures in a row the device is switched off. gone means the push
// service no longer knows the subscription, so it is deleted at once.
func (s *Store) PushFailed(ctx context.Context, id int64, gone bool) error {
	if gone {
		_, err := s.DB.ExecContext(ctx, `DELETE FROM push_subscriptions WHERE id = ?`, id)
		return err
	}
	_, err := s.DB.ExecContext(ctx, `UPDATE push_subscriptions SET fail_count = fail_count + 1,
		disabled_at = CASE WHEN fail_count + 1 >= ? THEN ? ELSE disabled_at END WHERE id = ?`, MaxPushFailures, s.ts(), id)
	return err
}

// QueuePush asks for the push message of a notification to be sent by the job runner.
func (s *Store) QueuePush(ctx context.Context, tenantID, notificationID int64) error {
	return s.insertJob(ctx, s.DB, JobPush, tenantID, notificationID)
}
