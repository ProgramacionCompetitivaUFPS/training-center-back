//go:build integration

package contest

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	domainContest "github.com/training-judge-center/backend/internal/domain/contest"
	"github.com/training-judge-center/backend/internal/domain/shared"
	"github.com/training-judge-center/backend/internal/testutil/pgtest"
)

const pendingRule = `c.freeze_minutes > 0 AND (c.results_visible_at IS NULL OR c.results_visible_at > $2)`

type visibilityCase struct {
	name        string
	freeze      int
	revealed    bool
	autoMinutes *int
	endsAgo     time.Duration
	pending     bool
}

func visibilityCases() []visibilityCase {
	zero, thirty := 0, 30
	return []visibilityCase{
		{"no freeze", 0, false, nil, time.Hour, false},
		{"manual only, not revealed", 30, false, nil, time.Hour, true},
		{"revealed by hand", 30, true, nil, time.Hour, false},
		{"auto pending", 30, false, &thirty, 10 * time.Minute, true},
		{"auto expired", 30, false, &thirty, 60 * time.Minute, false},
		{"exact instant", 30, false, &thirty, 30 * time.Minute, false},
		{"auto at zero", 30, false, &zero, time.Minute, false},
	}
}

func visibilityContest(tc visibilityCase, now time.Time) (*domainContest.Contest, *time.Time) {
	end := now.Add(-tc.endsAgo)
	var revealedAt *time.Time
	if tc.revealed {
		r := end.Add(5 * time.Minute)
		revealedAt = &r
	}
	c := domainContest.RestoreContest(
		itContest1, domainContest.RestoreContestName("Visibility"), nil,
		end.Add(-3*time.Hour), end,
		domainContest.RestorePenalty(20), tc.freeze, false, false, false, false,
		revealedAt, tc.autoMinutes,
		shared.RestoreGroupID(itGroupA), shared.RestoreUserID(itOwner),
		domainContest.ParticipationModeMixed, domainContest.RestoreTeamSize(2, 4),
		nil, end.Add(-4*time.Hour), nil,
	)
	return c, revealedAt
}

func storedResultsVisibleAt(t *testing.T, pool *pgxpool.Pool, id string) *time.Time {
	t.Helper()
	var got *time.Time
	require.NoError(t, pool.QueryRow(context.Background(),
		`SELECT results_visible_at FROM contests WHERE id = $1`, id).Scan(&got))
	return got
}

func requireSameInstant(t *testing.T, want, got *time.Time) {
	t.Helper()
	if want == nil {
		assert.Nil(t, got)
		return
	}
	require.NotNil(t, got)
	assert.True(t, want.Equal(*got), "want %v, got %v", want, got)
}

func TestRepository_PersistsResultsVisibleAt(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Microsecond)

	for _, tc := range visibilityCases() {
		t.Run(tc.name, func(t *testing.T) {
			pool := pgtest.NewDB(t)
			itSeedBase(t, pool)
			c, _ := visibilityContest(tc, now)
			require.NoError(t, NewRepository(pool).Create(context.Background(), c))

			requireSameInstant(t, c.ResultsVisibleAt(), storedResultsVisibleAt(t, pool, itContest1))

			var pending bool
			require.NoError(t, pool.QueryRow(context.Background(),
				`SELECT `+pendingRule+` FROM contests c WHERE c.id = $1`, itContest1, now).Scan(&pending))
			assert.Equal(t, c.FreezeTime(now) != nil, pending)
			assert.Equal(t, tc.pending, pending)
		})
	}
}

func TestSeedContest_MatchesTheDomainRule(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Microsecond)

	for _, tc := range visibilityCases() {
		t.Run(tc.name, func(t *testing.T) {
			pool := pgtest.NewDB(t)
			itSeedBase(t, pool)
			c, revealedAt := visibilityContest(tc, now)
			pgtest.SeedContest(t, pool, pgtest.Contest{
				ID: itContest1, GroupID: itGroupA, OwnerID: itOwner,
				Start: c.StartTime(), End: c.EndTime(),
				FreezeMinutes: tc.freeze, ResultsRevealedAt: revealedAt, AutoRevealMinutes: tc.autoMinutes,
			})

			requireSameInstant(t, c.ResultsVisibleAt(), storedResultsVisibleAt(t, pool, itContest1))
		})
	}
}

func TestRepository_Update_KeepsResultsVisibleAtInStep(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Microsecond)
	thirty := 30

	seed := func(t *testing.T, end time.Time) (*pgxpool.Pool, *Repository) {
		t.Helper()
		pool := pgtest.NewDB(t)
		itSeedBase(t, pool)
		pgtest.SeedContest(t, pool, pgtest.Contest{
			ID: itContest1, GroupID: itGroupA, OwnerID: itOwner,
			Start: end.Add(-2 * time.Hour), End: end,
			FreezeMinutes: 30, AutoRevealMinutes: &thirty,
		})
		return pool, NewRepository(pool)
	}

	t.Run("reveal stores the instant", func(t *testing.T) {
		end := now.Add(-time.Hour)
		pool, repo := seed(t, end)
		c, err := repo.FindByID(context.Background(), itContest1)
		require.NoError(t, err)
		require.NoError(t, c.SetAutoRevealMinutes(nil, now))
		require.NoError(t, repo.Update(context.Background(), c))
		require.Nil(t, storedResultsVisibleAt(t, pool, itContest1))

		c, err = repo.FindByID(context.Background(), itContest1)
		require.NoError(t, err)
		require.NoError(t, c.RevealResults(now))
		require.NoError(t, repo.Update(context.Background(), c))

		requireSameInstant(t, &now, storedResultsVisibleAt(t, pool, itContest1))
	})

	t.Run("changing endTime recalculates the automatic reveal", func(t *testing.T) {
		pool, repo := seed(t, now.Add(time.Hour))
		c, err := repo.FindByID(context.Background(), itContest1)
		require.NoError(t, err)
		newEnd := now.Add(3 * time.Hour)
		require.NoError(t, c.Update(nil, nil, nil, &newEnd, nil, nil, nil, now))
		require.NoError(t, repo.Update(context.Background(), c))

		want := newEnd.Add(30 * time.Minute)
		requireSameInstant(t, &want, storedResultsVisibleAt(t, pool, itContest1))
	})

	t.Run("clearing autoRevealMinutes leaves NULL", func(t *testing.T) {
		pool, repo := seed(t, now.Add(time.Hour))
		c, err := repo.FindByID(context.Background(), itContest1)
		require.NoError(t, err)
		require.NoError(t, c.SetAutoRevealMinutes(nil, now))
		require.NoError(t, repo.Update(context.Background(), c))

		assert.Nil(t, storedResultsVisibleAt(t, pool, itContest1))
	})
}
