package domain

import (
	"slices"
	"strings"
	"time"
)

const (
	CredentialStatusEnabled  int8 = 1
	CredentialStatusDisabled int8 = 2
)

// MaskSecret obscures the middle characters of an API key or secret token for UI display.
func MaskSecret(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	r := []rune(trimmed)
	if len(r) <= 8 {
		return strings.Repeat("*", len(r))
	}
	return string(r[:4]) + "••••" + string(r[len(r)-4:])
}

// ProviderCredential represents a centralized reusable upstream cloud API key / secret bundle.
type ProviderCredential struct {
	ID           uint64            `json:"id"`
	Name         string            `json:"name"`
	Vendor       string            `json:"vendor"`
	ProviderType string            `json:"provider_type"`
	Region       string            `json:"region,omitempty"`
	BaseURL      string            `json:"base_url"`
	APIVersion   string            `json:"api_version,omitempty"`
	APIKeyCipher string            `json:"-"`
	KeyMasked    string            `json:"key_masked"`
	ExtraHeaders map[string]string `json:"extra_headers,omitempty"`
	Status       int8              `json:"status"` // 1 enabled, 2 disabled
	Remark       string            `json:"remark,omitempty"`
	ChannelCount int               `json:"channel_count"`
	ModelCount   int               `json:"model_count"`
	BoundModels  []string          `json:"bound_models,omitempty"`
	CreatedAt    time.Time         `json:"created_at"`
	UpdatedAt    time.Time         `json:"updated_at"`
}

// APIKeyAccessCheckResult describes live permission inspection for a downstream client API key.
type APIKeyAccessCheckResult struct {
	APIKeyID         uint64   `json:"api_key_id"`
	Name             string   `json:"name"`
	TenantID         uint64   `json:"tenant_id"`
	TierGroup        string   `json:"tier_group"`
	Active           bool     `json:"active"`
	Expired          bool     `json:"expired"`
	ExpiresAt        string   `json:"expires_at,omitempty"`
	AllowedModels    []string `json:"allowed_models,omitempty"`
	AccessibleModels []string `json:"accessible_models"`
	BlockedModels    []string `json:"blocked_models"`
	Message          string   `json:"message"`
}

// Cloud vendor / deployment identifiers, decoupled from wire protocol (ProviderType).
const (
	VendorAzure        = "azure"
	VendorCMCC         = "cmcc"
	VendorPrivate      = "private"
	VendorOpenAI       = "openai"
	VendorAnthropic    = "anthropic"
	VendorDeepSeek     = "deepseek"
	VendorOpenAICompat = "openai_compat"
)

// NormalizeVendor canonicalizes channel vendor tags and infers a sensible default from providerType when empty.
func NormalizeVendor(vendor, providerType string) string {
	v := strings.ToLower(strings.TrimSpace(vendor))
	switch v {
	case "azure", "azure_openai", "microsoft", "微软云":
		return VendorAzure
	case "cmcc", "yidong", "mobile", "移动云":
		return VendorCMCC
	case "private", "vllm", "sglang", "ollama", "onprem", "私有云":
		return VendorPrivate
	case "openai":
		return VendorOpenAI
	case "anthropic", "claude":
		return VendorAnthropic
	case "deepseek":
		return VendorDeepSeek
	case "openai_compat", "custom":
		return VendorOpenAICompat
	case "":
	default:
		return v
	}
	switch strings.ToLower(strings.TrimSpace(providerType)) {
	case "azure_openai":
		return VendorAzure
	case "anthropic":
		return VendorAnthropic
	case "openai":
		return VendorOpenAI
	default:
		return VendorOpenAICompat
	}
}

// SplitCapabilities parses comma-separated capability tokens into a clean ordered slice.
func SplitCapabilities(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		tok := strings.ToLower(strings.TrimSpace(p))
		if tok == "" || slices.Contains(out, tok) {
			continue
		}
		out = append(out, tok)
	}
	return out
}

// JoinCapabilities serializes a capability slice into a deduplicated comma-separated string.
func JoinCapabilities(caps []string) string {
	if len(caps) == 0 {
		return ""
	}
	out := make([]string, 0, len(caps))
	for _, c := range caps {
		tok := strings.ToLower(strings.TrimSpace(c))
		if tok == "" || slices.Contains(out, tok) {
			continue
		}
		out = append(out, tok)
	}
	return strings.Join(out, ",")
}

// ChannelTestResult describes the result of an active admin health/connectivity probe against an upstream channel.
type ChannelTestResult struct {
	ChannelID    uint64   `json:"channel_id"`
	ChannelName  string   `json:"channel_name"`
	Vendor       string   `json:"vendor"`
	ProviderType string   `json:"provider_type"`
	Success      bool     `json:"success"`
	StatusCode   int      `json:"status_code"`
	LatencyMs    int64    `json:"latency_ms"`
	ProbeTarget  string   `json:"probe_target"`
	Message      string   `json:"message"`
	TestedModel  string   `json:"tested_model,omitempty"`
	ModelsFound  []string `json:"models_found,omitempty"`
}

// ChannelModelsDiscoverResult captures upstream model discovery, diff analysis, and optional channel sync.
type ChannelModelsDiscoverResult struct {
	ChannelID      uint64   `json:"channel_id"`
	ChannelName    string   `json:"channel_name"`
	CredentialID   uint64   `json:"credential_id,omitempty"`
	CredentialName string   `json:"credential_name,omitempty"`
	Vendor         string   `json:"vendor"`
	ProviderType   string   `json:"provider_type"`
	BaseURL        string   `json:"base_url"`
	ProbeTarget    string   `json:"probe_target,omitempty"`
	Models         []string `json:"models"`
	ExistingModels []string `json:"existing_models,omitempty"`
	AddedModels    []string `json:"added_models,omitempty"`
	RemovedModels  []string `json:"removed_models,omitempty"`
	UnpricedModels []string `json:"unpriced_models,omitempty"`
	SyncedModels   []string `json:"synced_models,omitempty"`
	SyncMode       string   `json:"sync_mode,omitempty"`
	Applied        bool     `json:"applied"`
	Warning        string   `json:"warning,omitempty"`
	Message        string   `json:"message"`
}

// ModelCatalogBinding represents one channel serving a canonical model (optionally rewritten via model_mapping).
type ModelCatalogBinding struct {
	ChannelID     uint64   `json:"channel_id"`
	ChannelName   string   `json:"channel_name"`
	Vendor        string   `json:"vendor"`
	Region        string   `json:"region,omitempty"`
	ProviderType  string   `json:"provider_type"`
	UpstreamModel string   `json:"upstream_model"`
	Mapped        bool     `json:"mapped"`
	Priority      int      `json:"priority"`
	Weight        int      `json:"weight"`
	ChannelStatus int8     `json:"channel_status"`
	BreakerState  string   `json:"breaker_state"`
	EWMATTFTMs    float64  `json:"ewma_ttft_ms"`
	TierGroups    []string `json:"tier_groups,omitempty"`
}

// ModelCatalogItem aggregates model pricing, catalog metadata, and live multi-cloud channel bindings.
type ModelCatalogItem struct {
	ModelPricing
	ChannelCount int                   `json:"channel_count"`
	HealthyCount int                   `json:"healthy_count"`
	Unbound      bool                  `json:"unbound"`
	Bindings     []ModelCatalogBinding `json:"bindings"`
}

type modelCatalogPreset struct {
	DisplayName   string
	ProviderOwner string
	ContextWindow int
	Capabilities  []string
	Description   string
}

var builtinCatalogPresets = map[string]modelCatalogPreset{
	"gpt-4o": {
		DisplayName: "GPT-4o", ProviderOwner: "OpenAI", ContextWindow: 128000,
		Capabilities: []string{"chat", "stream", "vision", "tools", "json"},
		Description:  "通用多模态旗舰模型，适合复杂推理与跨模态理解（微软云 Azure / OpenAI 主力部署）",
	},
	"gpt-4o-mini": {
		DisplayName: "GPT-4o Mini", ProviderOwner: "OpenAI", ContextWindow: 128000,
		Capabilities: []string{"chat", "stream", "vision", "tools", "json"},
		Description:  "高性价比轻量多模态模型，适合客服、摘要与高并发分类路由",
	},
	"deepseek-chat": {
		DisplayName: "DeepSeek Chat (V3)", ProviderOwner: "DeepSeek", ContextWindow: 128000,
		Capabilities: []string{"chat", "stream", "tools", "json"},
		Description:  "中文与代码生成高性价比模型，支持移动云 MaaS 与私有化部署",
	},
	"deepseek-reasoner": {
		DisplayName: "DeepSeek Reasoner (R1)", ProviderOwner: "DeepSeek", ContextWindow: 128000,
		Capabilities: []string{"chat", "stream", "reasoning"},
		Description:  "强推理思维链模型，支持 <think> / reasoning_content 透明流式透传",
	},
	"claude-3-5-sonnet": {
		DisplayName: "Claude 3.5 Sonnet", ProviderOwner: "Anthropic", ContextWindow: 200000,
		Capabilities: []string{"chat", "stream", "vision", "tools"},
		Description:  "工程编码与长文本写作标杆，支持原生 /v1/messages 与 OpenAI 协议互转",
	},
	"text-embedding-3-small": {
		DisplayName: "Text Embedding 3 Small", ProviderOwner: "OpenAI", ContextWindow: 8191,
		Capabilities: []string{"embedding"},
		Description:  "轻量向量化模型，支持 Azure / OpenAI / 私有网关统一向量检索",
	},
	"bge-reranker-v2-m3": {
		DisplayName: "BGE Reranker v2 M3", ProviderOwner: "BAAI", ContextWindow: 8192,
		Capabilities: []string{"rerank"},
		Description:  "多语种 RAG 精排模型，适合知识库文档二次打分重排",
	},
	"dall-e-3": {
		DisplayName: "DALL-E 3", ProviderOwner: "OpenAI", ContextWindow: 0,
		Capabilities: []string{"image_gen"},
		Description:  "高质量文本生图模型，按次固定扣费并支持微软云 Azure 镜像部署",
	},
	"gpt-image-1": {
		DisplayName: "GPT Image 1", ProviderOwner: "OpenAI", ContextWindow: 0,
		Capabilities: []string{"image_gen"},
		Description:  "新一代图像生成与指令编辑模型，按次计费",
	},
	"tts-1": {
		DisplayName: "TTS-1", ProviderOwner: "OpenAI", ContextWindow: 0,
		Capabilities: []string{"audio_tts"},
		Description:  "低延迟实时语音合成（MP3/WAV），按千字符近似输入量结算",
	},
	"tts-1-hd": {
		DisplayName: "TTS-1 HD", ProviderOwner: "OpenAI", ContextWindow: 0,
		Capabilities: []string{"audio_tts"},
		Description:  "高保真播报级语音合成模型",
	},
	"whisper-1": {
		DisplayName: "Whisper-1", ProviderOwner: "OpenAI", ContextWindow: 0,
		Capabilities: []string{"audio_stt"},
		Description:  "多语种高精度语音转文字识别模型",
	},
	"qwen-max": {
		DisplayName: "通义千问 Qwen-Max", ProviderOwner: "Qwen", ContextWindow: 128000,
		Capabilities: []string{"chat", "stream", "tools", "json"},
		Description:  "中文旗舰商用大模型，移动云 / 政企专有云常用接入型号",
	},
	"qwen2.5-72b-instruct": {
		DisplayName: "Qwen2.5-72B Instruct", ProviderOwner: "Qwen", ContextWindow: 128000,
		Capabilities: []string{"chat", "stream", "tools", "json"},
		Description:  "开源旗舰千问模型，常通过 vLLM/SGLang 部署于企业私有 GPU 集群",
	},
	"deepseek-v3": {
		DisplayName: "DeepSeek-V3 (标准别名)", ProviderOwner: "DeepSeek", ContextWindow: 128000,
		Capabilities: []string{"chat", "stream", "tools", "json"},
		Description:  "DeepSeek-V3 标准化逻辑模型，可通过渠道 model_mapping 映射至云厂商内部 ID",
	},
	"deepseek-r1": {
		DisplayName: "DeepSeek-R1 (标准别名)", ProviderOwner: "DeepSeek", ContextWindow: 128000,
		Capabilities: []string{"chat", "stream", "reasoning"},
		Description:  "DeepSeek-R1 标准化逻辑模型，适用于微软云/移动云/私有云统一调用",
	},
	"glm-4-plus": {
		DisplayName: "智谱 GLM-4-Plus", ProviderOwner: "Zhipu", ContextWindow: 128000,
		Capabilities: []string{"chat", "stream", "tools", "json"},
		Description:  "国内政务/运营商 MaaS 常见商用通用模型",
	},
	"bge-m3": {
		DisplayName: "BGE-M3 多语种向量", ProviderOwner: "BAAI", ContextWindow: 8192,
		Capabilities: []string{"embedding"},
		Description:  "私有化 RAG 默认开源多语种密集+稀疏检索向量模型",
	},
}

// ApplyCatalogMetadataDefaults fills empty display/owner/capability fields from built-in presets or model name heuristics.
func ApplyCatalogMetadataDefaults(p *ModelPricing) {
	if p == nil {
		return
	}
	key := strings.ToLower(strings.TrimSpace(p.Model))
	if preset, ok := builtinCatalogPresets[key]; ok {
		if p.DisplayName == "" {
			p.DisplayName = preset.DisplayName
		}
		if p.ProviderOwner == "" {
			p.ProviderOwner = preset.ProviderOwner
		}
		if p.ContextWindow == 0 {
			p.ContextWindow = preset.ContextWindow
		}
		if len(p.Capabilities) == 0 {
			p.Capabilities = slices.Clone(preset.Capabilities)
		}
		if p.Description == "" {
			p.Description = preset.Description
		}
		return
	}
	if p.DisplayName == "" {
		p.DisplayName = p.Model
	}
	if len(p.Capabilities) == 0 {
		switch p.ModelType {
		case "embedding":
			p.Capabilities = []string{"embedding"}
		case "rerank":
			p.Capabilities = []string{"rerank"}
		case "image":
			p.Capabilities = []string{"image_gen"}
		case "audio_tts":
			p.Capabilities = []string{"audio_tts"}
		case "audio_stt":
			p.Capabilities = []string{"audio_stt"}
		default:
			p.Capabilities = []string{"chat", "stream"}
		}
	}
}

// Stage8SeedPricings returns the complete enterprise model catalog seed list (12 core + 6 multi-cloud/private models).
func Stage8SeedPricings() []ModelPricing {
	base := DefaultModelPricings()
	extra := []ModelPricing{
		{ID: 13, Model: "qwen-max", ModelType: "chat", InputMicroPer1K: 1000, OutputMicroPer1K: 3000, CachedInputMicro1K: 500, Status: 1},
		{ID: 14, Model: "qwen2.5-72b-instruct", ModelType: "chat", InputMicroPer1K: 160, OutputMicroPer1K: 480, CachedInputMicro1K: 80, Status: 1},
		{ID: 15, Model: "deepseek-v3", ModelType: "chat", InputMicroPer1K: 135, OutputMicroPer1K: 550, CachedInputMicro1K: 35, Status: 1},
		{ID: 16, Model: "deepseek-r1", ModelType: "chat", InputMicroPer1K: 275, OutputMicroPer1K: 1100, CachedInputMicro1K: 70, Status: 1},
		{ID: 17, Model: "glm-4-plus", ModelType: "chat", InputMicroPer1K: 500, OutputMicroPer1K: 500, CachedInputMicro1K: 250, Status: 1},
		{ID: 18, Model: "bge-m3", ModelType: "embedding", InputMicroPer1K: 12, OutputMicroPer1K: 0, CachedInputMicro1K: 12, Status: 1},
	}
	all := make([]ModelPricing, 0, len(base)+len(extra))
	all = append(all, base...)
	all = append(all, extra...)
	for i := range all {
		ApplyCatalogMetadataDefaults(&all[i])
	}
	return all
}

// DefaultPricingForModel constructs a sensible starter ModelPricing entry for an unpriced model,
// preferring built-in seed pricings when available and otherwise inferring rates from modelType.
func DefaultPricingForModel(model, modelType string) ModelPricing {
	trimmed := strings.TrimSpace(model)
	key := strings.ToLower(trimmed)
	for _, seed := range Stage8SeedPricings() {
		if strings.ToLower(strings.TrimSpace(seed.Model)) == key {
			seed.ID = 0
			seed.Model = trimmed
			seed.Status = 1
			return seed
		}
	}

	mt := strings.ToLower(strings.TrimSpace(modelType))
	if mt == "" {
		mt = "chat"
	}
	p := ModelPricing{
		Model:     trimmed,
		ModelType: mt,
		Status:    1,
	}
	switch mt {
	case "embedding":
		p.InputMicroPer1K = 20
		p.CachedInputMicro1K = 20
	case "rerank":
		p.InputMicroPer1K = 25
		p.CachedInputMicro1K = 25
	case "image":
		p.PerCallMicro = 20000
	case "audio_tts":
		p.InputMicroPer1K = 7500
		p.CachedInputMicro1K = 7500
	case "audio_stt":
		p.InputMicroPer1K = 50000
		p.CachedInputMicro1K = 50000
	default:
		p.ModelType = "chat"
		p.InputMicroPer1K = 500
		p.OutputMicroPer1K = 1500
		p.CachedInputMicro1K = 250
	}
	ApplyCatalogMetadataDefaults(&p)
	return p
}
