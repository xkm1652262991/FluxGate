package server

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/xukunming/fluxgate/internal/config"
	"github.com/xukunming/fluxgate/internal/domain"
	"github.com/xukunming/fluxgate/internal/mockupstream"
	"github.com/xukunming/fluxgate/internal/pkg/logger"
)

func TestStage9ACredentialsModelBindingAndKeyAccessControl(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	mockUp := mockupstream.NewServer(mockupstream.ChaosProfile{
		ProviderName:            "mock-stage9a",
		BaseTTFTMs:              5,
		BaseTPOTMs:              1,
		DefaultCompletionTokens: 4,
	})

	var hdrMu sync.Mutex
	var lastAuth, lastAPIKey, lastAppID, lastRegion string
	captureProxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/v1/") || strings.HasPrefix(r.URL.Path, "/openai/") {
			hdrMu.Lock()
			lastAuth = r.Header.Get("Authorization")
			lastAPIKey = r.Header.Get("api-key")
			lastAppID = r.Header.Get("X-App-Id")
			lastRegion = r.Header.Get("Ocp-Apim-Region")
			hdrMu.Unlock()
		}
		mockUp.ServeHTTP(w, r)
	}))
	defer captureProxy.Close()

	cfg := config.DefaultConfig()
	cfg.Kafka.WALDir = t.TempDir()
	app, err := NewApp(ctx, cfg, logger.New("warn", "text"))
	if err != nil {
		t.Fatalf("NewApp failed: %v", err)
	}
	defer app.Close()

	gw := httptest.NewServer(app.Handler)
	defer gw.Close()

	adminTok := mustAdminLogin(t, gw.URL, cfg.Security.AdminUsername, cfg.Security.AdminPassword)

	// 1. Create a centralized external credential for CMCC MaaS with custom headers.
	credReq, _ := http.NewRequest(http.MethodPost, gw.URL+"/api/admin/credentials", strings.NewReader(fmt.Sprintf(`{
		"name":"移动云呼和浩特主账号",
		"vendor":"cmcc",
		"provider_type":"openai",
		"region":"呼和浩特池",
		"base_url":%q,
		"api_key":"sk-cmcc-v1-secret",
		"extra_headers":{"X-App-Id":"fluxgate-corp-v1"},
		"remark":"Enterprise CMCC pool"
	}`, captureProxy.URL)))
	credReq.Header.Set("Authorization", "Bearer "+adminTok)
	credReq.Header.Set("Content-Type", "application/json")
	credResp, err := http.DefaultClient.Do(credReq)
	if err != nil || credResp.StatusCode != http.StatusCreated {
		t.Fatalf("create credential failed: resp=%+v err=%v", credResp, err)
	}
	var cmccCred domain.ProviderCredential
	_ = json.NewDecoder(credResp.Body).Decode(&cmccCred)
	_ = credResp.Body.Close()
	if cmccCred.ID == 0 || cmccCred.KeyMasked == "" || cmccCred.Vendor != "cmcc" {
		t.Fatalf("unexpected created credential: %+v", cmccCred)
	}

	// Reveal & Test credential connectivity.
	revReq, _ := http.NewRequest(http.MethodPost, fmt.Sprintf("%s/api/admin/credentials/%d/reveal", gw.URL, cmccCred.ID), nil)
	revReq.Header.Set("Authorization", "Bearer "+adminTok)
	revResp, err := http.DefaultClient.Do(revReq)
	if err != nil || revResp.StatusCode != http.StatusOK {
		t.Fatalf("reveal credential failed: resp=%+v err=%v", revResp, err)
	}
	var revBody struct {
		APIKey string `json:"api_key"`
	}
	_ = json.NewDecoder(revResp.Body).Decode(&revBody)
	_ = revResp.Body.Close()
	if revBody.APIKey != "sk-cmcc-v1-secret" {
		t.Fatalf("revealed credential key=%q, want sk-cmcc-v1-secret", revBody.APIKey)
	}

	testCredReq, _ := http.NewRequest(http.MethodPost, fmt.Sprintf("%s/api/admin/credentials/%d/test", gw.URL, cmccCred.ID), nil)
	testCredReq.Header.Set("Authorization", "Bearer "+adminTok)
	testCredResp, err := http.DefaultClient.Do(testCredReq)
	if err != nil || testCredResp.StatusCode != http.StatusOK {
		t.Fatalf("test credential failed: resp=%+v err=%v", testCredResp, err)
	}
	var testCredOut domain.ChannelTestResult
	_ = json.NewDecoder(testCredResp.Body).Decode(&testCredOut)
	_ = testCredResp.Body.Close()
	if !testCredOut.Success {
		t.Fatalf("expected credential probe success, got %+v", testCredOut)
	}

	// 2. One-stop register model `deepseek-r1` bound to existing CMCC credential.
	reg1Req, _ := http.NewRequest(http.MethodPost, gw.URL+"/api/admin/models/register", strings.NewReader(fmt.Sprintf(`{
		"model":"deepseek-r1",
		"model_type":"chat",
		"display_name":"DeepSeek R1 专享版",
		"provider_owner":"DeepSeek",
		"context_window":128000,
		"capabilities":["chat","stream","reasoning"],
		"input_micro_per_1k":275,
		"output_micro_per_1k":1100,
		"binding_mode":"credential",
		"credential_id":%d,
		"upstream_model":"DeepSeek-R1-671B-CMCC",
		"priority":20
	}`, cmccCred.ID)))
	reg1Req.Header.Set("Authorization", "Bearer "+adminTok)
	reg1Req.Header.Set("Content-Type", "application/json")
	reg1Resp, err := http.DefaultClient.Do(reg1Req)
	if err != nil || reg1Resp.StatusCode != http.StatusOK {
		t.Fatalf("register model (credential) failed: resp=%+v err=%v", reg1Resp, err)
	}
	var reg1Body struct {
		Channel *domain.Channel `json:"channel"`
	}
	_ = json.NewDecoder(reg1Resp.Body).Decode(&reg1Body)
	_ = reg1Resp.Body.Close()
	if reg1Body.Channel == nil || reg1Body.Channel.CredentialID != cmccCred.ID || reg1Body.Channel.ModelMapping["deepseek-r1"] != "DeepSeek-R1-671B-CMCC" {
		t.Fatalf("unexpected bound channel from registerModel: %+v", reg1Body.Channel)
	}

	// Referenced credential cannot be deleted while channel depends on it.
	delCredReq, _ := http.NewRequest(http.MethodDelete, fmt.Sprintf("%s/api/admin/credentials/%d", gw.URL, cmccCred.ID), nil)
	delCredReq.Header.Set("Authorization", "Bearer "+adminTok)
	delCredResp, err := http.DefaultClient.Do(delCredReq)
	if err != nil {
		t.Fatalf("delete referenced credential request failed: %v", err)
	}
	_ = delCredResp.Body.Close()
	if delCredResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected HTTP 400 when deleting referenced credential, got %d", delCredResp.StatusCode)
	}

	// 3. One-stop register model `gpt-4o-enterprise` with inline `new_credential` (Azure OpenAI + extra header).
	reg2Req, _ := http.NewRequest(http.MethodPost, gw.URL+"/api/admin/models/register", strings.NewReader(fmt.Sprintf(`{
		"model":"gpt-4o-enterprise",
		"model_type":"chat",
		"display_name":"GPT-4o 企业专享",
		"provider_owner":"OpenAI",
		"context_window":128000,
		"capabilities":["chat","stream","vision","tools"],
		"input_micro_per_1k":1250,
		"output_micro_per_1k":5000,
		"binding_mode":"new_credential",
		"credential_name":"微软云企业独享Key",
		"vendor":"azure",
		"provider_type":"azure_openai",
		"region":"eastasia",
		"base_url":%q,
		"api_version":"2024-10-21",
		"api_key":"az-enterprise-secret-key",
		"extra_headers":{"Ocp-Apim-Region":"eastasia"},
		"upstream_model":"gpt-4o-prod-deploy",
		"priority":15
	}`, captureProxy.URL)))
	reg2Req.Header.Set("Authorization", "Bearer "+adminTok)
	reg2Req.Header.Set("Content-Type", "application/json")
	reg2Resp, err := http.DefaultClient.Do(reg2Req)
	if err != nil || reg2Resp.StatusCode != http.StatusOK {
		t.Fatalf("register model (new_credential) failed: resp=%+v err=%v", reg2Resp, err)
	}
	var reg2Body struct {
		Credential *domain.ProviderCredential `json:"credential"`
		Channel    *domain.Channel            `json:"channel"`
	}
	_ = json.NewDecoder(reg2Resp.Body).Decode(&reg2Body)
	_ = reg2Resp.Body.Close()
	if reg2Body.Credential == nil || reg2Body.Channel == nil || reg2Body.Channel.CredentialID != reg2Body.Credential.ID {
		t.Fatalf("expected new credential & channel linkage, got %+v", reg2Body)
	}

	// 4. Create restricted downstream API key (whitelist + future expiration) and test access enforcement.
	futureExp := time.Now().UTC().Add(2 * time.Hour).Format(time.RFC3339)
	keyCreateReq, _ := http.NewRequest(http.MethodPost, gw.URL+"/api/admin/api-keys", strings.NewReader(fmt.Sprintf(`{
		"tenant_id":1,
		"name":"restricted-dev-key",
		"allowed_models":["deepseek-r1"],
		"expires_at":%q
	}`, futureExp)))
	keyCreateReq.Header.Set("Authorization", "Bearer "+adminTok)
	keyCreateReq.Header.Set("Content-Type", "application/json")
	keyCreateResp, err := http.DefaultClient.Do(keyCreateReq)
	if err != nil || keyCreateResp.StatusCode != http.StatusCreated {
		t.Fatalf("create restricted api key failed: resp=%+v err=%v", keyCreateResp, err)
	}
	var keyCreateOut struct {
		RawKey string        `json:"raw_key"`
		APIKey domain.APIKey `json:"api_key"`
	}
	_ = json.NewDecoder(keyCreateResp.Body).Decode(&keyCreateOut)
	_ = keyCreateResp.Body.Close()
	keyID := keyCreateOut.APIKey.ID
	rawKey := keyCreateOut.RawKey

	// Check /api/admin/api-keys/{id}/test-access
	accReq, _ := http.NewRequest(http.MethodPost, fmt.Sprintf("%s/api/admin/api-keys/%d/test-access", gw.URL, keyID), nil)
	accReq.Header.Set("Authorization", "Bearer "+adminTok)
	accResp, err := http.DefaultClient.Do(accReq)
	if err != nil || accResp.StatusCode != http.StatusOK {
		t.Fatalf("test-access failed: resp=%+v err=%v", accResp, err)
	}
	var accOut domain.APIKeyAccessCheckResult
	_ = json.NewDecoder(accResp.Body).Decode(&accOut)
	_ = accResp.Body.Close()
	if !accOut.Active || accOut.Expired || !slices.Contains(accOut.AccessibleModels, "deepseek-r1") || !slices.Contains(accOut.BlockedModels, "gpt-4o-enterprise") {
		t.Fatalf("unexpected test-access result: %+v", accOut)
	}

	// Blocked model returns HTTP 403.
	blkReq, _ := http.NewRequest(http.MethodPost, gw.URL+"/v1/chat/completions", strings.NewReader(`{
		"model":"gpt-4o-enterprise","stream":false,"messages":[{"role":"user","content":"blocked"}]
	}`))
	blkReq.Header.Set("Authorization", "Bearer "+rawKey)
	blkReq.Header.Set("Content-Type", "application/json")
	blkResp, err := http.DefaultClient.Do(blkReq)
	if err != nil {
		t.Fatalf("blocked model request failed: %v", err)
	}
	_ = blkResp.Body.Close()
	if blkResp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for model outside allowed_models, got %d", blkResp.StatusCode)
	}

	// 5. Rotate external CMCC credential key & extra header, then verify live traffic immediately carries new key + header.
	updCredReq, _ := http.NewRequest(http.MethodPatch, fmt.Sprintf("%s/api/admin/credentials/%d", gw.URL, cmccCred.ID), strings.NewReader(`{
		"api_key":"sk-cmcc-v2-rotated",
		"extra_headers":{"X-App-Id":"fluxgate-corp-v2"}
	}`))
	updCredReq.Header.Set("Authorization", "Bearer "+adminTok)
	updCredReq.Header.Set("Content-Type", "application/json")
	updCredResp, err := http.DefaultClient.Do(updCredReq)
	if err != nil || updCredResp.StatusCode != http.StatusOK {
		t.Fatalf("update credential failed: resp=%+v err=%v", updCredResp, err)
	}
	_ = updCredResp.Body.Close()

	okReq, _ := http.NewRequest(http.MethodPost, gw.URL+"/v1/chat/completions", strings.NewReader(`{
		"model":"deepseek-r1","stream":false,"messages":[{"role":"user","content":"hello rotated cred"}]
	}`))
	okReq.Header.Set("Authorization", "Bearer "+rawKey)
	okReq.Header.Set("Content-Type", "application/json")
	okResp, err := http.DefaultClient.Do(okReq)
	if err != nil || okResp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(okResp.Body)
		_ = okResp.Body.Close()
		t.Fatalf("deepseek-r1 request failed: status=%d body=%s err=%v", okResp.StatusCode, string(b), err)
	}
	_ = okResp.Body.Close()

	hdrMu.Lock()
	gotAuth, gotApp := lastAuth, lastAppID
	hdrMu.Unlock()
	if gotAuth != "Bearer sk-cmcc-v2-rotated" || gotApp != "fluxgate-corp-v2" {
		t.Fatalf("expected propagated credential auth & header, got auth=%q x-app-id=%q", gotAuth, gotApp)
	}

	// 6. Enforce expiration -> 401, then clear_expires_at + open whitelist -> 200 on Azure enterprise model with Ocp-Apim-Region header.
	pastExp := time.Now().UTC().Add(-1 * time.Hour).Format(time.RFC3339)
	expReq, _ := http.NewRequest(http.MethodPatch, fmt.Sprintf("%s/api/admin/api-keys/%d", gw.URL, keyID), strings.NewReader(fmt.Sprintf(`{"expires_at":%q}`, pastExp)))
	expReq.Header.Set("Authorization", "Bearer "+adminTok)
	expReq.Header.Set("Content-Type", "application/json")
	expResp, err := http.DefaultClient.Do(expReq)
	if err != nil || expResp.StatusCode != http.StatusOK {
		t.Fatalf("set past expiration failed: resp=%+v err=%v", expResp, err)
	}
	_ = expResp.Body.Close()

	expCallReq, _ := http.NewRequest(http.MethodPost, gw.URL+"/v1/chat/completions", strings.NewReader(`{
		"model":"deepseek-r1","stream":false,"messages":[{"role":"user","content":"should fail expired"}]
	}`))
	expCallReq.Header.Set("Authorization", "Bearer "+rawKey)
	expCallReq.Header.Set("Content-Type", "application/json")
	expCallResp, err := http.DefaultClient.Do(expCallReq)
	if err != nil {
		t.Fatalf("expired key request failed: %v", err)
	}
	_ = expCallResp.Body.Close()
	if expCallResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 for expired API key, got %d", expCallResp.StatusCode)
	}

	clrReq, _ := http.NewRequest(http.MethodPatch, fmt.Sprintf("%s/api/admin/api-keys/%d", gw.URL, keyID), strings.NewReader(`{
		"clear_expires_at":true,
		"allowed_models":[]
	}`))
	clrReq.Header.Set("Authorization", "Bearer "+adminTok)
	clrReq.Header.Set("Content-Type", "application/json")
	clrResp, err := http.DefaultClient.Do(clrReq)
	if err != nil || clrResp.StatusCode != http.StatusOK {
		t.Fatalf("clear expiration & whitelist failed: resp=%+v err=%v", clrResp, err)
	}
	_ = clrResp.Body.Close()

	azReq, _ := http.NewRequest(http.MethodPost, gw.URL+"/v1/chat/completions", strings.NewReader(`{
		"model":"gpt-4o-enterprise","stream":false,"messages":[{"role":"user","content":"hello azure enterprise"}]
	}`))
	azReq.Header.Set("Authorization", "Bearer "+rawKey)
	azReq.Header.Set("Content-Type", "application/json")
	azResp, err := http.DefaultClient.Do(azReq)
	if err != nil || azResp.StatusCode != http.StatusOK {
		t.Fatalf("gpt-4o-enterprise after unblocking failed: resp=%+v err=%v", azResp, err)
	}
	_ = azResp.Body.Close()

	hdrMu.Lock()
	gotAzKey, gotAzRegion := lastAPIKey, lastRegion
	hdrMu.Unlock()
	if gotAzKey != "az-enterprise-secret-key" || gotAzRegion != "eastasia" {
		t.Fatalf("expected Azure api-key & Ocp-Apim-Region header, got api-key=%q region=%q", gotAzKey, gotAzRegion)
	}
}
