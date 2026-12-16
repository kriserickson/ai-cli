package llm

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os/exec"
	"slices"
	"strings"
	"time"

	"github.com/kriserickson/ai-cli/internal/config"
)

const (
	copilotGitHubHost              = "github.com"
	copilotChatCompletionsEndpoint = "/chat/completions"
)

var ghAuthToken = func(hostname string) ([]byte, error) {
	return exec.CommandContext(context.Background(), "gh", "auth", "token", "--hostname", hostname).Output()
}

// trustedCopilotGitHubHost returns the GitHub CLI hostname whose token may be
// automatically sent to baseURL. Only trusted HTTPS Copilot API endpoints are
// allowed; custom or plain-HTTP endpoints require an explicit llm_key.
func trustedCopilotGitHubHost(baseURL string) (string, bool) {
	u, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil {
		return "", false
	}
	if !strings.EqualFold(u.Scheme, "https") || u.Opaque != "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", false
	}
	if u.Path != "" && u.Path != "/" {
		return "", false
	}
	if port := u.Port(); port != "" && port != "443" {
		return "", false
	}
	switch strings.ToLower(u.Hostname()) {
	case "api.githubcopilot.com",
		"api.individual.githubcopilot.com",
		"api.business.githubcopilot.com",
		"api.enterprise.githubcopilot.com":
		return copilotGitHubHost, true
	default:
		return "", false
	}
}

// CopilotToken returns the GitHub token used to call the Copilot API.
// An explicitly configured key wins; otherwise the token of the GitHub CLI
// login is used for trusted HTTPS Copilot endpoints, so
// `gh auth login --hostname github.com` is all the setup Copilot needs.
func CopilotToken(cfg *config.Config) (string, error) {
	if key := strings.TrimSpace(cfg.Provider.Copilot.APIKey); key != "" {
		return key, nil
	}
	host, ok := trustedCopilotGitHubHost(cfg.Provider.Copilot.BaseURL)
	if !ok {
		return "", fmt.Errorf("copilot custom endpoint %q requires an explicit llm_key (automatic GitHub CLI auth is only allowed for trusted HTTPS Copilot endpoints)", cfg.Provider.Copilot.BaseURL)
	}
	out, err := ghAuthToken(host)
	token := strings.TrimSpace(string(out))
	if err != nil || token == "" {
		return "", fmt.Errorf("no GitHub login found for copilot (%s). Run: gh auth login --hostname %s", host, host)
	}
	return token, nil
}

type copilotModelsResponse struct {
	Data []struct {
		ID                 string   `json:"id"`
		Name               string   `json:"name"`
		Vendor             string   `json:"vendor"`
		ModelPickerEnabled bool     `json:"model_picker_enabled"`
		SupportedEndpoints []string `json:"supported_endpoints"`
	} `json:"data"`
}

func supportsCopilotChatCompletions(endpoints []string) bool {
	if endpoints == nil {
		return true
	}
	return slices.Contains(endpoints, copilotChatCompletionsEndpoint)
}

// FetchCopilotModels lists the chat models available to the Copilot account.
func FetchCopilotModels(baseURL, token string) ([]ModelInfo, error) {
	client := &http.Client{Timeout: 60 * time.Second}
	req, err := http.NewRequestWithContext(context.Background(), "GET", strings.TrimRight(baseURL, "/")+"/models", http.NoBody)
	if err != nil {
		return nil, fmt.Errorf("create Copilot models request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+token)

	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("fetch Copilot models: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("copilot models API error (%d): %s", resp.StatusCode, string(body))
	}

	var cr copilotModelsResponse
	if err := json.NewDecoder(resp.Body).Decode(&cr); err != nil {
		return nil, fmt.Errorf("decode Copilot models: %w", err)
	}

	models := make([]ModelInfo, 0, len(cr.Data))
	for _, m := range cr.Data {
		if m.ModelPickerEnabled && supportsCopilotChatCompletions(m.SupportedEndpoints) {
			models = append(models, ModelInfo{ID: m.ID, Name: m.Name, Company: m.Vendor})
		}
	}
	return models, nil
}
