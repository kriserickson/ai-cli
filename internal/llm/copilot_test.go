package llm

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kriserickson/ai-cli/internal/config"
)

func stubGHAuthToken(t *testing.T, fn func(hostname string) ([]byte, error)) {
	t.Helper()
	orig := ghAuthToken
	ghAuthToken = fn
	t.Cleanup(func() {
		ghAuthToken = orig
	})
}

func TestCopilotToken_ConfiguredKeyWins(t *testing.T) {
	stubGHAuthToken(t, func(string) ([]byte, error) {
		t.Fatal("ghAuthToken should not be called when APIKey is configured")
		return nil, nil
	})
	cfg := config.DefaultConfig()
	cfg.Provider.Copilot.BaseURL = "http://custom-gateway.local"
	cfg.Provider.Copilot.APIKey = "gho_configured"

	token, err := CopilotToken(cfg)
	if err != nil {
		t.Fatalf("CopilotToken error: %v", err)
	}
	if token != "gho_configured" {
		t.Errorf("token = %q, want configured key", token)
	}
}

func TestCopilotToken_NoGitHubCLI(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	cfg := config.DefaultConfig()

	_, err := CopilotToken(cfg)
	if err == nil || !strings.Contains(err.Error(), "gh auth login --hostname github.com") {
		t.Fatalf("err = %v, want hint to run gh auth login --hostname github.com", err)
	}
}

func TestCopilotToken_SelectsGitHubComExplicitly(t *testing.T) {
	t.Setenv("GH_HOST", "ghe.internal.example")

	trustedURLs := []string{
		"https://api.githubcopilot.com",
		"https://api.githubcopilot.com/",
		"https://api.githubcopilot.com:443",
		"https://API.GITHUBCOPILOT.COM",
		"https://api.individual.githubcopilot.com",
		"https://api.business.githubcopilot.com",
		"https://api.enterprise.githubcopilot.com",
	}

	for _, baseURL := range trustedURLs {
		t.Run(baseURL, func(t *testing.T) {
			var gotHost string
			stubGHAuthToken(t, func(hostname string) ([]byte, error) {
				gotHost = hostname
				return []byte("gho_public_token\n"), nil
			})

			cfg := config.DefaultConfig()
			cfg.Provider.Copilot.BaseURL = baseURL

			token, err := CopilotToken(cfg)
			if err != nil {
				t.Fatalf("CopilotToken(%q) error: %v", baseURL, err)
			}
			if gotHost != "github.com" {
				t.Errorf("gh hostname = %q, want github.com", gotHost)
			}
			if token != "gho_public_token" {
				t.Errorf("token = %q, want gho_public_token", token)
			}
		})
	}
}

func TestCopilotToken_RejectsUntrustedEndpointsWithoutExplicitKey(t *testing.T) {
	untrustedURLs := []string{
		"",
		"http://api.githubcopilot.com",
		"https://gateway.example.com",
		"http://localhost:8080",
		"https://api.githubcopilot.com:8443",
		"https://user@api.githubcopilot.com",
		"https://api.githubcopilot.com@evil.example",
		"https://api.githubcopilot.com.evil.example",
		"https://api.githubcopilot.com/proxy",
		"https://api.githubcopilot.com?foo=bar",
		"https://api.githubcopilot.com#frag",
	}

	for _, baseURL := range untrustedURLs {
		t.Run(baseURL, func(t *testing.T) {
			stubGHAuthToken(t, func(string) ([]byte, error) {
				t.Fatalf("ghAuthToken must not be called for untrusted endpoint %q", baseURL)
				return nil, nil
			})

			cfg := config.DefaultConfig()
			cfg.Provider.Copilot.BaseURL = baseURL
			cfg.Provider.Copilot.APIKey = ""

			_, err := CopilotToken(cfg)
			if err == nil || !strings.Contains(err.Error(), "llm_key") {
				t.Fatalf("CopilotToken(%q) err = %v, want explicit llm_key error", baseURL, err)
			}
		})
	}
}

func TestNewClient_CopilotRejectsUntrustedEndpointWithoutKey(t *testing.T) {
	stubGHAuthToken(t, func(string) ([]byte, error) {
		t.Fatal("ghAuthToken must not be called for custom HTTP server")
		return nil, nil
	})
	server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, _ *http.Request) {
		t.Fatal("untrusted server should not be contacted")
	}))
	defer server.Close()

	cfg := config.DefaultConfig()
	cfg.Provider.Default = config.ProviderCopilot
	cfg.Provider.Model = "gpt-4.1"
	cfg.Provider.Copilot.BaseURL = server.URL
	cfg.Provider.Copilot.APIKey = ""

	_, err := NewClient(cfg, nil, "")
	if err == nil || !strings.Contains(err.Error(), "llm_key") {
		t.Fatalf("NewClient() err = %v, want explicit llm_key error", err)
	}
}

func TestNewClient_CopilotProvider(t *testing.T) {
	var gotAuth string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"{\"type\":\"command\",\"command\":\"ls\"}"}}]}`))
	}))
	defer server.Close()

	cfg := config.DefaultConfig()
	cfg.Provider.Default = config.ProviderCopilot
	cfg.Provider.Model = "gpt-4.1"
	cfg.Provider.Copilot.BaseURL = server.URL
	cfg.Provider.Copilot.APIKey = "gho_test"

	client, err := NewClient(cfg, nil, "")
	if err != nil {
		t.Fatalf("NewClient error: %v", err)
	}
	if _, err := client.Chat("sys", "list files"); err != nil {
		t.Fatalf("Chat error: %v", err)
	}
	if gotAuth != "Bearer gho_test" {
		t.Errorf("Authorization = %q, want Bearer gho_test", gotAuth)
	}
}

func TestFetchCopilotModels_FiltersPickerAndChatCompletions(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"data":[
			{"id":"gpt-4.1","name":"GPT-4.1","vendor":"Azure OpenAI","model_picker_enabled":true,"supported_endpoints":["/chat/completions","/responses"]},
			{"id":"gpt-4o-legacy","name":"GPT-4o","vendor":"Azure OpenAI","model_picker_enabled":true},
			{"id":"grok-4.5","name":"Grok 4.5","vendor":"xAI","model_picker_enabled":true,"supported_endpoints":["/responses"]},
			{"id":"claude-messages-only","name":"Claude","vendor":"Anthropic","model_picker_enabled":true,"supported_endpoints":["/v1/messages"]},
			{"id":"empty-endpoints","name":"Empty","vendor":"OpenAI","model_picker_enabled":true,"supported_endpoints":[]},
			{"id":"text-embedding-3-small","name":"Embedding","vendor":"Azure OpenAI","model_picker_enabled":false,"supported_endpoints":["/chat/completions"]}
		]}`))
	}))
	defer server.Close()

	models, err := FetchCopilotModels(server.URL, "gho_test")
	if err != nil {
		t.Fatalf("FetchCopilotModels error: %v", err)
	}
	if len(models) != 2 || models[0].ID != "gpt-4.1" || models[1].ID != "gpt-4o-legacy" {
		t.Errorf("models = %+v, want [gpt-4.1 gpt-4o-legacy]", models)
	}
}
