package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"bnema.dev/dumber/internal/domain/entity"
	"bnema.dev/dumber/internal/domain/repository"
	"bnema.dev/dumber/internal/infrastructure/persistence/sqlite/sqlc"
	"bnema.dev/dumber/internal/logging"
)

type sessionRepo struct {
	queries *sqlc.Queries
}

func NewSessionRepository(db *sql.DB) repository.SessionRepository {
	return &sessionRepo{queries: sqlc.New(db)}
}

func (r *sessionRepo) Save(ctx context.Context, session *entity.Session) error {
	log := logging.FromContext(ctx)
	if err := session.Validate(); err != nil {
		return err
	}

	log.Debug().Str("session", string(session.ID)).Str("type", string(session.Type)).Msg("saving session")

	var endedAt sql.NullTime
	if session.EndedAt != nil {
		endedAt = sql.NullTime{Time: session.EndedAt.UTC(), Valid: true}
	}
	var processID sql.NullInt64
	if session.ProcessID != nil {
		processID = sql.NullInt64{Int64: int64(*session.ProcessID), Valid: true}
	}

	return r.queries.InsertSession(ctx, sqlc.InsertSessionParams{
		ID:        string(session.ID),
		Type:      string(session.Type),
		StartedAt: session.StartedAt.UTC(),
		EndedAt:   endedAt,
		ProcessID: processID,

		BrowserProfile: string(session.Profile),
	})
}

func (r *sessionRepo) FindByID(ctx context.Context, id entity.SessionID) (*entity.Session, error) {
	row, err := r.queries.GetSessionByID(ctx, string(id))
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	return sessionFromRow(row), nil
}

func (r *sessionRepo) GetActive(ctx context.Context) (*entity.Session, error) {
	row, err := r.queries.GetActiveBrowserSession(ctx)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	return sessionFromRow(row), nil
}

func (r *sessionRepo) ListActiveBrowser(ctx context.Context) ([]*entity.Session, error) {
	rows, err := r.queries.ListActiveBrowserSessions(ctx)
	if err != nil {
		return nil, err
	}
	return sessionsFromRows(rows), nil
}

func (r *sessionRepo) GetRecent(ctx context.Context, limit int) ([]*entity.Session, error) {
	if limit == 0 {
		limit = 20
	}
	if limit < 0 {
		limit = -1
	}
	rows, err := r.queries.GetRecentSessions(ctx, int64(limit))
	if err != nil {
		return nil, err
	}
	return sessionsFromRows(rows), nil
}

func (r *sessionRepo) GetRecentBrowser(ctx context.Context, profile entity.BrowserProfile, limit int) ([]*entity.Session, error) {
	rows, err := r.queries.GetRecentBrowserSessionsByProfile(ctx, sqlc.GetRecentBrowserSessionsByProfileParams{
		BrowserProfile: string(profile),
		Limit:          int64(limit),
	})
	if err != nil {
		return nil, err
	}
	return sessionsFromRows(rows), nil
}

func sessionsFromRows(rows []sqlc.Session) []*entity.Session {
	sessions := make([]*entity.Session, len(rows))
	for i := range rows {
		sessions[i] = sessionFromRow(rows[i])
	}
	return sessions
}

func (r *sessionRepo) MarkEnded(ctx context.Context, id entity.SessionID, endedAt time.Time) error {
	endedAt = endedAt.UTC()
	return r.queries.MarkSessionEnded(ctx, sqlc.MarkSessionEndedParams{
		EndedAt: sql.NullTime{Time: endedAt, Valid: true},
		ID:      string(id),
	})
}

func (r *sessionRepo) MarkEndedAtLastActivity(ctx context.Context, id entity.SessionID) (bool, error) {
	rows, err := r.queries.MarkSessionEndedAtLastActivity(ctx, string(id))
	return rows > 0, err
}

func (r *sessionRepo) Delete(ctx context.Context, id entity.SessionID) error {
	log := logging.FromContext(ctx)
	log.Debug().Str("session_id", string(id)).Msg("deleting session")
	return r.queries.DeleteSession(ctx, string(id))
}

func (r *sessionRepo) DeleteOldestExited(ctx context.Context, keepCount int) (int64, error) {
	log := logging.FromContext(ctx)
	if keepCount < 0 {
		keepCount = 0
	}
	deleted, err := r.queries.DeleteOldestExitedSessions(ctx, int64(keepCount))
	if err != nil {
		return 0, err
	}
	if deleted > 0 {
		log.Debug().Int64("deleted", deleted).Int("keep_count", keepCount).Msg("deleted oldest exited sessions")
	}
	return deleted, nil
}

func (r *sessionRepo) DeleteExitedBefore(ctx context.Context, cutoff time.Time) (int64, error) {
	log := logging.FromContext(ctx)
	deleted, err := r.queries.DeleteExitedSessionsBefore(ctx, sql.NullTime{Time: cutoff.UTC(), Valid: true})
	if err != nil {
		return 0, err
	}
	if deleted > 0 {
		log.Debug().Int64("deleted", deleted).Time("cutoff", cutoff).Msg("deleted exited sessions before cutoff")
	}
	return deleted, nil
}

func sessionFromRow(row sqlc.Session) *entity.Session {
	var endedAt *time.Time
	if row.EndedAt.Valid {
		t := row.EndedAt.Time.UTC()
		endedAt = &t
	}

	var processID *int
	if row.ProcessID.Valid {
		pid := int(row.ProcessID.Int64)
		processID = &pid
	}

	return &entity.Session{
		ID:        entity.SessionID(row.ID),
		Type:      entity.SessionType(row.Type),
		StartedAt: row.StartedAt.UTC(),
		EndedAt:   endedAt,
		ProcessID: processID,
		Profile:   entity.BrowserProfile(row.BrowserProfile),
	}
}
