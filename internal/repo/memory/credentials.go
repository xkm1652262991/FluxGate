package memory

import (
	"context"
	"sort"
	"strings"
	"time"

	"github.com/xukunming/fluxgate/internal/domain"
)

func cloneCredential(c *domain.ProviderCredential) *domain.ProviderCredential {
	if c == nil {
		return nil
	}
	cp := *c
	if c.ExtraHeaders != nil {
		cp.ExtraHeaders = make(map[string]string, len(c.ExtraHeaders))
		for k, v := range c.ExtraHeaders {
			cp.ExtraHeaders[k] = v
		}
	}
	if c.BoundModels != nil {
		cp.BoundModels = append([]string(nil), c.BoundModels...)
	}
	return &cp
}

func (s *Store) hydrateChannelLocked(ch *domain.Channel) *domain.Channel {
	cp := cloneChannel(ch)
	if cp == nil {
		return nil
	}
	if cp.CredentialID > 0 {
		if cred, ok := s.credentials[cp.CredentialID]; ok {
			cp.CredentialName = cred.Name
			if cred.APIKeyCipher != "" {
				cp.APIKeyCipher = cred.APIKeyCipher
			}
			if len(cred.ExtraHeaders) > 0 {
				cp.ExtraHeaders = make(map[string]string, len(cred.ExtraHeaders))
				for k, v := range cred.ExtraHeaders {
					cp.ExtraHeaders[k] = v
				}
			}
		}
	}
	return cp
}

func (v credentialRepoView) GetByID(_ context.Context, id uint64) (*domain.ProviderCredential, error) {
	v.s.mu.RLock()
	defer v.s.mu.RUnlock()
	c, ok := v.s.credentials[id]
	if !ok {
		return nil, nil
	}
	return cloneCredential(c), nil
}

func (v credentialRepoView) List(_ context.Context) ([]domain.ProviderCredential, error) {
	v.s.mu.RLock()
	defer v.s.mu.RUnlock()
	out := make([]domain.ProviderCredential, 0, len(v.s.credentials))
	for _, c := range v.s.credentials {
		out = append(out, *cloneCredential(c))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID > out[j].ID })
	return out, nil
}

func (v credentialRepoView) Create(_ context.Context, c *domain.ProviderCredential) error {
	v.s.mu.Lock()
	defer v.s.mu.Unlock()
	name := strings.TrimSpace(c.Name)
	for _, existing := range v.s.credentials {
		if strings.EqualFold(existing.Name, name) {
			return domain.ErrInvalidRequest("外部凭证名称已存在", nil)
		}
	}
	now := time.Now().UTC()
	cp := cloneCredential(c)
	cp.ID = v.s.nextCredID
	v.s.nextCredID++
	cp.Name = name
	cp.Vendor = domain.NormalizeVendor(cp.Vendor, cp.ProviderType)
	if cp.Status == 0 {
		cp.Status = domain.CredentialStatusEnabled
	}
	cp.CreatedAt = now
	cp.UpdatedAt = now
	v.s.credentials[cp.ID] = cp
	*c = *cloneCredential(cp)
	return nil
}

func (v credentialRepoView) Update(_ context.Context, c *domain.ProviderCredential) error {
	v.s.mu.Lock()
	defer v.s.mu.Unlock()
	cur, ok := v.s.credentials[c.ID]
	if !ok {
		return domain.ErrNotFound("credential not found")
	}
	name := strings.TrimSpace(c.Name)
	for id, existing := range v.s.credentials {
		if id != c.ID && strings.EqualFold(existing.Name, name) {
			return domain.ErrInvalidRequest("外部凭证名称已存在", nil)
		}
	}
	cur.Name = name
	cur.ProviderType = strings.ToLower(strings.TrimSpace(c.ProviderType))
	cur.Vendor = domain.NormalizeVendor(c.Vendor, cur.ProviderType)
	cur.Region = strings.TrimSpace(c.Region)
	cur.BaseURL = strings.TrimSpace(c.BaseURL)
	cur.APIVersion = strings.TrimSpace(c.APIVersion)
	if c.APIKeyCipher != "" {
		cur.APIKeyCipher = c.APIKeyCipher
	}
	if c.KeyMasked != "" {
		cur.KeyMasked = c.KeyMasked
	}
	if c.ExtraHeaders != nil {
		cur.ExtraHeaders = make(map[string]string, len(c.ExtraHeaders))
		for k, val := range c.ExtraHeaders {
			cur.ExtraHeaders[k] = val
		}
	}
	if c.Status != 0 {
		cur.Status = c.Status
	}
	cur.Remark = strings.TrimSpace(c.Remark)
	cur.UpdatedAt = time.Now().UTC()

	// Propagate updates to all channels linked to this credential.
	for _, ch := range v.s.channels {
		if ch.CredentialID == cur.ID {
			ch.Vendor = cur.Vendor
			ch.ProviderType = cur.ProviderType
			ch.Region = cur.Region
			ch.BaseURL = cur.BaseURL
			ch.APIVersion = cur.APIVersion
			ch.APIKeyCipher = cur.APIKeyCipher
			ch.UpdatedAt = cur.UpdatedAt
		}
	}

	*c = *cloneCredential(cur)
	return nil
}

func (v credentialRepoView) Delete(_ context.Context, id uint64) error {
	v.s.mu.Lock()
	defer v.s.mu.Unlock()
	if _, ok := v.s.credentials[id]; !ok {
		return domain.ErrNotFound("credential not found")
	}
	for _, ch := range v.s.channels {
		if ch.CredentialID == id {
			return domain.ErrInvalidRequest("该外部凭证仍被上游渠道或模型引用，请先解绑或删除关联渠道", nil)
		}
	}
	delete(v.s.credentials, id)
	return nil
}
