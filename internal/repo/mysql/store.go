// Package mysql implements production MySQL 8.0 persistence for all FluxGate repositories.
package mysql

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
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
	if !strings.Contains(dsn, "clientFoundRows=") {
		if strings.Contains(dsn, "?") {
			dsn += "&clientFoundRows=true"
		} else {
			dsn += "?clientFoundRows=true"
		}
	}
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
type credentialRepoView struct{ s *Store }
type channelRepoView struct{ s *Store }
type ledgerRepoView struct{ s *Store }
type pricingRepoView struct{ s *Store }
type alertRepoView struct{ s *Store }

func (s *Store) TenantRepo() domain.TenantRepo         { return tenantRepoView{s: s} }
func (s *Store) APIKeyRepo() domain.APIKeyRepo         { return apiKeyRepoView{s: s} }
func (s *Store) CredentialRepo() domain.CredentialRepo { return credentialRepoView{s: s} }
func (s *Store) ChannelRepo() domain.ChannelRepo       { return channelRepoView{s: s} }
func (s *Store) LedgerRepo() domain.LedgerRepo        { return ledgerRepoView{s: s} }
func (s *Store) PricingRepo() domain.ModelPricingRepo { return pricingRepoView{s: s} }
func (s *Store) AlertRepo() domain.AlertRepo          { return alertRepoView{s: s} }

// --- TenantRepo ---

const tenantCols = `id, name, tier_group, status, total_quota, used_quota, rpm_limit, tpm_limit, max_inflight, budget_period, budget_limit_quota, budget_used_quota, budget_period_key, created_at, updated_at`

func scanTenant(row interface{ Scan(...any) error }) (*domain.Tenant, error) {
	var t domain.Tenant
	err := row.Scan(
		&t.ID, &t.Name, &t.TierGroup, &t.Status, &t.TotalQuota, &t.UsedQuota,
		&t.RPMLimit, &t.TPMLimit, &t.MaxInflight,
		&t.BudgetPeriod, &t.BudgetLimitQuota, &t.BudgetUsedQuota, &t.BudgetPeriodKey,
		&t.CreatedAt, &t.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	if p := domain.NormalizeBudgetPeriod(t.BudgetPeriod); p != "" {
		t.BudgetPeriod = p
	} else {
		t.BudgetPeriod = domain.BudgetPeriodNone
	}
	return &t, nil
}

func (v tenantRepoView) GetByID(ctx context.Context, id uint64) (*domain.Tenant, error) {
	t, err := scanTenant(v.s.db.QueryRowContext(ctx, `SELECT `+tenantCols+` FROM tenants WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return t, err
}

func (v tenantRepoView) List(ctx context.Context) ([]domain.Tenant, error) {
	rows, err := v.s.db.QueryContext(ctx, `SELECT `+tenantCols+` FROM tenants ORDER BY id ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []domain.Tenant
	for rows.Next() {
		t, err := scanTenant(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *t)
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
	if p := domain.NormalizeBudgetPeriod(t.BudgetPeriod); p != "" {
		t.BudgetPeriod = p
	} else {
		t.BudgetPeriod = domain.BudgetPeriodNone
	}
	if t.BudgetLimitQuota < 0 {
		t.BudgetLimitQuota = 0
	}

	tx, err := v.s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	res, err := tx.ExecContext(ctx,
		`INSERT INTO tenants (name, tier_group, status, total_quota, used_quota, rpm_limit, tpm_limit, max_inflight, budget_period, budget_limit_quota, budget_used_quota, budget_period_key) VALUES (?, ?, ?, ?, 0, ?, ?, ?, ?, ?, 0, '')`,
		t.Name, t.TierGroup, t.Status, t.TotalQuota, t.RPMLimit, t.TPMLimit, t.MaxInflight, t.BudgetPeriod, t.BudgetLimitQuota,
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
	period := domain.NormalizeBudgetPeriod(t.BudgetPeriod)
	if period == "" {
		period = domain.BudgetPeriodNone
	}
	limitQuota := max(int64(0), t.BudgetLimitQuota)
	res, err := v.s.db.ExecContext(ctx,
		`UPDATE tenants
		 SET name = ?, tier_group = ?, status = ?, rpm_limit = ?, tpm_limit = ?, max_inflight = ?,
		     budget_used_quota = CASE WHEN budget_period <> ? THEN 0 ELSE budget_used_quota END,
		     budget_period_key = CASE WHEN budget_period <> ? THEN '' ELSE budget_period_key END,
		     budget_period = ?, budget_limit_quota = ?
		 WHERE id = ?`,
		t.Name, t.TierGroup, t.Status, t.RPMLimit, t.TPMLimit, t.MaxInflight,
		period, period, period, limitQuota, t.ID,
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
	var cipherRaw, allowedRaw sql.NullString
	var exp sql.NullTime
	err := row.Scan(
		&k.ID, &k.TenantID, &k.Name, &k.KeyPrefix, &k.KeyHash, &cipherRaw, &k.Status,
		&k.QuotaLimit, &k.UsedQuota, &allowedRaw, &k.RPMLimit, &k.TPMLimit,
		&k.MaxInflight, &k.BudgetPeriod, &k.BudgetLimitQuota, &k.BudgetUsedQuota, &k.BudgetPeriodKey,
		&exp, &k.CreatedAt, &k.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	if cipherRaw.Valid {
		k.KeyCipher = strings.TrimSpace(cipherRaw.String)
		k.CanReveal = k.KeyCipher != ""
	}
	if p := domain.NormalizeBudgetPeriod(k.BudgetPeriod); p != "" {
		k.BudgetPeriod = p
	} else {
		k.BudgetPeriod = domain.BudgetPeriodNone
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

const apiKeyCols = `id, tenant_id, name, key_prefix, key_hash, key_cipher, status, quota_limit, used_quota, allowed_models, rpm_limit, tpm_limit, max_inflight, budget_period, budget_limit_quota, budget_used_quota, budget_period_key, expires_at, created_at, updated_at`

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
	if p := domain.NormalizeBudgetPeriod(k.BudgetPeriod); p != "" {
		k.BudgetPeriod = p
	} else {
		k.BudgetPeriod = domain.BudgetPeriodNone
	}
	if k.BudgetLimitQuota < 0 {
		k.BudgetLimitQuota = 0
	}
	var allowedJSON any
	if len(k.AllowedModels) > 0 {
		b, err := json.Marshal(k.AllowedModels)
		if err != nil {
			return err
		}
		allowedJSON = string(b)
	}
	var keyCipher any
	if strings.TrimSpace(k.KeyCipher) != "" {
		keyCipher = strings.TrimSpace(k.KeyCipher)
	}
	res, err := v.s.db.ExecContext(ctx,
		`INSERT INTO api_keys (tenant_id, name, key_prefix, key_hash, key_cipher, status, quota_limit, used_quota, allowed_models, rpm_limit, tpm_limit, max_inflight, budget_period, budget_limit_quota, budget_used_quota, budget_period_key, expires_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, 0, ?, ?, ?, ?, ?, ?, 0, '', ?)`,
		k.TenantID, k.Name, k.KeyPrefix, k.KeyHash, keyCipher, k.Status, k.QuotaLimit,
		allowedJSON, k.RPMLimit, k.TPMLimit, k.MaxInflight, k.BudgetPeriod, k.BudgetLimitQuota, k.ExpiresAt,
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
	period := domain.NormalizeBudgetPeriod(k.BudgetPeriod)
	if period == "" {
		period = domain.BudgetPeriodNone
	}
	limitQuota := max(int64(0), k.BudgetLimitQuota)
	var keyCipher any
	if strings.TrimSpace(k.KeyCipher) != "" {
		keyCipher = strings.TrimSpace(k.KeyCipher)
	}
	res, err := v.s.db.ExecContext(ctx,
		`UPDATE api_keys
		 SET name = ?, key_prefix = ?, key_hash = ?, key_cipher = ?, status = ?, quota_limit = ?, allowed_models = ?, rpm_limit = ?, tpm_limit = ?, max_inflight = ?,
		     budget_used_quota = CASE WHEN budget_period <> ? THEN 0 ELSE budget_used_quota END,
		     budget_period_key = CASE WHEN budget_period <> ? THEN '' ELSE budget_period_key END,
		     budget_period = ?, budget_limit_quota = ?, expires_at = ?
		 WHERE id = ?`,
		k.Name, k.KeyPrefix, k.KeyHash, keyCipher, k.Status, k.QuotaLimit, allowedJSON, k.RPMLimit, k.TPMLimit, k.MaxInflight,
		period, period, period, limitQuota, k.ExpiresAt, k.ID,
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

const channelSelectFrom = `SELECT c.id, c.name, c.credential_id, COALESCE(pc.name, ''), c.vendor, c.region, c.api_version, c.provider_type, c.base_url, IF(c.credential_id > 0 AND pc.id IS NOT NULL, pc.api_key_cipher, c.api_key_cipher), pc.extra_headers, c.models, c.model_mapping, c.tier_groups, c.priority, c.weight, c.status, c.trip_reason, c.created_at, c.updated_at FROM channels c LEFT JOIN provider_credentials pc ON c.credential_id = pc.id`

func scanChannel(row interface{ Scan(...any) error }) (*domain.Channel, error) {
	var ch domain.Channel
	var extraHdrRaw, modelsRaw, mappingRaw, groupsRaw sql.NullString
	err := row.Scan(
		&ch.ID, &ch.Name, &ch.CredentialID, &ch.CredentialName,
		&ch.Vendor, &ch.Region, &ch.APIVersion, &ch.ProviderType, &ch.BaseURL, &ch.APIKeyCipher,
		&extraHdrRaw, &modelsRaw, &mappingRaw, &groupsRaw,
		&ch.Priority, &ch.Weight, &ch.Status, &ch.TripReason,
		&ch.CreatedAt, &ch.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	ch.Vendor = domain.NormalizeVendor(ch.Vendor, ch.ProviderType)
	if extraHdrRaw.Valid && extraHdrRaw.String != "" && extraHdrRaw.String != "null" {
		_ = json.Unmarshal([]byte(extraHdrRaw.String), &ch.ExtraHeaders)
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
	ch, err := scanChannel(v.s.db.QueryRowContext(ctx, channelSelectFrom+` WHERE c.id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return ch, err
}

func (v channelRepoView) List(ctx context.Context) ([]domain.Channel, error) {
	rows, err := v.s.db.QueryContext(ctx, channelSelectFrom+` ORDER BY c.priority DESC, c.id ASC`)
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
	ch.Vendor = domain.NormalizeVendor(ch.Vendor, ch.ProviderType)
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
		`INSERT INTO channels (name, credential_id, vendor, region, api_version, provider_type, base_url, api_key_cipher, models, model_mapping, tier_groups, priority, weight, status, trip_reason)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		ch.Name, ch.CredentialID, ch.Vendor, ch.Region, ch.APIVersion, ch.ProviderType, ch.BaseURL, ch.APIKeyCipher, string(modelsB), mappingJSON,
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
	ch.Vendor = domain.NormalizeVendor(ch.Vendor, ch.ProviderType)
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
		`UPDATE channels SET name = ?, credential_id = ?, vendor = ?, region = ?, api_version = ?, provider_type = ?, base_url = ?, api_key_cipher = ?, models = ?, model_mapping = ?, tier_groups = ?, priority = ?, weight = ?, status = ?, trip_reason = ? WHERE id = ?`,
		ch.Name, ch.CredentialID, ch.Vendor, ch.Region, ch.APIVersion, ch.ProviderType, ch.BaseURL, ch.APIKeyCipher, string(modelsB), mappingJSON,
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
	logArgs := make([]any, 0, len(events)*24)
	for _, ev := range events {
		createdAt := ev.CreatedAt
		if createdAt.IsZero() {
			createdAt = time.Now().UTC()
		}
		endpoint := ev.Endpoint
		if endpoint == "" {
			endpoint = "/v1/chat/completions"
		}
		var attemptsJSON any
		if len(ev.Attempts) > 0 {
			if b, jErr := json.Marshal(ev.Attempts); jErr == nil {
				attemptsJSON = string(b)
			}
		}
		logPlaceholders = append(logPlaceholders, "(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)")
		logArgs = append(logArgs,
			ev.RequestID, ev.TenantID, ev.APIKeyID, endpoint, ev.ChannelID, ev.ProviderType,
			ev.RequestedModel, ev.ActualModel, ev.IsStream, ev.StatusCode,
			ev.PromptTokens, ev.CompletionTokens, ev.ReservedQuota, ev.CostQuota,
			ev.TTFTMs, ev.TotalLatencyMs, ev.RetryCount, ev.FinishStatus, ev.ErrorCode,
			ev.ErrorDetail, ev.RequestSummary, ev.ResponseSummary, attemptsJSON, createdAt,
		)
	}
	// Allow a real settled event to replace an earlier zero-cost 'reconciled' orphan placeholder,
	// while keeping already-settled usage_logs rows immutable.
	logSQL := `INSERT INTO usage_logs (
		request_id, tenant_id, api_key_id, endpoint, channel_id, provider_type,
		requested_model, actual_model, is_stream, status_code,
		prompt_tokens, completion_tokens, reserved_quota, cost_quota,
		ttft_ms, total_latency_ms, retry_count, finish_status, error_code,
		error_detail, request_summary, response_summary, attempts_json, created_at
	) VALUES ` + strings.Join(logPlaceholders, ",") + `
	ON DUPLICATE KEY UPDATE
		endpoint         = IF(finish_status = 'reconciled' AND VALUES(finish_status) <> 'reconciled', VALUES(endpoint), endpoint),
		channel_id       = IF(finish_status = 'reconciled' AND VALUES(finish_status) <> 'reconciled', VALUES(channel_id), channel_id),
		provider_type    = IF(finish_status = 'reconciled' AND VALUES(finish_status) <> 'reconciled', VALUES(provider_type), provider_type),
		requested_model  = IF(finish_status = 'reconciled' AND VALUES(finish_status) <> 'reconciled', VALUES(requested_model), requested_model),
		actual_model     = IF(finish_status = 'reconciled' AND VALUES(finish_status) <> 'reconciled', VALUES(actual_model), actual_model),
		is_stream        = IF(finish_status = 'reconciled' AND VALUES(finish_status) <> 'reconciled', VALUES(is_stream), is_stream),
		status_code      = IF(finish_status = 'reconciled' AND VALUES(finish_status) <> 'reconciled', VALUES(status_code), status_code),
		prompt_tokens    = IF(finish_status = 'reconciled' AND VALUES(finish_status) <> 'reconciled', VALUES(prompt_tokens), prompt_tokens),
		completion_tokens= IF(finish_status = 'reconciled' AND VALUES(finish_status) <> 'reconciled', VALUES(completion_tokens), completion_tokens),
		reserved_quota   = IF(finish_status = 'reconciled' AND VALUES(finish_status) <> 'reconciled', VALUES(reserved_quota), reserved_quota),
		ttft_ms          = IF(finish_status = 'reconciled' AND VALUES(finish_status) <> 'reconciled', VALUES(ttft_ms), ttft_ms),
		total_latency_ms = IF(finish_status = 'reconciled' AND VALUES(finish_status) <> 'reconciled', VALUES(total_latency_ms), total_latency_ms),
		retry_count      = IF(finish_status = 'reconciled' AND VALUES(finish_status) <> 'reconciled', VALUES(retry_count), retry_count),
		error_code       = IF(finish_status = 'reconciled' AND VALUES(finish_status) <> 'reconciled', VALUES(error_code), error_code),
		error_detail     = IF(finish_status = 'reconciled' AND VALUES(finish_status) <> 'reconciled', VALUES(error_detail), error_detail),
		request_summary  = IF(finish_status = 'reconciled' AND VALUES(finish_status) <> 'reconciled', VALUES(request_summary), request_summary),
		response_summary = IF(finish_status = 'reconciled' AND VALUES(finish_status) <> 'reconciled', VALUES(response_summary), response_summary),
		attempts_json    = IF(finish_status = 'reconciled' AND VALUES(finish_status) <> 'reconciled', VALUES(attempts_json), attempts_json),
		cost_quota       = IF(finish_status = 'reconciled' AND VALUES(finish_status) <> 'reconciled', VALUES(cost_quota), cost_quota),
		finish_status    = IF(finish_status = 'reconciled' AND VALUES(finish_status) <> 'reconciled', VALUES(finish_status), finish_status)`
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

	type usageBucketKey struct {
		id       uint64
		dayWin   string
		monthWin string
	}
	tenantDeltas := make(map[usageBucketKey]int64)
	keyDeltas := make(map[usageBucketKey]int64)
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
			dayWin := domain.BudgetWindowKey(domain.BudgetPeriodDaily, createdAt)
			monthWin := domain.BudgetWindowKey(domain.BudgetPeriodMonthly, createdAt)
			tenantDeltas[usageBucketKey{id: ev.TenantID, dayWin: dayWin, monthWin: monthWin}] += ev.CostQuota
			if ev.APIKeyID > 0 {
				keyDeltas[usageBucketKey{id: ev.APIKeyID, dayWin: dayWin, monthWin: monthWin}] += ev.CostQuota
			}
		}
	}

	sortBucketKeys := func(m map[usageBucketKey]int64) []usageBucketKey {
		keys := make([]usageBucketKey, 0, len(m))
		for k := range m {
			keys = append(keys, k)
		}
		sort.Slice(keys, func(i, j int) bool {
			if keys[i].id != keys[j].id {
				return keys[i].id < keys[j].id
			}
			return keys[i].dayWin < keys[j].dayWin
		})
		return keys
	}

	for _, bk := range sortBucketKeys(tenantDeltas) {
		delta := tenantDeltas[bk]
		if _, err := tx.ExecContext(ctx,
			`UPDATE tenants
			 SET used_quota = used_quota + ?,
			     budget_used_quota = CASE
			         WHEN budget_period = 'daily'   THEN IF(budget_period_key = ?, budget_used_quota + ?, ?)
			         WHEN budget_period = 'monthly' THEN IF(budget_period_key = ?, budget_used_quota + ?, ?)
			         ELSE 0
			     END,
			     budget_period_key = CASE
			         WHEN budget_period = 'daily'   THEN ?
			         WHEN budget_period = 'monthly' THEN ?
			         ELSE ''
			     END
			 WHERE id = ?`,
			delta, bk.dayWin, delta, delta, bk.monthWin, delta, delta, bk.dayWin, bk.monthWin, bk.id,
		); err != nil {
			return err
		}
	}
	for _, bk := range sortBucketKeys(keyDeltas) {
		delta := keyDeltas[bk]
		if _, err := tx.ExecContext(ctx,
			`UPDATE api_keys
			 SET used_quota = used_quota + ?,
			     budget_used_quota = CASE
			         WHEN budget_period = 'daily'   THEN IF(budget_period_key = ?, budget_used_quota + ?, ?)
			         WHEN budget_period = 'monthly' THEN IF(budget_period_key = ?, budget_used_quota + ?, ?)
			         ELSE 0
			     END,
			     budget_period_key = CASE
			         WHEN budget_period = 'daily'   THEN ?
			         WHEN budget_period = 'monthly' THEN ?
			         ELSE ''
			     END
			 WHERE id = ?`,
			delta, bk.dayWin, delta, delta, bk.monthWin, delta, delta, bk.dayWin, bk.monthWin, bk.id,
		); err != nil {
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

const usageLogCols = `id, request_id, tenant_id, api_key_id, endpoint, channel_id, provider_type, requested_model, actual_model, is_stream, status_code, prompt_tokens, completion_tokens, reserved_quota, cost_quota, ttft_ms, total_latency_ms, retry_count, finish_status, error_code, error_detail, request_summary, response_summary, attempts_json, created_at`

func scanUsageLog(row interface{ Scan(...any) error }) (*domain.UsageLog, error) {
	var u domain.UsageLog
	var attemptsRaw sql.NullString
	err := row.Scan(
		&u.ID, &u.RequestID, &u.TenantID, &u.APIKeyID, &u.Endpoint, &u.ChannelID, &u.ProviderType,
		&u.RequestedModel, &u.ActualModel, &u.IsStream, &u.StatusCode,
		&u.PromptTokens, &u.CompletionTokens, &u.ReservedQuota, &u.CostQuota,
		&u.TTFTMs, &u.TotalLatencyMs, &u.RetryCount, &u.FinishStatus, &u.ErrorCode,
		&u.ErrorDetail, &u.RequestSummary, &u.ResponseSummary, &attemptsRaw, &u.CreatedAt,
	)
	if err != nil {
		return nil, err
	}
	if attemptsRaw.Valid && strings.TrimSpace(attemptsRaw.String) != "" && attemptsRaw.String != "null" {
		_ = json.Unmarshal([]byte(attemptsRaw.String), &u.Attempts)
	}
	return &u, nil
}

func (v ledgerRepoView) GetUsageLogByRequestID(ctx context.Context, requestID string) (*domain.UsageLog, error) {
	u, err := scanUsageLog(v.s.db.QueryRowContext(ctx, `SELECT `+usageLogCols+` FROM usage_logs WHERE request_id = ? LIMIT 1`, requestID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return u, err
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
	if reqID := strings.TrimSpace(filter.RequestID); reqID != "" {
		conds = append(conds, "request_id LIKE ?")
		args = append(args, "%"+reqID+"%")
	}
	if mdl := strings.ToLower(strings.TrimSpace(filter.Model)); mdl != "" {
		conds = append(conds, "LOWER(requested_model) LIKE ?")
		args = append(args, "%"+mdl+"%")
	}
	switch strings.ToLower(strings.TrimSpace(filter.StatusClass)) {
	case "error":
		conds = append(conds, "(status_code >= 400 OR finish_status <> 'ok')")
	case "slow":
		conds = append(conds, "(ttft_ms >= 2000 OR total_latency_ms >= 5000)")
	case "retried":
		conds = append(conds, "retry_count > 0")
	}
	query := `SELECT ` + usageLogCols + ` FROM usage_logs`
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
		u, err := scanUsageLog(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *u)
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
	ov := &domain.MetricsOverview{
		TimeSeries:          []domain.TimeSeriesPoint{},
		ChannelDistribution: []domain.ChannelShare{},
	}

	// 1. Bounded SQL aggregate totals (avoids scanning and pulling all historical rows into Go memory).
	const totalsSQL = `
		SELECT
			COUNT(*),
			COALESCE(SUM(CASE WHEN status_code >= 200 AND status_code < 400 THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(prompt_tokens), 0),
			COALESCE(SUM(completion_tokens), 0),
			COALESCE(SUM(cost_quota), 0),
			COALESCE(AVG(NULLIF(ttft_ms, 0)), 0)
		FROM usage_logs
		WHERE created_at >= ?`
	if err := v.s.db.QueryRowContext(ctx, totalsSQL, since).Scan(
		&ov.TotalRequests,
		&ov.SuccessRequests,
		&ov.TotalPromptTokens,
		&ov.TotalCompletionTokens,
		&ov.TotalCostQuota,
		&ov.AvgTTFTMs,
	); err != nil {
		return nil, err
	}
	if ov.TotalRequests == 0 {
		return ov, nil
	}

	// 2. Time-series bucket aggregation via SQL GROUP BY.
	minuteBuckets := !since.IsZero() && time.Since(since) <= 2*time.Hour
	bucketSec := int64(3600)
	if minuteBuckets {
		bucketSec = 60
	}
	const tsSQL = `
		SELECT
			FLOOR(UNIX_TIMESTAMP(created_at) / ?) AS bucket_idx,
			COUNT(*) AS reqs,
			COALESCE(SUM(prompt_tokens + completion_tokens), 0) AS toks,
			COALESCE(AVG(NULLIF(ttft_ms, 0)), 0) AS avg_ttft
		FROM usage_logs
		WHERE created_at >= ?
		GROUP BY bucket_idx
		ORDER BY bucket_idx ASC`
	tsRows, err := v.s.db.QueryContext(ctx, tsSQL, bucketSec, since)
	if err != nil {
		return nil, err
	}
	defer tsRows.Close()

	bucketIdxByLabel := make(map[string]int)
	for tsRows.Next() {
		var bucketIdx int64
		var pt domain.TimeSeriesPoint
		if err := tsRows.Scan(&bucketIdx, &pt.Requests, &pt.Tokens, &pt.AvgTTFTMs); err != nil {
			return nil, err
		}
		t := time.Unix(bucketIdx*bucketSec, 0).Local()
		if minuteBuckets {
			pt.Bucket = t.Format("15:04")
		} else {
			pt.Bucket = t.Format("01-02 15:00")
		}
		bucketIdxByLabel[pt.Bucket] = len(ov.TimeSeries)
		ov.TimeSeries = append(ov.TimeSeries, pt)
	}
	if err := tsRows.Err(); err != nil {
		return nil, err
	}

	// 3. Per-channel distribution via SQL GROUP BY.
	const shareSQL = `
		SELECT
			channel_id,
			provider_type,
			COUNT(*) AS reqs,
			COALESCE(SUM(prompt_tokens + completion_tokens), 0) AS toks
		FROM usage_logs
		WHERE created_at >= ? AND channel_id > 0
		GROUP BY channel_id, provider_type
		ORDER BY reqs DESC, channel_id ASC`
	shareRows, err := v.s.db.QueryContext(ctx, shareSQL, since)
	if err != nil {
		return nil, err
	}
	defer shareRows.Close()

	for shareRows.Next() {
		var sh domain.ChannelShare
		if err := shareRows.Scan(&sh.ChannelID, &sh.ProviderType, &sh.Requests, &sh.Tokens); err != nil {
			return nil, err
		}
		ov.ChannelDistribution = append(ov.ChannelDistribution, sh)
	}
	if err := shareRows.Err(); err != nil {
		return nil, err
	}

	// 4. Bounded recent sample (max 5,000 rows) for P50/P95/P99 latency percentiles.
	const sampleSQL = `SELECT ttft_ms, created_at FROM usage_logs WHERE created_at >= ? AND ttft_ms > 0 ORDER BY id DESC LIMIT 5000`
	sampleRows, err := v.s.db.QueryContext(ctx, sampleSQL, since)
	if err != nil {
		return nil, err
	}
	defer sampleRows.Close()

	allTTFTs := make([]int, 0, 256)
	bucketTTFTs := make(map[string][]int)
	for sampleRows.Next() {
		var ttft int
		var created time.Time
		if err := sampleRows.Scan(&ttft, &created); err != nil {
			return nil, err
		}
		allTTFTs = append(allTTFTs, ttft)
		localTS := created.Local()
		var label string
		if minuteBuckets {
			label = localTS.Truncate(time.Minute).Format("15:04")
		} else {
			label = localTS.Truncate(time.Hour).Format("01-02 15:00")
		}
		bucketTTFTs[label] = append(bucketTTFTs[label], ttft)
	}
	if err := sampleRows.Err(); err != nil {
		return nil, err
	}

	if len(allTTFTs) > 0 {
		sort.Ints(allTTFTs)
		ov.P50TTFTMs = domain.PercentileSorted(allTTFTs, 0.50)
		ov.P95TTFTMs = domain.PercentileSorted(allTTFTs, 0.95)
		ov.P99TTFTMs = domain.PercentileSorted(allTTFTs, 0.99)
	}
	for label, arr := range bucketTTFTs {
		if idx, ok := bucketIdxByLabel[label]; ok && len(arr) > 0 {
			sort.Ints(arr)
			ov.TimeSeries[idx].P95TTFTMs = domain.PercentileSorted(arr, 0.95)
		}
	}
	return ov, nil
}

// --- ModelPricingRepo ---

const pricingCols = `id, model, model_type, display_name, provider_owner, context_window, capabilities, description, input_micro_per_1k, output_micro_per_1k, cached_input_micro_1k, per_call_micro, status, updated_at`

func scanModelPricing(row interface{ Scan(...any) error }) (*domain.ModelPricing, error) {
	var p domain.ModelPricing
	var capsRaw string
	err := row.Scan(
		&p.ID, &p.Model, &p.ModelType,
		&p.DisplayName, &p.ProviderOwner, &p.ContextWindow, &capsRaw, &p.Description,
		&p.InputMicroPer1K, &p.OutputMicroPer1K, &p.CachedInputMicro1K, &p.PerCallMicro, &p.Status, &p.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	p.Capabilities = domain.SplitCapabilities(capsRaw)
	domain.ApplyCatalogMetadataDefaults(&p)
	return &p, nil
}

func (v pricingRepoView) List(ctx context.Context) ([]domain.ModelPricing, error) {
	rows, err := v.s.db.QueryContext(ctx, `SELECT `+pricingCols+` FROM model_pricings ORDER BY id ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []domain.ModelPricing
	for rows.Next() {
		p, err := scanModelPricing(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *p)
	}
	return out, rows.Err()
}

func (v pricingRepoView) GetByModel(ctx context.Context, model string) (*domain.ModelPricing, error) {
	p, err := scanModelPricing(v.s.db.QueryRowContext(ctx, `SELECT `+pricingCols+` FROM model_pricings WHERE model = ? LIMIT 1`, strings.ToLower(strings.TrimSpace(model))))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return p, err
}

func (v pricingRepoView) Upsert(ctx context.Context, p *domain.ModelPricing) error {
	modelKey := strings.ToLower(strings.TrimSpace(p.Model))
	if modelKey == "" {
		return domain.ErrInvalidRequest("model is required", nil)
	}
	modelType := strings.ToLower(strings.TrimSpace(p.ModelType))
	if modelType == "" {
		modelType = "chat"
	}
	status := p.Status
	if status == 0 {
		status = 1
	}
	capsStr := domain.JoinCapabilities(p.Capabilities)

	const q = `
		INSERT INTO model_pricings (
			model, model_type, display_name, provider_owner, context_window, capabilities, description,
			input_micro_per_1k, output_micro_per_1k, cached_input_micro_1k, per_call_micro, status
		)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON DUPLICATE KEY UPDATE
			model_type = VALUES(model_type),
			display_name = IF(VALUES(display_name) = '', display_name, VALUES(display_name)),
			provider_owner = IF(VALUES(provider_owner) = '', provider_owner, VALUES(provider_owner)),
			context_window = IF(VALUES(context_window) <= 0, context_window, VALUES(context_window)),
			capabilities = IF(VALUES(capabilities) = '', capabilities, VALUES(capabilities)),
			description = IF(VALUES(description) = '', description, VALUES(description)),
			input_micro_per_1k = VALUES(input_micro_per_1k),
			output_micro_per_1k = VALUES(output_micro_per_1k),
			cached_input_micro_1k = VALUES(cached_input_micro_1k),
			per_call_micro = VALUES(per_call_micro),
			status = VALUES(status)`
	if _, err := v.s.db.ExecContext(
		ctx, q,
		modelKey, modelType, strings.TrimSpace(p.DisplayName), strings.TrimSpace(p.ProviderOwner),
		p.ContextWindow, capsStr, strings.TrimSpace(p.Description),
		p.InputMicroPer1K, p.OutputMicroPer1K, p.CachedInputMicro1K, p.PerCallMicro, status,
	); err != nil {
		return err
	}
	saved, err := v.GetByModel(ctx, modelKey)
	if err != nil {
		return err
	}
	if saved != nil {
		*p = *saved
	}
	return nil
}

func (v pricingRepoView) Delete(ctx context.Context, id uint64) error {
	res, err := v.s.db.ExecContext(ctx, `DELETE FROM model_pricings WHERE id = ?`, id)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return domain.ErrNotFound("model pricing not found")
	}
	return nil
}

// --- AlertRepo ---

const alertRuleCols = `id, name, rule_type, threshold_value, cooldown_sec, webhook_type, webhook_url, enabled, created_at, updated_at`

func scanAlertRule(row interface{ Scan(...any) error }) (*domain.AlertRule, error) {
	var r domain.AlertRule
	err := row.Scan(
		&r.ID, &r.Name, &r.RuleType, &r.ThresholdValue, &r.CooldownSec,
		&r.WebhookType, &r.WebhookURL, &r.Enabled, &r.CreatedAt, &r.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	return &r, nil
}

func (v alertRepoView) ListRules(ctx context.Context) ([]domain.AlertRule, error) {
	rows, err := v.s.db.QueryContext(ctx, `SELECT `+alertRuleCols+` FROM alert_rules ORDER BY id ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.AlertRule
	for rows.Next() {
		r, err := scanAlertRule(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *r)
	}
	return out, rows.Err()
}

func (v alertRepoView) GetRuleByID(ctx context.Context, id uint64) (*domain.AlertRule, error) {
	r, err := scanAlertRule(v.s.db.QueryRowContext(ctx, `SELECT `+alertRuleCols+` FROM alert_rules WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return r, err
}

func (v alertRepoView) SaveRule(ctx context.Context, r *domain.AlertRule) error {
	if r == nil || strings.TrimSpace(r.Name) == "" {
		return domain.ErrInvalidRequest("alert rule name is required", nil)
	}
	name := strings.TrimSpace(r.Name)
	ruleType := strings.TrimSpace(r.RuleType)
	webhookType := strings.TrimSpace(r.WebhookType)
	if webhookType == "" {
		webhookType = "generic"
	}
	webhookURL := strings.TrimSpace(r.WebhookURL)
	cooldown := r.CooldownSec
	if cooldown <= 0 {
		cooldown = 300
	}

	if r.ID > 0 {
		existing, err := v.GetRuleByID(ctx, r.ID)
		if err != nil {
			return err
		}
		if existing != nil {
			if _, err := v.s.db.ExecContext(ctx,
				`UPDATE alert_rules SET name = ?, rule_type = ?, threshold_value = ?, cooldown_sec = ?, webhook_type = ?, webhook_url = ?, enabled = ? WHERE id = ?`,
				name, ruleType, r.ThresholdValue, cooldown, webhookType, webhookURL, r.Enabled, r.ID,
			); err != nil {
				return err
			}
			saved, err := v.GetRuleByID(ctx, r.ID)
			if err == nil && saved != nil {
				*r = *saved
			}
			return nil
		}
	}

	res, err := v.s.db.ExecContext(ctx,
		`INSERT INTO alert_rules (name, rule_type, threshold_value, cooldown_sec, webhook_type, webhook_url, enabled) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		name, ruleType, r.ThresholdValue, cooldown, webhookType, webhookURL, r.Enabled,
	)
	if err != nil {
		return err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return err
	}
	r.ID = uint64(id)
	saved, err := v.GetRuleByID(ctx, r.ID)
	if err == nil && saved != nil {
		*r = *saved
	}
	return nil
}

func (v alertRepoView) DeleteRule(ctx context.Context, id uint64) error {
	res, err := v.s.db.ExecContext(ctx, `DELETE FROM alert_rules WHERE id = ?`, id)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return domain.ErrNotFound("alert rule not found")
	}
	return nil
}

func (v alertRepoView) CreateEvent(ctx context.Context, ev *domain.AlertEvent) error {
	if ev == nil {
		return nil
	}
	createdAt := ev.CreatedAt
	if createdAt.IsZero() {
		createdAt = time.Now().UTC()
	}
	res, err := v.s.db.ExecContext(ctx,
		`INSERT INTO alert_events (rule_id, rule_name, rule_type, severity, dedup_key, title, message, webhook_status, webhook_error, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		ev.RuleID, ev.RuleName, ev.RuleType, ev.Severity, ev.DedupKey,
		ev.Title, ev.Message, ev.WebhookStatus, ev.WebhookError, createdAt,
	)
	if err != nil {
		return err
	}
	id, err := res.LastInsertId()
	if err == nil {
		ev.ID = uint64(id)
		ev.CreatedAt = createdAt
	}
	return nil
}

func (v alertRepoView) ListEvents(ctx context.Context, limit int) ([]domain.AlertEvent, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	rows, err := v.s.db.QueryContext(ctx,
		`SELECT id, rule_id, rule_name, rule_type, severity, dedup_key, title, message, webhook_status, webhook_error, created_at FROM alert_events ORDER BY id DESC LIMIT ?`,
		limit,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.AlertEvent
	for rows.Next() {
		var ev domain.AlertEvent
		if err := rows.Scan(
			&ev.ID, &ev.RuleID, &ev.RuleName, &ev.RuleType, &ev.Severity,
			&ev.DedupKey, &ev.Title, &ev.Message, &ev.WebhookStatus, &ev.WebhookError, &ev.CreatedAt,
		); err != nil {
			return nil, err
		}
		out = append(out, ev)
	}
	return out, rows.Err()
}
