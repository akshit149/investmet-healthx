package database

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	_ "github.com/lib/pq"

	"github.com/InvestNetwork/investnet-dvpnhealthx/config"
)

const (
	defaultQueryTimeout   = 8 * time.Second
	defaultMigrateTimeout = 30 * time.Second
	defaultPrepareTimeout = 20 * time.Second
	maxListLimit          = 500
	defaultListLimit      = 50
)

const (
	qInsertHistory = `
		INSERT INTO health_checks (
			node_addr, status, failure_phase, chain_active, api_port_open, session_started, handshake_ok, wg_tunnel_ok,
			tcp_ok, udp_ok, latency_ms, price, endpoint_used, wallet, detail, observed_at, source, raw_result
		) VALUES (
			$1, $2, $3, $4, $5, $6, $7, $8,
			$9, $10, $11, $12, $13, $14, $15, $16, $17, $18
		)
		RETURNING id`

	qUpsertLatest = `
		INSERT INTO health_checks_latest (
			node_addr, status, failure_phase, chain_active, api_port_open, session_started, handshake_ok, wg_tunnel_ok,
			tcp_ok, udp_ok, latency_ms, price, endpoint_used, wallet, detail, observed_at, source, raw_result, updated_at
		) VALUES (
			$1, $2, $3, $4, $5, $6, $7, $8,
			$9, $10, $11, $12, $13, $14, $15, $16, $17, $18, NOW()
		)
		ON CONFLICT (node_addr) DO UPDATE SET
			status = EXCLUDED.status,
			failure_phase = EXCLUDED.failure_phase,
			chain_active = EXCLUDED.chain_active,
			api_port_open = EXCLUDED.api_port_open,
			session_started = EXCLUDED.session_started,
			handshake_ok = EXCLUDED.handshake_ok,
			wg_tunnel_ok = EXCLUDED.wg_tunnel_ok,
			tcp_ok = EXCLUDED.tcp_ok,
			udp_ok = EXCLUDED.udp_ok,
			latency_ms = EXCLUDED.latency_ms,
			price = EXCLUDED.price,
			endpoint_used = EXCLUDED.endpoint_used,
			wallet = EXCLUDED.wallet,
			detail = EXCLUDED.detail,
			observed_at = EXCLUDED.observed_at,
			source = EXCLUDED.source,
			raw_result = EXCLUDED.raw_result,
			updated_at = NOW()`

	qGetLatest = `
		SELECT node_addr, status, failure_phase, chain_active, api_port_open, session_started, handshake_ok, wg_tunnel_ok,
		       tcp_ok, udp_ok, latency_ms, price, endpoint_used, wallet, detail, observed_at, source, raw_result, updated_at
		FROM health_checks_latest
		WHERE node_addr = $1`

	qListLatest = `
		SELECT node_addr, status, failure_phase, chain_active, api_port_open, session_started, handshake_ok, wg_tunnel_ok,
		       tcp_ok, udp_ok, latency_ms, endpoint_used, observed_at, updated_at
		FROM health_checks_latest
		ORDER BY observed_at DESC
		LIMIT $1 OFFSET $2`

	qListLatestByStatus = `
		SELECT node_addr, status, failure_phase, chain_active, api_port_open, session_started, handshake_ok, wg_tunnel_ok,
		       tcp_ok, udp_ok, latency_ms, endpoint_used, observed_at, updated_at
		FROM health_checks_latest
		WHERE status = $1
		ORDER BY observed_at DESC
		LIMIT $2 OFFSET $3`

	qListHistory = `
		SELECT id, node_addr, status, failure_phase, chain_active, api_port_open, session_started, handshake_ok, wg_tunnel_ok,
		       tcp_ok, udp_ok, latency_ms, endpoint_used, observed_at
		FROM health_checks
		WHERE node_addr = $1
		ORDER BY observed_at DESC
		LIMIT $2`
)

type Store struct {
	db *sql.DB

	queryTimeout time.Duration

	insertHistoryStmt      *sql.Stmt
	upsertLatestStmt       *sql.Stmt
	getLatestStmt          *sql.Stmt
	listLatestStmt         *sql.Stmt
	listLatestByStatusStmt *sql.Stmt
	listHistoryStmt        *sql.Stmt
}

type HealthCheck struct {
	ID             int64           `json:"id,omitempty"`
	NodeAddr       string          `json:"node_addr"`
	Status         string          `json:"status"`
	FailurePhase   string          `json:"failure_phase,omitempty"`
	ChainActive    bool            `json:"chain_active"`
	APIPortOpen    bool            `json:"api_port_open"`
	SessionStarted bool            `json:"session_started"`
	HandshakeOK    bool            `json:"handshake_ok"`
	WGTunnelOK     bool            `json:"wg_tunnel_ok"`
	TCPOK          bool            `json:"tcp_ok"`
	UDPOK          bool            `json:"udp_ok"`
	LatencyMS      int64           `json:"latency_ms"`
	Price          string          `json:"price,omitempty"`
	EndpointUsed   string          `json:"endpoint_used,omitempty"`
	Wallet         string          `json:"wallet,omitempty"`
	Detail         string          `json:"detail,omitempty"`
	ObservedAt     time.Time       `json:"observed_at"`
	Source         string          `json:"source"`
	RawResult      json.RawMessage `json:"raw_result,omitempty"`
	UpdatedAt      time.Time       `json:"updated_at,omitempty"`
}

func NewStore(ctx context.Context, cfg *config.PostgresConfig) (*Store, error) {
	lifetime, err := time.ParseDuration(cfg.ConnMaxLifetime)
	if err != nil {
		return nil, fmt.Errorf("parsing postgres conn_max_lifetime %q: %w", cfg.ConnMaxLifetime, err)
	}

	db, err := sql.Open("postgres", cfg.URI)
	if err != nil {
		return nil, fmt.Errorf("opening postgres connection: %w", err)
	}

	db.SetMaxOpenConns(cfg.MaxOpenConns)
	db.SetMaxIdleConns(cfg.MaxIdleConns)
	db.SetConnMaxLifetime(lifetime)
	if lifetime > 0 {
		db.SetConnMaxIdleTime(lifetime / 2)
	}

	pingCtx, cancel := context.WithTimeout(ctx, defaultQueryTimeout)
	defer cancel()
	if err := db.PingContext(pingCtx); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("pinging postgres: %w", err)
	}

	s := &Store{
		db:           db,
		queryTimeout: defaultQueryTimeout,
	}

	migrateCtx, migrateCancel := context.WithTimeout(ctx, defaultMigrateTimeout)
	defer migrateCancel()
	if err := s.migrate(migrateCtx); err != nil {
		_ = db.Close()
		return nil, err
	}

	prepareCtx, prepareCancel := context.WithTimeout(ctx, defaultPrepareTimeout)
	defer prepareCancel()
	if err := s.prepare(prepareCtx); err != nil {
		_ = db.Close()
		return nil, err
	}

	return s, nil
}

func (s *Store) Close() error {
	if s == nil {
		return nil
	}

	closeStmt := func(stmt *sql.Stmt) {
		if stmt != nil {
			_ = stmt.Close()
		}
	}
	closeStmt(s.insertHistoryStmt)
	closeStmt(s.upsertLatestStmt)
	closeStmt(s.getLatestStmt)
	closeStmt(s.listLatestStmt)
	closeStmt(s.listLatestByStatusStmt)
	closeStmt(s.listHistoryStmt)

	if s.db == nil {
		return nil
	}

	return s.db.Close()
}

func (s *Store) withTimeout(ctx context.Context) (context.Context, context.CancelFunc) {
	if _, ok := ctx.Deadline(); ok {
		return ctx, func() {}
	}

	return context.WithTimeout(ctx, s.queryTimeout)
}

func (s *Store) migrate(ctx context.Context) error {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS health_checks (
			id BIGSERIAL PRIMARY KEY,
			node_addr TEXT NOT NULL,
			status TEXT NOT NULL,
			failure_phase TEXT NOT NULL DEFAULT '',
			chain_active BOOLEAN NOT NULL,
			api_port_open BOOLEAN NOT NULL,
			session_started BOOLEAN NOT NULL,
			handshake_ok BOOLEAN NOT NULL,
			wg_tunnel_ok BOOLEAN NOT NULL,
			tcp_ok BOOLEAN NOT NULL,
			udp_ok BOOLEAN NOT NULL,
			latency_ms BIGINT NOT NULL DEFAULT 0,
			price TEXT NOT NULL DEFAULT '',
			endpoint_used TEXT NOT NULL DEFAULT '',
			wallet TEXT NOT NULL DEFAULT '',
			detail TEXT NOT NULL DEFAULT '',
			observed_at TIMESTAMPTZ NOT NULL,
			source TEXT NOT NULL DEFAULT 'worker',
			raw_result JSONB NOT NULL
		)`,
		`CREATE INDEX IF NOT EXISTS idx_health_checks_node_observed_at ON health_checks (node_addr, observed_at DESC)`,
		`CREATE INDEX IF NOT EXISTS idx_health_checks_observed_at ON health_checks (observed_at DESC)`,
		`CREATE TABLE IF NOT EXISTS health_checks_latest (
			node_addr TEXT PRIMARY KEY,
			status TEXT NOT NULL,
			failure_phase TEXT NOT NULL DEFAULT '',
			chain_active BOOLEAN NOT NULL,
			api_port_open BOOLEAN NOT NULL,
			session_started BOOLEAN NOT NULL,
			handshake_ok BOOLEAN NOT NULL,
			wg_tunnel_ok BOOLEAN NOT NULL,
			tcp_ok BOOLEAN NOT NULL,
			udp_ok BOOLEAN NOT NULL,
			latency_ms BIGINT NOT NULL DEFAULT 0,
			price TEXT NOT NULL DEFAULT '',
			endpoint_used TEXT NOT NULL DEFAULT '',
			wallet TEXT NOT NULL DEFAULT '',
			detail TEXT NOT NULL DEFAULT '',
			observed_at TIMESTAMPTZ NOT NULL,
			source TEXT NOT NULL DEFAULT 'worker',
			raw_result JSONB NOT NULL,
			updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
		)`,
		`CREATE INDEX IF NOT EXISTS idx_health_checks_latest_status_observed_at ON health_checks_latest (status, observed_at DESC)`,
	}

	for _, stmt := range stmts {
		if _, err := s.db.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("running postgres migration: %w", err)
		}
	}

	return nil
}

func (s *Store) prepare(ctx context.Context) error {
	var err error

	if s.insertHistoryStmt, err = s.db.PrepareContext(ctx, qInsertHistory); err != nil {
		return fmt.Errorf("preparing insert history statement: %w", err)
	}
	if s.upsertLatestStmt, err = s.db.PrepareContext(ctx, qUpsertLatest); err != nil {
		return fmt.Errorf("preparing upsert latest statement: %w", err)
	}
	if s.getLatestStmt, err = s.db.PrepareContext(ctx, qGetLatest); err != nil {
		return fmt.Errorf("preparing get latest statement: %w", err)
	}
	if s.listLatestStmt, err = s.db.PrepareContext(ctx, qListLatest); err != nil {
		return fmt.Errorf("preparing list latest statement: %w", err)
	}
	if s.listLatestByStatusStmt, err = s.db.PrepareContext(ctx, qListLatestByStatus); err != nil {
		return fmt.Errorf("preparing list latest by status statement: %w", err)
	}
	if s.listHistoryStmt, err = s.db.PrepareContext(ctx, qListHistory); err != nil {
		return fmt.Errorf("preparing list history statement: %w", err)
	}

	return nil
}

func sanitizeLimitOffset(limit, offset int) (int, int) {
	if limit <= 0 {
		limit = defaultListLimit
	}
	if limit > maxListLimit {
		limit = maxListLimit
	}
	if offset < 0 {
		offset = 0
	}

	return limit, offset
}

func sanitizePayload(hc *HealthCheck) {
	if hc.Status == "" {
		hc.Status = "failed"
	}
	if hc.ObservedAt.IsZero() {
		hc.ObservedAt = time.Now().UTC()
	}
	if hc.Source == "" {
		hc.Source = "worker"
	}
	if len(hc.RawResult) == 0 {
		hc.RawResult = json.RawMessage(`{}`)
	}
}

func (s *Store) SaveHealthCheck(ctx context.Context, hc *HealthCheck) error {
	if s == nil || s.db == nil {
		return errors.New("store is not initialized")
	}
	if hc == nil {
		return errors.New("health check payload is nil")
	}
	if strings.TrimSpace(hc.NodeAddr) == "" {
		return errors.New("node address cannot be empty")
	}
	sanitizePayload(hc)

	opCtx, cancel := s.withTimeout(ctx)
	defer cancel()

	tx, err := s.db.BeginTx(opCtx, nil)
	if err != nil {
		return fmt.Errorf("starting transaction: %w", err)
	}
	defer func() {
		_ = tx.Rollback()
	}()

	insertStmt := tx.StmtContext(opCtx, s.insertHistoryStmt)
	upsertStmt := tx.StmtContext(opCtx, s.upsertLatestStmt)

	if err := insertStmt.QueryRowContext(
		opCtx,
		hc.NodeAddr,
		hc.Status,
		hc.FailurePhase,
		hc.ChainActive,
		hc.APIPortOpen,
		hc.SessionStarted,
		hc.HandshakeOK,
		hc.WGTunnelOK,
		hc.TCPOK,
		hc.UDPOK,
		hc.LatencyMS,
		hc.Price,
		hc.EndpointUsed,
		hc.Wallet,
		hc.Detail,
		hc.ObservedAt,
		hc.Source,
		[]byte(hc.RawResult),
	).Scan(&hc.ID); err != nil {
		return fmt.Errorf("inserting health check history: %w", err)
	}

	if _, err := upsertStmt.ExecContext(
		opCtx,
		hc.NodeAddr,
		hc.Status,
		hc.FailurePhase,
		hc.ChainActive,
		hc.APIPortOpen,
		hc.SessionStarted,
		hc.HandshakeOK,
		hc.WGTunnelOK,
		hc.TCPOK,
		hc.UDPOK,
		hc.LatencyMS,
		hc.Price,
		hc.EndpointUsed,
		hc.Wallet,
		hc.Detail,
		hc.ObservedAt,
		hc.Source,
		[]byte(hc.RawResult),
	); err != nil {
		return fmt.Errorf("upserting latest health check: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("committing transaction: %w", err)
	}

	return nil
}

func scanLatestRow(row scanner) (*HealthCheck, error) {
	item := &HealthCheck{}
	var raw []byte
	if err := row.Scan(
		&item.NodeAddr,
		&item.Status,
		&item.FailurePhase,
		&item.ChainActive,
		&item.APIPortOpen,
		&item.SessionStarted,
		&item.HandshakeOK,
		&item.WGTunnelOK,
		&item.TCPOK,
		&item.UDPOK,
		&item.LatencyMS,
		&item.Price,
		&item.EndpointUsed,
		&item.Wallet,
		&item.Detail,
		&item.ObservedAt,
		&item.Source,
		&raw,
		&item.UpdatedAt,
	); err != nil {
		return nil, err
	}
	item.RawResult = json.RawMessage(raw)

	return item, nil
}

func scanLatestRowLite(row scanner) (*HealthCheck, error) {
	item := &HealthCheck{}
	if err := row.Scan(
		&item.NodeAddr,
		&item.Status,
		&item.FailurePhase,
		&item.ChainActive,
		&item.APIPortOpen,
		&item.SessionStarted,
		&item.HandshakeOK,
		&item.WGTunnelOK,
		&item.TCPOK,
		&item.UDPOK,
		&item.LatencyMS,
		&item.EndpointUsed,
		&item.ObservedAt,
		&item.UpdatedAt,
	); err != nil {
		return nil, err
	}

	return item, nil
}

type scanner interface {
	Scan(dest ...interface{}) error
}

func (s *Store) GetLatestHealthCheck(ctx context.Context, nodeAddr string) (*HealthCheck, error) {
	if s == nil || s.db == nil {
		return nil, errors.New("store is not initialized")
	}
	if strings.TrimSpace(nodeAddr) == "" {
		return nil, errors.New("node address cannot be empty")
	}

	opCtx, cancel := s.withTimeout(ctx)
	defer cancel()

	row := s.getLatestStmt.QueryRowContext(opCtx, nodeAddr)
	item, err := scanLatestRow(row)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, fmt.Errorf("querying latest health check: %w", err)
	}

	return item, nil
}

func (s *Store) ListLatestHealthChecks(ctx context.Context, limit, offset int, status string) ([]HealthCheck, error) {
	if s == nil || s.db == nil {
		return nil, errors.New("store is not initialized")
	}

	limit, offset = sanitizeLimitOffset(limit, offset)
	status = strings.TrimSpace(status)

	opCtx, cancel := s.withTimeout(ctx)
	defer cancel()

	var (
		rows *sql.Rows
		err  error
	)
	if status != "" {
		rows, err = s.listLatestByStatusStmt.QueryContext(opCtx, status, limit, offset)
	} else {
		rows, err = s.listLatestStmt.QueryContext(opCtx, limit, offset)
	}
	if err != nil {
		return nil, fmt.Errorf("querying latest health checks: %w", err)
	}
	defer rows.Close()

	items := make([]HealthCheck, 0, limit)
	for rows.Next() {
		item, err := scanLatestRowLite(rows)
		if err != nil {
			return nil, fmt.Errorf("scanning latest health checks: %w", err)
		}
		items = append(items, *item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterating latest health checks rows: %w", err)
	}

	return items, nil
}

func (s *Store) ListHealthCheckHistory(ctx context.Context, nodeAddr string, limit int) ([]HealthCheck, error) {
	if s == nil || s.db == nil {
		return nil, errors.New("store is not initialized")
	}
	if strings.TrimSpace(nodeAddr) == "" {
		return nil, errors.New("node address cannot be empty")
	}
	limit, _ = sanitizeLimitOffset(limit, 0)

	opCtx, cancel := s.withTimeout(ctx)
	defer cancel()

	rows, err := s.listHistoryStmt.QueryContext(opCtx, nodeAddr, limit)
	if err != nil {
		return nil, fmt.Errorf("querying health checks history: %w", err)
	}
	defer rows.Close()

	items := make([]HealthCheck, 0, limit)
	for rows.Next() {
		var item HealthCheck
		if err := rows.Scan(
			&item.ID,
			&item.NodeAddr,
			&item.Status,
			&item.FailurePhase,
			&item.ChainActive,
			&item.APIPortOpen,
			&item.SessionStarted,
			&item.HandshakeOK,
			&item.WGTunnelOK,
			&item.TCPOK,
			&item.UDPOK,
			&item.LatencyMS,
			&item.EndpointUsed,
			&item.ObservedAt,
		); err != nil {
			return nil, fmt.Errorf("scanning health checks history: %w", err)
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterating health checks history rows: %w", err)
	}

	return items, nil
}
