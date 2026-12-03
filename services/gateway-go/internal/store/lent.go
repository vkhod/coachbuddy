package store

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/coachbuddy/gateway-go/internal/models"
	"github.com/jackc/pgx/v5"
)

// The lent key (Phase 5 step 5): the server owner's key, used for coaches who
// have saved no key of their own, up to a number of new plans per coach per
// calendar month (UTC). It comes from the environment, never from the
// database, and is never returned to a coach.

var (
	// ErrNoKey: the coach has saved no key and there is no lent key.
	ErrNoKey = errors.New("no AI key saved")
	// ErrKeyUnusable: the coach has saved keys, but none can be used (a
	// provider no longer offered, or a key that does not decrypt).
	ErrKeyUnusable = errors.New("none of the saved AI keys can be used")
	// ErrLentCapReached: the coach has used this month's lent plans.
	ErrLentCapReached = errors.New("lent key limit reached for this month")
)

// LentKey is the server's key for coaches without one.
type LentKey struct {
	Provider     string
	Key          string
	MonthlyPlans int
}

// SetLentKey turns the lent key on. Call it once, before serving.
func (ds *DataStore) SetLentKey(lk LentKey) error {
	lk.Provider = strings.ToLower(strings.TrimSpace(lk.Provider))
	lk.Key = strings.TrimSpace(lk.Key)
	if lk.Key == "" {
		return fmt.Errorf("lent key is empty")
	}
	if !ds.models.HasProvider(lk.Provider) {
		return fmt.Errorf("lent key provider %q is not offered (choose one of %s)", lk.Provider, strings.Join(ds.models.ProviderIDs(), ", "))
	}
	if lk.MonthlyPlans < 1 {
		return fmt.Errorf("lent key monthly plans must be at least 1")
	}
	ds.lent = &lk
	return nil
}

// monthOf is the first day of t's month in UTC.
func monthOf(t time.Time) time.Time {
	t = t.UTC()
	return time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, time.UTC)
}

// RoutingFor resolves the provider, key and model for every agent role. A
// coach with saved keys always uses them (lent is false), even when none of
// them can be used: then the answer is an error, never the lent key. A coach
// with no saved key gets the lent key with its provider's default model, when
// there is one; otherwise ErrNoKey.
func (ds *DataStore) RoutingFor(ctx context.Context, coachID string) (map[string]models.EphemeralAgentRoute, bool, error) {
	keys, err := ds.ListAPIKeys(ctx, coachID)
	if err != nil {
		return nil, false, err
	}
	if len(keys) == 0 {
		if ds.lent == nil {
			return nil, false, ErrNoKey
		}
		return lentRoutes(ds.lent, ds.models.DefaultFor), true, nil
	}
	prefs, err := ds.GetAgentPrefs(ctx, coachID)
	if err != nil {
		return nil, false, err
	}
	routes, err := buildRoutes(ds.vault, ds.models, coachID, keys, prefs)
	return routes, false, err
}

func lentRoutes(lk *LentKey, defaultFor func(string) (string, bool)) map[string]models.EphemeralAgentRoute {
	model, _ := defaultFor(lk.Provider)
	routes := make(map[string]models.EphemeralAgentRoute, len(AgentRoles))
	for _, role := range AgentRoles {
		routes[role] = models.EphemeralAgentRoute{Provider: lk.Provider, APIKey: lk.Key, Model: model}
	}
	return routes
}

// TakeLentPlan counts one new plan on the lent key for the coach in now's
// month, if the month's limit allows it, and returns the count after it. The
// check and the count are one statement, so two plans started at once cannot
// both take the last place.
func (ds *DataStore) TakeLentPlan(ctx context.Context, coachID string, now time.Time) (int, error) {
	if ds.lent == nil {
		return 0, ErrNoKey
	}
	var used int
	err := ds.pg.QueryRow(ctx, `
		INSERT INTO lent_key_usage (coach_id, month, plans) VALUES ($1, $2, 1)
		ON CONFLICT (coach_id, month) DO UPDATE
		SET plans = lent_key_usage.plans + 1, updated_at = NOW()
		WHERE lent_key_usage.plans < $3
		RETURNING plans
	`, coachID, monthOf(now), ds.lent.MonthlyPlans).Scan(&used)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, ErrLentCapReached
	}
	if err != nil {
		return 0, fmt.Errorf("take lent plan: %w", err)
	}
	return used, nil
}

// ReturnLentPlan gives back a plan taken in now's month when the plan could
// not be started (it was never sent to the agents).
func (ds *DataStore) ReturnLentPlan(ctx context.Context, coachID string, now time.Time) error {
	_, err := ds.pg.Exec(ctx, `
		UPDATE lent_key_usage SET plans = plans - 1, updated_at = NOW()
		WHERE coach_id = $1 AND month = $2 AND plans > 0
	`, coachID, monthOf(now))
	if err != nil {
		return fmt.Errorf("return lent plan: %w", err)
	}
	return nil
}

// LentStatus is what the coach sees about the lent key, or nil when there is
// none. It never carries the key.
func (ds *DataStore) LentStatus(ctx context.Context, coachID string, now time.Time) (*models.LentKeyStatus, error) {
	if ds.lent == nil {
		return nil, nil
	}
	month := monthOf(now)
	var used int
	err := ds.pg.QueryRow(ctx, `SELECT plans FROM lent_key_usage WHERE coach_id = $1 AND month = $2`, coachID, month).Scan(&used)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return nil, fmt.Errorf("lent status: %w", err)
	}
	return &models.LentKeyStatus{
		Provider:      ds.lent.Provider,
		ProviderLabel: ds.models.ProviderLabel(ds.lent.Provider),
		Used:          used,
		MonthlyPlans:  ds.lent.MonthlyPlans,
		ResetsOn:      month.AddDate(0, 1, 0).Format("2006-01-02"),
	}, nil
}
