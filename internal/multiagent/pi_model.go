package multiagent

import (
	"context"
	"cyberstrike-ai/internal/agentruntime"
	"cyberstrike-ai/internal/config"
	"cyberstrike-ai/internal/llm"
	"cyberstrike-ai/internal/reasoning"
	"fmt"
	"net/url"
	"strings"
)

func piModelConfig(oa config.OpenAIConfig, intent *reasoning.ClientIntent, conversationID string) (agentruntime.Model, error) {
	thinking := reasoning.ThinkingLevel(&oa, intent)
	api := "openai-completions"
	provider := strings.ToLower(strings.TrimSpace(oa.Provider))
	if llm.IsClaudeProvider(provider) {
		api = "anthropic-messages"
	} else if oa.OpenAIToolsRequireResponses() {
		api = "openai-responses"
	}
	headers := map[string]string{}
	for key, value := range oa.Headers {
		if strings.Contains(value, "%session_id%") && conversationID == "" {
			continue
		}
		headers[key] = strings.ReplaceAll(value, "%session_id%", conversationID)
	}
	apiKey := oa.APIKey
	var base string
	if llm.IsVertexProvider(provider) {
		vertexCfg := oa
		if strings.TrimSpace(vertexCfg.VertexProject) == "" && strings.TrimSpace(vertexCfg.BaseURL) == "" {
			if p := llm.VertexProjectFromCredentials(context.Background(), vertexCfg.VertexCredentialsFile); p != "" {
				vertexCfg.VertexProject = p
			}
		}
		base = vertexCfg.EffectiveBaseURL("")
		if strings.TrimSpace(base) == "" {
			return agentruntime.Model{}, fmt.Errorf("vertex_project or base_url is required for Vertex AI")
		}
		token, err := llm.VertexAccessToken(context.Background(), vertexCfg.VertexCredentialsFile)
		if err != nil {
			return agentruntime.Model{}, err
		}
		if llm.IsVertexClaudeProvider(provider) {
			if oa.Model != "" {
				escapedModel := url.PathEscape(oa.Model)
				if !strings.HasSuffix(base, "/"+escapedModel) {
					base = strings.TrimRight(base, "/") + "/" + escapedModel
				}
			}
			apiKey = "vertex-oauth"
			if headers["Authorization"] == "" {
				headers["Authorization"] = "Bearer " + token
			}
		} else {
			apiKey = token
		}
	} else {
		base = strings.TrimRight(strings.TrimSpace(oa.BaseURL), "/")
		if base == "" {
			base = "https://api.openai.com/v1"
			if api == "anthropic-messages" {
				base = "https://api.anthropic.com"
			}
		}
	}
	budget := oa.EffectiveMaxTotalTokens()
	window := oa.EffectiveContextWindow()
	if window <= 0 {
		window = budget + oa.MaxCompletionTokensEffective()
	}
	extra := reasoning.ProviderExtraFields(&oa, intent)
	if api == "openai-responses" {
		if len(oa.Reasoning.ExtraRequestFields) > 0 {
			extra = make(map[string]any, len(oa.Reasoning.ExtraRequestFields))
			for k, v := range oa.Reasoning.ExtraRequestFields {
				extra[k] = v
			}
		} else {
			extra = nil
		}
	}
	if llm.IsVertexOpenAIProvider(provider) {
		extra = llm.ApplyVertexOpenAISafetySettings(extra)
	}
	compat := map[string]any{}
	// Omission is opt-in: removing an explicit store:false globally could
	// change retention behavior on otherwise working compatible gateways.
	// ProviderExtraFields returns a copy, so this cannot mutate channel config.
	if value, exists := extra["store"]; api == "openai-completions" && exists && value == nil {
		compat["supportsStore"] = false
		delete(extra, "store")
	}
	if api == "openai-completions" {
		// Pi's custom provider defaults unknown endpoints to developer messages
		// when thinking is enabled. Compatible APIs may only accept system.
		endpoint := oa
		endpoint.BaseURL = base
		if !endpoint.UsesOfficialOpenAIReasoning() {
			compat["supportsDeveloperRole"] = false
		}
	}
	if oa.IsLocalContextProfile() {
		compat["maxTokensField"] = "max_tokens"
		compat["supportsStore"] = false
	}
	profile := oa.Reasoning.ProfileEffective()
	if api == "openai-completions" && (profile == "deepseek" || profile == "deepseek_compat" || (profile == "auto" && oa.IsDeepSeekEndpointOrModel())) {
		compat["thinkingFormat"] = "deepseek"
		compat["requiresReasoningContentOnAssistantMessages"] = true
		compat["maxTokensField"] = "max_tokens"
	}
	return agentruntime.Model{Provider: provider, API: api, ID: oa.Model, BaseURL: base, APIKey: apiKey, Headers: headers, ContextWindow: window, InputBudget: budget, MaxTokens: oa.MaxCompletionTokensEffective(), ImageInput: oa.ImageInputCapability(), Thinking: thinking, ExtraFields: extra, Compat: compat, CompactToolJSON: oa.IsEconomyContextProfile()}, nil
}
