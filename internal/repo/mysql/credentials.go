package mysql

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"

	"github.com/xukunming/fluxgate/internal/domain"
)

const credentialCols = `id, name, vendor, provider_type, region, base_url, api_version, api_key_cipher, key_masked, extra_headers, status, remark, created_at, updated_at`

func scanCredential(row interface{ Scan(...any) error }) (*domain.ProviderCredential, error) {
	var c domain.ProviderCredential
	var hdrRaw sql.NullString
	err := row.Scan(
		&c.ID, &c.Name, &c.Vendor, &c.ProviderType, &c.Region, &c.BaseURL, &c.APIVersion,
		&c.APIKeyCipher, &c.KeyMasked, &hdrRaw, &c.Status, &c.Remark, &c.CreatedAt, &c.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	c.Vendor = domain.NormalizeVendor(c.Vendor, c.ProviderType)
	if hdrRaw.Valid && strings.TrimSpace(hdrRaw.String) != "" && hdrRaw.String != "null" {
		_ = json.Unmarshal([]byte(hdrRaw.String), &c.ExtraHeaders)
	}
	return &c, nil
}

func (v credentialRepoView) GetByID(ctx context.Context, id uint64) (*domain.ProviderCredential, error) {
	c, err := scanCredential(v.s.db.QueryRowContext(ctx, `SELECT `+credentialCols+` FROM provider_credentials WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return c, err
}

func (v credentialRepoView) List(ctx context.Context) ([]domain.ProviderCredential, error) {
	rows, err := v.s.db.QueryContext(ctx, `SELECT `+credentialCols+` FROM provider_credentials ORDER BY id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []domain.ProviderCredential
	for rows.Next() {
		c, err := scanCredential(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *c)
	}
	return out, rows.Err()
}

func (v credentialRepoView) Create(ctx context.Context, c *domain.ProviderCredential) error {
	c.Vendor = domain.NormalizeVendor(c.Vendor, c.ProviderType)
	if c.Status == 0 {
		c.Status = domain.CredentialStatusEnabled
	}
	var hdrJSON any
	if len(c.ExtraHeaders) > 0 {
		b, err := json.Marshal(c.ExtraHeaders)
		if err != nil {
			return err
		}
		hdrJSON = string(b)
	}
	res, err := v.s.db.ExecContext(ctx,
		`INSERT INTO provider_credentials (name, vendor, provider_type, region, base_url, api_version, api_key_cipher, key_masked, extra_headers, status, remark)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		strings.TrimSpace(c.Name), c.Vendor, strings.ToLower(strings.TrimSpace(c.ProviderType)),
		strings.TrimSpace(c.Region), strings.TrimSpace(c.BaseURL), strings.TrimSpace(c.APIVersion),
		c.APIKeyCipher, c.KeyMasked, hdrJSON, c.Status, strings.TrimSpace(c.Remark),
	)
	if err != nil {
		return err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return err
	}
	c.ID = uint64(id)
	created, err := v.GetByID(ctx, c.ID)
	if err == nil && created != nil {
		*c = *created
	}
	return nil
}

func (v credentialRepoView) Update(ctx context.Context, c *domain.ProviderCredential) error {
	c.Vendor = domain.NormalizeVendor(c.Vendor, c.ProviderType)
	if c.Status == 0 {
		c.Status = domain.CredentialStatusEnabled
	}
	var hdrJSON any
	if len(c.ExtraHeaders) > 0 {
		b, err := json.Marshal(c.ExtraHeaders)
		if err != nil {
			return err
		}
		hdrJSON = string(b)
	}

	tx, err := v.s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	res, err := tx.ExecContext(ctx,
		`UPDATE provider_credentials
		 SET name = ?, vendor = ?, provider_type = ?, region = ?, base_url = ?, api_version = ?, api_key_cipher = ?, key_masked = ?, extra_headers = ?, status = ?, remark = ?
		 WHERE id = ?`,
		strings.TrimSpace(c.Name), c.Vendor, strings.ToLower(strings.TrimSpace(c.ProviderType)),
		strings.TrimSpace(c.Region), strings.TrimSpace(c.BaseURL), strings.TrimSpace(c.APIVersion),
		c.APIKeyCipher, c.KeyMasked, hdrJSON, c.Status, strings.TrimSpace(c.Remark), c.ID,
	)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return domain.ErrNotFound("credential not found")
	}

	if _, err := tx.ExecContext(ctx,
		`UPDATE channels
		 SET vendor = ?, provider_type = ?, region = ?, base_url = ?, api_version = ?, api_key_cipher = ?
		 WHERE credential_id = ?`,
		c.Vendor, strings.ToLower(strings.TrimSpace(c.ProviderType)),
		strings.TrimSpace(c.Region), strings.TrimSpace(c.BaseURL), strings.TrimSpace(c.APIVersion),
		c.APIKeyCipher, c.ID,
	); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	updated, err := v.GetByID(ctx, c.ID)
	if err == nil && updated != nil {
		*c = *updated
	}
	return nil
}

func (v credentialRepoView) Delete(ctx context.Context, id uint64) error {
	var refCount int
	if err := v.s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM channels WHERE credential_id = ?`, id).Scan(&refCount); err != nil {
		return err
	}
	if refCount > 0 {
		return domain.ErrInvalidRequest("该外部凭证仍被上游渠道或模型引用，请先解绑或删除关联渠道", nil)
	}
	res, err := v.s.db.ExecContext(ctx, `DELETE FROM provider_credentials WHERE id = ?`, id)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return domain.ErrNotFound("credential not found")
	}
	return nil
}
