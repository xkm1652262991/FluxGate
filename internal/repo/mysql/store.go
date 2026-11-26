// Package mysql implements production MySQL 8.0 persistence for all FluxGate repositories.
package mysql

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	_ "github.com/go-sql-driver/mysql"

	"github.com/xukunming/fluxgate/internal/domain"
)

// Store implements TenantRepo, APIKeyRepo, ChannelRepo, and LedgerRepo against MySQL 8.0.
type Store struct {
	db *sql.DB
}

// Open initializes a pooled MySQL *sql.DB connection and verifies connectivity.
func Open(ctx context.Context, dsn string, maxOpen, maxIdle int, connMaxLifetime time.Duration) (*sql.DB, error) {
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		return nil, fmt.Errorf("sql.Open mysql: %w", err)
	}
	if maxOpen > 0 {
		db.SetMaxOpenConns(maxOpen)
	}
	if maxIdle > 0 {
		db.SetMaxIdleConns(maxIdle)
	}
	if connMaxLifetime > 0 {
		db.SetConnMaxLifetime(connMaxLifetime)
	}
	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("ping mysql: %w", err)
	}
	return db, nil
}

// NewStore wraps an existing *sql.DB with FluxGate repository implementations.
func NewStore(db *sql.DB) *Store {
	return &Store{db: db}
}

type tenantRepoView struct{ s *Store }
type apiKeyRepoView struct{ s *Store }
type channelRepoView struct{ s *Store }
type ledgerRepoView struct{ s *Store }

func (s *Store) TenantRepo() domain.TenantRepo   { return tenantRepoView{s: s} }
func (s *Store) APIKeyRepo() domain.APIKeyRepo   { return apiKeyRepoView{s: s} }
func (s *Store) ChannelRepo() domain.ChannelRepo { return channelRepoView{s: s} }
func (s *Store) LedgerRepo() domain.LedgerRepo   { return ledgerRepoView{s: s} }

// --- TenantRepo ---

func (v tenantRepoView) GetByID(ctx context.Context, id uint64) (*domain.Tenant, error) {
	const q = `SELECT id, name, tier_group, status, total_quota, used_quota, rpm_limit, tpm_limit, max_inflight, created_at, updated_at FROM tenants WHERE id = ?`
	var t domain.Tenant
	err := v.s.db.QueryRowContext(ctx, q, id).Scan(
		&t.ID, &t.Name, &t.TierGroup, &t.Status, &t.TotalQuota, &t.UsedQuota,
		&t.RPMLimit, &t.TPMLimit, &t.MaxInflight, &t.CreatedAt, &t.UpdatedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &t, nil
}

func (v tenantRepoView) List(ctx context.Context) ([]domain.Tenant, error) {
	const q = `SELECT id, name, tier_group, status, total_quota, used_quota, rpm_limit, tpm_limit, max_inflight, created_at, updated_at FROM tenants ORDER BY id ASC`
	rows, err := v.s.db.QueryContext(ctx, q)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []domain.Tenant
	for rows.Next() {
		var t domain.Tenant
		if err := rows.Scan(
			&t.ID, &t.Name, &t.TierGroup, &t.Status, &t.TotalQuota, &t.UsedQuota,
			&t.RPMLimit, &t.TPMLimit, &t.MaxInflight, &t.CreatedAt, &t.UpdatedAt,
		); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (v tenantRepoView) Create(ctx context.Context, t *domain.Tenant) error {
	if t.TierGroup == "" {
		t.TierGroup = "default"
	}
	if t.Status == 0 {
		t.Status = domain.TenantStatusEnabled
	}
	if t.RPMLimit <= 0 {
		t.RPMLimit = 600
	}
	if t.TPMLimit <= 0 {
		t.TPMLimit = 500000
	}
	if t.MaxInflight <= 0 {
		t.MaxInflight = 50
	}

	tx, err := v.s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	res, err := tx.ExecContext(ctx,
		`INSERT INTO tenants (name, tier_group, status, total_quota, used_quota, rpm_limit, tpm_limit, max_inflight) VALUES (?, ?, ?, ?, 0, ?, ?, ?)`,
		t.Name, t.TierGroup, t.Status, t.TotalQuota, t.RPMLimit, t.TPMLimit, t.MaxInflight,
	)
	if err != nil {
		return err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return err
	}
	t.ID = uint64(id)

	if t.TotalQuota > 0 {
		reqID := fmt.Sprintf("tenant-init-%d", t.ID)
		if _, err := tx.ExecContext(ctx,
			`INSERT IGNORE INTO quota_ledger (request_id, tenant_id, api_key_id, event_type, delta_quota) VALUES (?, ?, 0, ?, ?)`,
			reqID, t.ID, domain.LedgerEventGrant, t.TotalQuota,
		); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	created, err := v.GetByID(ctx, t.ID)
	if err == nil && created != nil {
		*t = *created
	}
	return nil
}

func (v tenantRepoView) Update(ctx context.Context, t *domain.Tenant) error {
	res, err := v.s.db.ExecContext(ctx,
		`UPDATE tenants SET name = ?, tier_group = ?, status = ?, rpm_limit = ?, tpm_limit = ?, max_inflight = ? WHERE id = ?`,
		t.Name, t.TierGroup, t.Status, t.RPMLimit, t.TPMLimit, t.MaxInflight, t.ID,
	)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return domain.ErrNotFound("tenant not found")
	}
	updated, err := v.GetByID(ctx, t.ID)
	if err == nil && updated != nil {
		*t = *updated
	}
	return nil
}

func (v tenantRepoView) GrantQuota(ctx context.Context, tenantID uint64, requestID string, deltaQuota int64) error {
	tx, err := v.s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	res, err := tx.ExecContext(ctx,
		`INSERT IGNORE INTO quota_ledger (request_id, tenant_id, api_key_id, event_type, delta_quota) VALUES (?, ?, 0, ?, ?)`,
		requestID, tenantID, domain.LedgerEventGrant, deltaQuota,
	)
	if err != nil {
		return err
	}
	inserted, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if inserted == 0 {
		return tx.Commit()
	}

	upd, err := tx.ExecContext(ctx, `UPDATE tenants SET total_quota = total_quota + ? WHERE id = ?`, deltaQuota, tenantID)
	if err != nil {
		return err
	}
	affected, _ := upd.RowsAffected()
	if affected == 0 {
		return domain.ErrNotFound("tenant not found")
	}
	return tx.Commit()
}

// --- APIKeyRepo ---

func scanAPIKey(row interface{ Scan(...any) error }) (*domain.APIKey, error) {
	var k domain.APIKey
	var allowedRaw sql.NullString
	var exp sql.NullTime
	err := row.Scan(
		&k.ID, &k.TenantID, &k.Name, &k.KeyPrefix, &k.KeyHash, &k.Status,
		&k.QuotaLimit, &k.UsedQuota, &allowedRaw, &k.RPMLimit, &k.TPMLimit,
		&k.MaxInflight, &exp, &k.CreatedAt, &k.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	if allowedRaw.Valid && strings.TrimSpace(allowedRaw.String) != "" && allowedRaw.String != "null" {
		_ = json.Unmarshal([]byte(allowedRaw.String), &k.AllowedModels)
	}
	if exp.Valid {
		t := exp.Time
		k.ExpiresAt = &t
	}
	return &k, nil
}

const apiKeyCols = `id, tenant_id, name, key_prefix, key_hash, status, quota_limit, used_quota, allowed_models, rpm_limit, tpm_limit, max_inflight, expires_at, created_at, updated_at`

func (v apiKeyRepoView) GetByID(ctx context.Context, id uint64) (*domain.APIKey, error) {
	k, err := scanAPIKey(v.s.db.QueryRowContext(ctx, `SELECT `+apiKeyCols+` FROM api_keys WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return k, err
}

func (v apiKeyRepoView) GetByHash(ctx context.Context, keyHash string) (*domain.APIKey, error) {
	k, err := scanAPIKey(v.s.db.QueryRowContext(ctx, `SELECT `+apiKeyCols+` FROM api_keys WHERE key_hash = ?`, keyHash))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return k, err
}

func (v apiKeyRepoView) List(ctx context.Context, tenantID uint64) ([]domain.APIKey, error) {
	query := `SELECT ` + apiKeyCols + ` FROM api_keys`
	var args []any
	if tenantID > 0 {
		query += ` WHERE tenant_id = ?`
		args = append(args, tenantID)
	}
	query += ` ORDER BY id ASC`

	rows, err := v.s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []domain.APIKey
	for rows.Next() {
		k, err := scanAPIKey(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *k)
	}
	return out, rows.Err()
}

func (v apiKeyRepoView) Create(ctx context.Context, k *domain.APIKey) error {
	if k.Status == 0 {
		k.Status = domain.APIKeyStatusEnabled
	}
	if k.RPMLimit <= 0 {
		k.RPMLimit = 120
	}
	if k.TPMLimit <= 0 {
		k.TPMLimit = 100000
	}
	if k.MaxInflight <= 0 {
		k.MaxInflight = 20
	}
	var allowedJSON any
	if len(k.AllowedModels) > 0 {
		b, err := json.Marshal(k.AllowedModels)
		if err != nil {
			return err
		}
		allowedJSON = string(b)
	}
	res, err := v.s.db.ExecContext(ctx,
		`INSERT INTO api_keys (tenant_id, name, key_prefix, key_hash, status, quota_limit, used_quota, allowed_models, rpm_limit, tpm_limit, max_inflight, expires_at)
		 VALUES (?, ?, ?, ?, ?, ?, 0, ?, ?, ?, ?, ?)`,
		k.TenantID, k.Name, k.KeyPrefix, k.KeyHash, k.Status, k.QuotaLimit,
		allowedJSON, k.RPMLimit, k.TPMLimit, k.MaxInflight, k.ExpiresAt,
	)
	if err != nil {
		return err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return err
	}
	k.ID = uint64(id)
	created, err := v.GetByID(ctx, k.ID)
	if err == nil && created != nil {
		*k = *created
	}
	return nil
}

func (v apiKeyRepoView) Update(ctx context.Context, k *domain.APIKey) error {
	var allowedJSON any
	if len(k.AllowedModels) > 0 {
		b, err := json.Marshal(k.AllowedModels)
		if err != nil {
			return err
		}
		allowedJSON = string(b)
	}
	res, err := v.s.db.ExecContext(ctx,
		`UPDATE api_keys SET name = ?, status = ?, quota_limit = ?, allowed_models = ?, rpm_limit = ?, tpm_limit = ?, max_inflight = ?, expires_at = ? WHERE id = ?`,
		k.Name, k.Status, k.QuotaLimit, allowedJSON, k.RPMLimit, k.TPMLimit, k.MaxInflight, k.ExpiresAt, k.ID,
	)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return domain.ErrNotFound("api key not found")
	}
	updated, err := v.GetByID(ctx, k.ID)
	if err == nil && updated != nil {
		*k = *updated
	}
	return nil
}

func (v apiKeyRepoView) Delete(ctx context.Context, id uint64) error {
	res, err := v.s.db.ExecContext(ctx, `DELETE FROM api_keys WHERE id = ?`, id)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return domain.ErrNotFound("api key not found")
	}
	return nil
}

// --- ChannelRepo ---

const channelCols = `id, name, provider_type, base_url, api_key_cipher, models, model_mapping, tier_groups, priority, weight, status, trip_reason, created_at, updated_at`

func scanChannel(row interface{ Scan(...any) error }) (*domain.Channel, error) {
	var ch domain.Channel
	var modelsRaw, mappingRaw, groupsRaw sql.NullString
	err := row.Scan(
		&ch.ID, &ch.Name, &ch.ProviderType, &ch.BaseURL, &ch.APIKeyCipher,
		&modelsRaw, &mappingRaw, &groupsRaw,
		&ch.Priority, &ch.Weight, &ch.Status, &ch.TripReason,
		&ch.CreatedAt, &ch.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	if modelsRaw.Valid && modelsRaw.String != "" {
		_ = json.Unmarshal([]byte(modelsRaw.String), &ch.Models)
	}
	if mappingRaw.Valid && mappingRaw.String != "" && mappingRaw.String != "null" {
		_ = json.Unmarshal([]byte(mappingRaw.String), &ch.ModelMapping)
	}
	if groupsRaw.Valid && groupsRaw.String != "" {
		_ = json.Unmarshal([]byte(groupsRaw.String), &ch.TierGroups)
	}
	return &ch, nil
}

func (v channelRepoView) GetByID(ctx context.Context, id uint64) (*domain.Channel, error) {
	ch, err := scanChannel(v.s.db.QueryRowContext(ctx, `SELECT `+channelCols+` FROM channels WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return ch, err
}

func (v channelRepoView) List(ctx context.Context) ([]domain.Channel, error) {
	rows, err := v.s.db.QueryContext(ctx, `SELECT `+channelCols+` FROM channels ORDER BY priority DESC, id ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []domain.Channel
	for rows.Next() {
		ch, err := scanChannel(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *ch)
	}
	return out, rows.Err()
}

func (v channelRepoView) ListEnabledAbilities(ctx context.Context) ([]domain.ChannelAbility, error) {
	const q = `SELECT id, tier_group, model, channel_id, enabled, priority, weight FROM channel_abilities WHERE enabled = 1 ORDER BY priority DESC, channel_id ASC`
	rows, err := v.s.db.QueryContext(ctx, q)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []domain.ChannelAbility
	for rows.Next() {
		var ab domain.ChannelAbility
		if err := rows.Scan(&ab.ID, &ab.TierGroup, &ab.Model, &ab.ChannelID, &ab.Enabled, &ab.Priority, &ab.Weight); err != nil {
			return nil, err
		}
		out = append(out, ab)
	}
	return out, rows.Err()
}

func syncChannelAbilitiesTx(ctx context.Context, tx *sql.Tx, ch *domain.Channel) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM channel_abilities WHERE channel_id = ?`, ch.ID); err != nil {
		return err
	}
	groups := ch.TierGroups
	if len(groups) == 0 {
		groups = []string{"default"}
	}
	enabled := ch.Status == domain.ChannelStatusEnabled
	seen := make(map[string]struct{})
	for _, g := range groups {
		for _, m := range ch.Models {
			k := g + "\x00" + m
			if _, ok := seen[k]; ok {
				continue
			}
			seen[k] = struct{}{}
			if _, err := tx.ExecContext(ctx,
				`INSERT INTO channel_abilities (tier_group, model, channel_id, enabled, priority, weight) VALUES (?, ?, ?, ?, ?, ?)`,
				g, m, ch.ID, enabled, ch.Priority, ch.Weight,
			); err != nil {
				return err
			}
		}
	}
	return nil
}

func (v channelRepoView) Create(ctx context.Context, ch *domain.Channel) error {
	if ch.Status == 0 {
		ch.Status = domain.ChannelStatusEnabled
	}
	if ch.Weight <= 0 {
		ch.Weight = 100
	}
	if len(ch.TierGroups) == 0 {
		ch.TierGroups = []string{"default"}
	}

	modelsB, err := json.Marshal(ch.Models)
	if err != nil {
		return err
	}
	groupsB, err := json.Marshal(ch.TierGroups)
	if err != nil {
		return err
	}
	var mappingJSON any
	if len(ch.ModelMapping) > 0 {
		b, err := json.Marshal(ch.ModelMapping)
		if err != nil {
			return err
		}
		mappingJSON = string(b)
	}

	tx, err := v.s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	res, err := tx.ExecContext(ctx,
		`INSERT INTO channels (name, provider_type, base_url, api_key_cipher, models, model_mapping, tier_groups, priority, weight, status, trip_reason)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		ch.Name, ch.ProviderType, ch.BaseURL, ch.APIKeyCipher, string(modelsB), mappingJSON,
		string(groupsB), ch.Priority, ch.Weight, ch.Status, ch.TripReason,
	)
	if err != nil {
		return err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return err
	}
	ch.ID = uint64(id)
	if err := syncChannelAbilitiesTx(ctx, tx, ch); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	created, err := v.GetByID(ctx, ch.ID)
	if err == nil && created != nil {
		*ch = *created
	}
	return nil
}

func (v channelRepoView) Update(ctx context.Context, ch *domain.Channel) error {
	modelsB, err := json.Marshal(ch.Models)
	if err != nil {
		return err
	}
	groupsB, err := json.Marshal(ch.TierGroups)
	if err != nil {
		return err
	}
	var mappingJSON any
	if len(ch.ModelMapping) > 0 {
		b, err := json.Marshal(ch.ModelMapping)
		if err != nil {
			return err
		}
		mappingJSON = string(b)
	}

	tx, err := v.s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	res, err := tx.ExecContext(ctx,
		`UPDATE channels SET name = ?, provider_type = ?, base_url = ?, api_key_cipher = ?, models = ?, model_mapping = ?, tier_groups = ?, priority = ?, weight = ?, status = ?, trip_reason = ? WHERE id = ?`,
		ch.Name, ch.ProviderType, ch.BaseURL, ch.APIKeyCipher, string(modelsB), mappingJSON,
		string(groupsB), ch.Priority, ch.Weight, ch.Status, ch.TripReason, ch.ID,
	)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return domain.ErrNotFound("channel not found")
	}
	if err := syncChannelAbilitiesTx(ctx, tx, ch); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	updated, err := v.GetByID(ctx, ch.ID)
	if err == nil && updated != nil {
		*ch = *updated
	}
	return nil
}

func (v channelRepoView) Delete(ctx context.Context, id uint64) error {
	tx, err := v.s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, `DELETE FROM channel_abilities WHERE channel_id = ?`, id); err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx, `DELETE FROM channels WHERE id = ?`, id)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return domain.ErrNotFound("channel not found")
	}
	return tx.Commit()
}

func (v channelRepoView) MarkHardTripped(ctx context.Context, channelID uint64, reason string) error {
	tx, err := v.s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, `UPDATE channels SET status = ?, trip_reason = ? WHERE id = ?`, domain.ChannelStatusHardTripped, reason, channelID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE channel_abilities SET enabled = 0 WHERE channel_id = ?`, channelID); err != nil {
		return err
	}
	return tx.Commit()
}

func (v channelRepoView) ResetBreaker(ctx context.Context, channelID uint64) error {
	tx, err := v.s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	res, err := tx.ExecContext(ctx, `UPDATE channels SET status = ?, trip_reason = '' WHERE id = ?`, domain.ChannelStatusEnabled, channelID)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return domain.ErrNotFound("channel not found")
	}
	if _, err := tx.ExecContext(ctx, `UPDATE channel_abilities SET enabled = 1 WHERE channel_id = ?`, channelID); err != nil {
		return err
	}
	return tx.Commit()
}

// --- LedgerRepo ---

func (v ledgerRepoView) BatchPersistUsage(ctx context.Context, events []domain.UsageSettledEvent) error {
	if len(events) == 0 {
		return nil
	}

	tx, err := v.s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	// 1. Idempotent batch insert into usage_logs.
	logPlaceholders := make([]string, 0, len(events))
	logArgs := make([]any, 0, len(events)*18)
	for _, ev := range events {
		createdAt := ev.CreatedAt
		if createdAt.IsZero() {
			createdAt = time.Now().UTC()
		}
		logPlaceholders = append(logPlaceholders, "(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)")
		logArgs = append(logArgs,
			ev.RequestID, ev.TenantID, ev.APIKeyID, ev.ChannelID, ev.ProviderType,
			ev.RequestedModel, ev.ActualModel, ev.IsStream, ev.StatusCode,
			ev.PromptTokens, ev.CompletionTokens, ev.ReservedQuota, ev.CostQuota,
			ev.TTFTMs, ev.TotalLatencyMs, ev.RetryCount, ev.FinishStatus, ev.ErrorCode, createdAt,
		)
	}
	logSQL := `INSERT IGNORE INTO usage_logs (
		request_id, tenant_id, api_key_id, channel_id, provider_type,
		requested_model, actual_model, is_stream, status_code,
		prompt_tokens, completion_tokens, reserved_quota, cost_quota,
		ttft_ms, total_latency_ms, retry_count, finish_status, error_code, created_at
	) VALUES ` + strings.Join(logPlaceholders, ",")
	if _, err := tx.ExecContext(ctx, logSQL, logArgs...); err != nil {
		return err
	}

	// 2. Idempotent ledger insertion and per-tenant / per-key delta aggregation.
	ledgerStmt, err := tx.PrepareContext(ctx,
		`INSERT IGNORE INTO quota_ledger (request_id, tenant_id, api_key_id, event_type, delta_quota, prompt_tokens, completion_tokens, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
	)
	if err != nil {
		return err
	}
	defer ledgerStmt.Close()

	tenantDeltas := make(map[uint64]int64)
	keyDeltas := make(map[uint64]int64)
	for _, ev := range events {
		if ev.CostQuota <= 0 {
			continue
		}
		createdAt := ev.CreatedAt
		if createdAt.IsZero() {
			createdAt = time.Now().UTC()
		}
		res, err := ledgerStmt.ExecContext(ctx,
			ev.RequestID, ev.TenantID, ev.APIKeyID, domain.LedgerEventConsume,
			-ev.CostQuota, ev.PromptTokens, ev.CompletionTokens, createdAt,
		)
		if err != nil {
			return err
		}
		affected, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if affected > 0 {
			tenantDeltas[ev.TenantID] += ev.CostQuota
			if ev.APIKeyID > 0 {
				keyDeltas[ev.APIKeyID] += ev.CostQuota
			}
		}
	}

	for tid, delta := range tenantDeltas {
		if _, err := tx.ExecContext(ctx, `UPDATE tenants SET used_quota = used_quota + ? WHERE id = ?`, delta, tid); err != nil {
			return err
		}
	}
	for kid, delta := range keyDeltas {
		if _, err := tx.ExecContext(ctx, `UPDATE api_keys SET used_quota = used_quota + ? WHERE id = ?`, delta, kid); err != nil {
			return err
		}
	}

	return tx.Commit()
}

func (v ledgerRepoView) HasUsageLog(ctx context.Context, requestID string) (bool, error) {
	var dummy int
	err := v.s.db.QueryRowContext(ctx, `SELECT 1 FROM usage_logs WHERE request_id = ? LIMIT 1`, requestID).Scan(&dummy)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

func (v ledgerRepoView) GetUsageLogByRequestID(ctx context.Context, requestID string) (*domain.UsageLog, error) {
	const q = `SELECT id, request_id, tenant_id, api_key_id, channel_id, provider_type, requested_model, actual_model, is_stream, status_code, prompt_tokens, completion_tokens, reserved_quota, cost_quota, ttft_ms, total_latency_ms, retry_count, finish_status, error_code, created_at FROM usage_logs WHERE request_id = ? LIMIT 1`
	var u domain.UsageLog
	err := v.s.db.QueryRowContext(ctx, q, requestID).Scan(
		&u.ID, &u.RequestID, &u.TenantID, &u.APIKeyID, &u.ChannelID, &u.ProviderType,
		&u.RequestedModel, &u.ActualModel, &u.IsStream, &u.StatusCode,
		&u.PromptTokens, &u.CompletionTokens, &u.ReservedQuota, &u.CostQuota,
		&u.TTFTMs, &u.TotalLatencyMs, &u.RetryCount, &u.FinishStatus, &u.ErrorCode, &u.CreatedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &u, nil
}

func (v ledgerRepoView) ListUsageLogs(ctx context.Context, filter domain.UsageLogFilter) ([]domain.UsageLog, error) {
	limit := filter.Limit
	if limit <= 0 || limit > 500 {
		limit = 50
	}
	var conds []string
	var args []any
	if filter.TenantID > 0 {
		conds = append(conds, "tenant_id = ?")
		args = append(args, filter.TenantID)
	}
	if filter.ChannelID > 0 {
		conds = append(conds, "channel_id = ?")
		args = append(args, filter.ChannelID)
	}
	query := `SELECT id, request_id, tenant_id, api_key_id, channel_id, provider_type, requested_model, actual_model, is_stream, status_code, prompt_tokens, completion_tokens, reserved_quota, cost_quota, ttft_ms, total_latency_ms, retry_count, finish_status, error_code, created_at FROM usage_logs`
	if len(conds) > 0 {
		query += " WHERE " + strings.Join(conds, " AND ")
	}
	query += " ORDER BY id DESC LIMIT ?"
	args = append(args, limit)

	rows, err := v.s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []domain.UsageLog
	for rows.Next() {
		var u domain.UsageLog
		if err := rows.Scan(
			&u.ID, &u.RequestID, &u.TenantID, &u.APIKeyID, &u.ChannelID, &u.ProviderType,
			&u.RequestedModel, &u.ActualModel, &u.IsStream, &u.StatusCode,
			&u.PromptTokens, &u.CompletionTokens, &u.ReservedQuota, &u.CostQuota,
			&u.TTFTMs, &u.TotalLatencyMs, &u.RetryCount, &u.FinishStatus, &u.ErrorCode, &u.CreatedAt,
		); err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

func (v ledgerRepoView) ListLedgerEntries(ctx context.Context, tenantID uint64, limit int) ([]domain.QuotaLedgerEntry, error) {
	if limit <= 0 || limit > 500 {
		limit = 50
	}
	query := `SELECT id, request_id, tenant_id, api_key_id, event_type, delta_quota, prompt_tokens, completion_tokens, created_at FROM quota_ledger`
	var args []any
	if tenantID > 0 {
		query += " WHERE tenant_id = ?"
		args = append(args, tenantID)
	}
	query += " ORDER BY id DESC LIMIT ?"
	args = append(args, limit)

	rows, err := v.s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []domain.QuotaLedgerEntry
	for rows.Next() {
		var e domain.QuotaLedgerEntry
		if err := rows.Scan(&e.ID, &e.RequestID, &e.TenantID, &e.APIKeyID, &e.EventType, &e.DeltaQuota, &e.PromptTokens, &e.CompletionTokens, &e.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func (v ledgerRepoView) AggregateOverview(ctx context.Context, since time.Time) (*domain.MetricsOverview, error) {
	const q = `SELECT channel_id, provider_type, status_code, prompt_tokens, completion_tokens, cost_quota, ttft_ms, created_at FROM usage_logs WHERE created_at >= ?`
	rows, err := v.s.db.QueryContext(ctx, q, since)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var samples []domain.MetricSample
	for rows.Next() {
		var s domain.MetricSample
		if err := rows.Scan(&s.ChannelID, &s.ProviderType, &s.StatusCode, &s.PromptTokens, &s.CompletionTokens, &s.CostQuota, &s.TTFTMs, &s.CreatedAt); err != nil {
			return nil, err
		}
		samples = append(samples, s)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return domain.ComputeMetricsOverview(samples, since), nil
}
