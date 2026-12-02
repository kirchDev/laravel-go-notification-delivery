package delivery

import (
	"context"
	"flag"
	"strconv"

	"go.laravel.com/console"
	"go.laravel.com/date"
	"go.laravel.com/db"
)

// pruneChunk is how many rows one DELETE removes.
const pruneChunk = 1000

// PruneCommand is notification-delivery:prune: it deletes stored
// notifications past their retention window.
//
// It ships unscheduled. Schedule it in the application:
//
//	s.Command("notification-delivery:prune").Daily()
type PruneCommand struct {
	delivery *Delivery
	days     string
	readDays string
}

// Name returns the command's name.
func (*PruneCommand) Name() string { return "notification-delivery:prune" }

// Description returns the command's summary.
func (*PruneCommand) Description() string {
	return "Delete stored notifications past their retention window"
}

// Flags declares --days and --read-days, which override the configured
// windows.
func (p *PruneCommand) Flags(flags *flag.FlagSet) {
	flags.StringVar(&p.days, "days", "", "Retention period in `days` for every notification (defaults to config)")
	flags.StringVar(&p.readDays, "read-days", "", "Shorter retention period in `days` for notifications that have been read")
}

// Run deletes what fell out of either window.
func (p *PruneCommand) Run(ctx context.Context, c *console.Console) error {
	cfg := p.delivery.cfg
	days, err := window(p.days, "days", cfg.Prune.RetentionDays)
	if err != nil {
		return err
	}
	readDays, err := window(p.readDays, "read-days", cfg.Prune.ReadRetentionDays)
	if err != nil {
		return err
	}
	if days == nil && readDays == nil {
		c.Info("No retention window configured, so nothing was pruned.")

		return nil
	}

	now := date.Now(ctx)
	table := cfg.Tables.Notifications
	deleted := 0
	if readDays != nil {
		n, err := prune(ctx, table, func(q *db.Query) *db.Query {
			return q.WhereNotNull("read_at").WhereLe("read_at", now.AddDate(0, 0, -*readDays))
		})
		deleted += n
		if err != nil {
			return err
		}
	}
	if days != nil {
		n, err := prune(ctx, table, func(q *db.Query) *db.Query {
			return q.WhereLe("created_at", now.AddDate(0, 0, -*days))
		})
		deleted += n
		if err != nil {
			return err
		}
	}
	c.Infof("Pruned %d stored notifications.", deleted)

	return nil
}

// window returns the retention window in days from the flag, or from the
// settings when the flag is not given, or nil for never.
//
// A negative window is refused rather than clamped: clamping it to zero would
// read as "delete everything older than now", the one outcome a typo in a
// retention setting must never produce.
func window(flagValue, name string, configured *int) (*int, error) {
	if flagValue == "" {
		return configured, nil
	}
	days, err := strconv.Atoi(flagValue)
	if err != nil {
		return nil, console.Usagef("--%s must be a whole number of days, got %q", name, flagValue)
	}
	if days < 0 {
		return nil, console.Usagef("a retention window must not be negative, got %d for --%s", days, name)
	}

	return &days, nil
}

// prune deletes in chunks of IDs rather than with one statement: the inbox is
// the table that grows without bound, and one DELETE over months of rows is
// how a prune job locks a production table.
func prune(ctx context.Context, table string, constrain func(q *db.Query) *db.Query) (int, error) {
	deleted := 0
	for {
		ids, err := constrain(db.Table(table)).Limit(pruneChunk).Pluck[any](ctx, "id")
		if err != nil || len(ids) == 0 {
			return deleted, err
		}
		n, err := db.Table(table).WhereIn("id", ids).Delete(ctx)
		deleted += int(n)
		if err != nil || len(ids) < pruneChunk {
			return deleted, err
		}
	}
}
