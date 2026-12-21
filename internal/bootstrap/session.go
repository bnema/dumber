package bootstrap

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"bnema.dev/dumber/internal/application/port"
	"bnema.dev/dumber/internal/application/usecase"
	"bnema.dev/dumber/internal/domain/entity"
	"bnema.dev/dumber/internal/domain/repository"
	"bnema.dev/dumber/internal/infrastructure/config"
	infralogging "bnema.dev/dumber/internal/infrastructure/logging"
	"bnema.dev/dumber/internal/infrastructure/process"
	corelogging "bnema.dev/dumber/internal/logging"
	"github.com/rs/zerolog"
)

const (
	dirPerm     = 0o755
	filePerm    = 0o644
	pidFileName = "dumber.pid"
)

// BrowserSession holds the state for a running browser session. Session and
// LogPath describe the first session of the process; Lifecycle has the current one.
type BrowserSession struct {
	Session    *entity.Session
	Logger     zerolog.Logger
	LogCleanup func()
	LogPath    string

	// Lifecycle names the current session and moves the process to the next one.
	Lifecycle *usecase.BrowserSessionLifecycleUseCase
	// Cleanup ends the sessions that crashed processes left active.
	Cleanup *usecase.CleanupSessionsUseCase

	reportsMu        sync.RWMutex
	crashReportPaths []string

	Persist func(context.Context) error
	End     func(context.Context) error
}

// SetCrashReports stores crash report paths detected at startup.
func (s *BrowserSession) SetCrashReports(paths []string) {
	if s == nil {
		return
	}
	s.reportsMu.Lock()
	defer s.reportsMu.Unlock()
	s.crashReportPaths = append([]string(nil), paths...)
}

// CrashReports returns crash report paths detected at startup.
func (s *BrowserSession) CrashReports() []string {
	if s == nil {
		return nil
	}
	s.reportsMu.RLock()
	defer s.reportsMu.RUnlock()
	return append([]string(nil), s.crashReportPaths...)
}

// ResolveLogDir returns the configured log directory, falling back to the
// default log directory. It returns "" when neither is available.
func ResolveLogDir(cfg *config.Config) string {
	if cfg.Logging.LogDir != "" {
		return cfg.Logging.LogDir
	}
	if dir, err := config.GetLogDir(); err == nil {
		return dir
	}
	return ""
}

// StartBrowserSession creates a browser session and its log. Persist saves it, checks
// for a crash of the previous run and cleans up old sessions, so what is restored must
// be loaded before. profile is the one every session of the process uses.
func StartBrowserSession(
	ctx context.Context,
	cfg *config.Config,
	sessionRepo repository.SessionRepository,
	profile entity.BrowserProfile,
) (*BrowserSession, context.Context, error) {
	log := corelogging.FromContext(ctx)
	if sessionRepo == nil {
		return nil, ctx, errors.New("session repository is nil")
	}

	logDir := ResolveLogDir(cfg)

	sessionLoggerAdapter := infralogging.NewSessionLoggerAdapter()
	var leases port.SessionLeaseStore
	if leaseDir, err := config.GetSessionLeaseDir(); err != nil {
		log.Warn().Err(err).Msg("session leases unavailable; liveness falls back to process probing")
	} else {
		leases = process.NewFileSessionLeases(leaseDir)
	}
	processProbe := process.NewLivenessProbe()
	cleanupUC := usecase.NewCleanupSessionsUseCase(sessionRepo, processProbe, leases)
	previous := previousProcessChecker{leases: leases, probe: processProbe}
	lifetimeUC := usecase.NewBrowserSessionLifetimeUseCase(sessionRepo, leases)

	newSession := func() *entity.Session { return newBrowserSession(profile) }
	session := newSession()
	if err := session.Validate(); err != nil {
		return nil, ctx, err
	}

	logger, logFile, err := sessionLoggerAdapter.CreateRotatingLogger(ctx, session.ID, port.SessionLogConfig{
		Level:         cfg.Logging.Level,
		Format:        cfg.Logging.Format,
		TimeFormat:    corelogging.ConsoleTimeFormat,
		LogDir:        logDir,
		WriteToStderr: true,
		EnableFileLog: cfg.Logging.EnableFileLog,
	})
	if err != nil {
		log.Warn().Err(err).Msg("failed to create session logger")
	}

	bs := &BrowserSession{
		Session:    session,
		Logger:     logger,
		LogCleanup: func() { _ = logFile.Close() },
		Cleanup:    cleanupUC,
	}
	// Compute and log the session log file path early so the user can
	// copy-paste it from the console output.
	if logDir != "" {
		bs.LogPath = sessionLogPath(logDir, session.ID)
		logger.Info().Str("log_file", bs.LogPath).Msg("session log file")
	}

	lifecycle := usecase.NewBrowserSessionLifecycleUseCase(lifetimeUC, &browserSessionJournal{
		browserSession: bs,
		logDir:         logDir,
		logFile:        logFile,
		logFileID:      session.ID,
		previous:       previous,
		cleanupUC:      cleanupUC,
		cfg:            cfg,
		startupLog:     log,
	}, session, newSession)
	bs.Lifecycle = lifecycle

	sessionCtx := corelogging.WithSessionMetadataSource(
		corelogging.WithContext(context.Background(), logger),
		func() corelogging.SessionMetadata {
			id := lifecycle.CurrentSessionID()
			if id == "" || logDir == "" {
				return corelogging.SessionMetadata{ID: string(id)}
			}
			return corelogging.SessionMetadata{ID: string(id), LogPath: sessionLogPath(logDir, id)}
		},
	)

	bs.Persist = func(persistCtx context.Context) error {
		return lifecycle.Activate(corelogging.WithContext(context.WithoutCancel(persistCtx), logger))
	}
	bs.End = func(endCtx context.Context) error {
		return lifecycle.Close(corelogging.WithContext(endCtx, logger))
	}

	return bs, sessionCtx, nil
}

func newBrowserSession(profile entity.BrowserProfile) *entity.Session {
	pid := os.Getpid()
	return &entity.Session{
		ID:        entity.SessionID(corelogging.GenerateSessionID()),
		Type:      entity.SessionTypeBrowser,
		StartedAt: time.Now().UTC(),
		ProcessID: &pid,
		Profile:   profile,
	}
}

func sessionLogPath(logDir string, id entity.SessionID) string {
	return filepath.Join(logDir, corelogging.SessionFilename(string(id)))
}

// browserSessionJournal keeps the log file, PID file and crash reports of each
// session of the process. The lifecycle calls it for one session at a time.
type browserSessionJournal struct {
	browserSession *BrowserSession
	logDir         string
	logFile        *corelogging.SessionFile
	logFileID      entity.SessionID
	previous       previousProcessChecker
	cleanupUC      *usecase.CleanupSessionsUseCase
	cfg            *config.Config
	startupLog     *zerolog.Logger
	cleaned        bool
}

var _ port.BrowserSessionJournal = (*browserSessionJournal)(nil)

// Starting moves the log to the session's file and checks for a crash of the
// previous run.
func (j *browserSessionJournal) Starting(ctx context.Context, session *entity.Session) {
	logger := corelogging.FromContext(ctx)
	if j.logFileID != session.ID {
		if err := j.logFile.Rotate(string(session.ID)); err != nil {
			logger.Warn().Err(err).Str("session_id", string(session.ID)).Msg("failed to open session log file")
		} else {
			j.logFileID = session.ID
		}
	}
	if j.logDir == "" {
		return
	}
	probeCtx := context.WithoutCancel(ctx)
	reports := detectPreviousCrash(probeCtx, j.logDir, string(session.ID), j.previous, logger)
	reports = append(reports, sweepFatalOutputs(probeCtx, j.logDir, os.Getpid(), string(session.ID), j.previous, logger)...)
	if len(reports) > 0 {
		j.browserSession.SetCrashReports(reports)
	}
}

// Started writes the PID file, so the next startup can detect a crash. The first
// session of the process also cleans up old sessions in the background. A later one
// must not: its window may be about to restore one of them.
func (j *browserSessionJournal) Started(ctx context.Context, session *entity.Session) {
	logger := corelogging.FromContext(ctx)
	logger.Info().Str("session_id", string(session.ID)).Msg("session started")
	if j.logDir != "" {
		writePIDFile(j.logDir, string(session.ID), logger)
	}
	if j.cleaned {
		return
	}
	j.cleaned = true
	go runSessionCleanup(ctx, j.cleanupUC, j.cfg, j.logDir, session.ID, j.startupLog)
}

// Ended removes the PID file: the session did not crash.
func (j *browserSessionJournal) Ended(context.Context, *entity.Session) {
	if j.logDir != "" {
		removePIDFile(j.logDir)
	}
}

// ---------------------------------------------------------------------------
// PID file: single file {logDir}/dumber.pid
// ---------------------------------------------------------------------------

func pidFilePath(logDir string) string {
	return filepath.Join(logDir, pidFileName)
}

// writePIDFile writes the PID file: the PID on line 1, the session ID on line 2.
func writePIDFile(logDir, sessionID string, logger *zerolog.Logger) {
	p := pidFilePath(logDir)
	content := fmt.Sprintf("%d\n%s\n", os.Getpid(), sessionID)
	if err := os.WriteFile(p, []byte(content), filePerm); err != nil && logger != nil {
		logger.Warn().Err(err).Msg("failed to write PID file")
	}
}

// parsePIDFile parses PID file content. The first line is the PID; the
// optional second line is the session ID.
func parsePIDFile(raw string) (pid int, sessionID string, err error) {
	lines := strings.Split(strings.TrimSpace(raw), "\n")
	pid, err = strconv.Atoi(strings.TrimSpace(lines[0]))
	if err != nil {
		return 0, "", fmt.Errorf("parse PID: %w", err)
	}
	if pid <= 0 {
		return 0, "", fmt.Errorf("invalid PID %d", pid)
	}
	if len(lines) > 1 {
		sessionID = strings.TrimSpace(lines[1])
		if !validSessionID(sessionID) {
			// The session ID is used in file paths; ignore unsafe values.
			sessionID = ""
		}
	}
	return pid, sessionID, nil
}

func removePIDFile(logDir string) {
	_ = os.Remove(pidFilePath(logDir))
}

// detectPreviousCrash checks the PID file from a previous run.
// If the file exists and the process is dead, the previous session crashed.
// Returns generated crash report paths (if any).
func detectPreviousCrash(
	ctx context.Context,
	logDir, currentSessionID string,
	previous previousProcessChecker,
	logger *zerolog.Logger,
) []string {
	p := pidFilePath(logDir)
	raw, err := os.ReadFile(p)
	if err != nil {
		return nil // No PID file → clean previous exit (or first run).
	}
	info, err := os.Stat(p)
	if err != nil {
		return nil
	}

	pid, crashedSessionID, parseErr := parsePIDFile(string(raw))
	if parseErr != nil {
		// Corrupt PID file, remove and move on.
		_ = os.Remove(p)
		return nil
	}

	if previous.alive(ctx, pid, crashedSessionID, info.ModTime()) {
		// Another instance is running; don't touch the PID file.
		if logger != nil {
			logger.Warn().Int("pid", pid).Msg("previous instance still running (PID file exists)")
		}
		return nil
	}

	// Previous process is dead → crash. Generate report from last log.
	_ = os.Remove(p)

	lastSessionID := crashedSessionID
	if lastSessionID == "" {
		// v1 PID file without a session ID: use the newest other session log.
		lastLog := findLastSessionLog(logDir, currentSessionID)
		if lastLog == "" {
			return nil
		}
		lastSessionID = sessionIDFromLogPath(lastLog)
		if lastSessionID == "" {
			return nil
		}
	}

	if logger != nil {
		logger.Warn().
			Int("crashed_pid", pid).
			Str("session_id", lastSessionID).
			Msg("previous session crashed (stale PID file)")
	}

	reportPath, reportErr := writeCrashReport(logDir, lastSessionID, pid, FatalOutputPath(logDir, pid))
	if reportErr != nil {
		if logger != nil {
			logger.Warn().Err(reportErr).Msg("failed to write crash report")
		}
		return nil
	}
	if reportPath == "" {
		return nil
	}
	return []string{reportPath}
}

// previousProcessChecker tells whether the Dumber process behind a PID file or
// fatal output still runs.
type previousProcessChecker struct {
	leases port.SessionLeaseStore
	probe  port.SessionProcessProbe
}

// alive answers from the session's lease when one is known, since it works across
// PID reuse and PID namespaces. Otherwise it applies the reconciliation rule to the
// PID recorded at recordedAt (the PID or fatal file's modification time): our own
// PID, threads, subprocesses and later programs reuse it. Any doubt counts as alive,
// so no false crash report is written and the PID file stays.
func (c previousProcessChecker) alive(ctx context.Context, pid int, sessionID string, recordedAt time.Time) bool {
	if sessionID != "" && c.leases != nil {
		state, err := c.leases.Probe(ctx, entity.SessionID(sessionID))
		if err != nil {
			return true
		}
		switch state {
		case port.SessionLeaseHeld:
			return true
		case port.SessionLeaseFree:
			return false
		case port.SessionLeaseMissing:
			// No lease file (older session or failed acquire): probe the PID below.
		default:
			return true
		}
	}
	if c.probe == nil {
		return true
	}
	status, err := c.probe.ProcessStatus(ctx, pid)
	if err != nil {
		return true
	}
	return usecase.ProcessHoldsRecordedPID(status, recordedAt)
}

// findLastSessionLog returns the most recent session_*.log file in logDir,
// skipping the log of the exclude session.
func findLastSessionLog(logDir, exclude string) string {
	matches, err := filepath.Glob(filepath.Join(logDir, "session_*.log"))
	if err != nil || len(matches) == 0 {
		return ""
	}
	var newest string
	var newestMod time.Time
	excludeName := ""
	if exclude != "" {
		excludeName = corelogging.SessionFilename(exclude)
	}
	for _, m := range matches {
		if excludeName != "" && filepath.Base(m) == excludeName {
			continue
		}
		info, statErr := os.Stat(m)
		if statErr != nil {
			continue
		}
		if info.ModTime().After(newestMod) {
			newest = m
			newestMod = info.ModTime()
		}
	}
	return newest
}

func sessionIDFromLogPath(logPath string) string {
	base := filepath.Base(logPath)
	id, ok := corelogging.ParseSessionFilename(base)
	if !ok {
		return ""
	}
	return id
}

// ---------------------------------------------------------------------------
// Background cleanup
// ---------------------------------------------------------------------------

func runSessionCleanup(
	startupCtx context.Context,
	cleanupUC *usecase.CleanupSessionsUseCase,
	cfg *config.Config,
	logDir string,
	currentSessionID entity.SessionID,
	log *zerolog.Logger,
) {
	bgCtx := context.WithoutCancel(startupCtx)

	// End active browser sessions whose process is gone or whose PID was reused.
	staleOutput, err := cleanupUC.ReconcileActiveBrowserSessions(bgCtx, usecase.ReconcileActiveBrowserSessionsInput{
		CurrentSessionID: currentSessionID,
	})
	if err != nil {
		if log != nil {
			log.Warn().Err(err).Msg("background: failed to reconcile active sessions")
		}
	} else if staleOutput.EndedDeadSessions > 0 && log != nil {
		log.Info().Int64("ended", staleOutput.EndedDeadSessions).Msg("background: ended dead browser sessions")
	}

	// Remove free leases left without an active session.
	if removed, sweepErr := cleanupUC.SweepOrphanLeases(bgCtx, currentSessionID); sweepErr != nil {
		if log != nil {
			log.Warn().Err(sweepErr).Msg("background: failed to sweep orphan session leases")
		}
	} else if removed > 0 && log != nil {
		log.Info().Int("removed", removed).Msg("background: removed orphan session leases")
	}

	// Clean up old exited sessions.
	output, err := cleanupUC.Execute(bgCtx, usecase.CleanupSessionsInput{
		MaxExitedSessions:       cfg.Session.MaxExitedSessions,
		MaxExitedSessionAgeDays: cfg.Session.MaxExitedSessionAgeDays,
	})
	if err != nil {
		if log != nil {
			log.Warn().Err(err).Msg("background: failed to cleanup old sessions")
		}
	} else if output.TotalDeleted > 0 && log != nil {
		log.Info().Int64("deleted", output.TotalDeleted).Msg("background: cleaned up old sessions")
	}

	// Prune old marker files left by previous versions.
	sweepLegacyMarkers(logDir, log)

	removedLogs, logCleanupErr := corelogging.CleanupSessionLogFiles(
		logDir,
		cfg.Logging.MaxFiles,
		string(currentSessionID),
	)
	if logCleanupErr != nil {
		if log != nil {
			log.Warn().Err(logCleanupErr).Msg("background: failed to cleanup session log files")
		}
	} else if removedLogs > 0 && log != nil {
		log.Info().
			Int("deleted", removedLogs).
			Int("max_files", cfg.Logging.MaxFiles).
			Msg("background: cleaned up session log files")
	}
}

// sweepLegacyMarkers removes .startup.marker, .shutdown.marker,
// .abrupt.marker, and .lock files left by the old session system.
func sweepLegacyMarkers(logDir string, log *zerolog.Logger) {
	if logDir == "" {
		return
	}
	patterns := []string{
		"session_*.startup.marker",
		"session_*.shutdown.marker",
		"session_*.abrupt.marker",
		"session_*.lock",
	}
	swept := 0
	for _, pat := range patterns {
		matches, _ := filepath.Glob(filepath.Join(logDir, pat))
		for _, m := range matches {
			if os.Remove(m) == nil {
				swept++
			}
		}
	}
	if swept > 0 && log != nil {
		log.Info().Int("swept", swept).Msg("cleaned up legacy session marker files")
	}
}
