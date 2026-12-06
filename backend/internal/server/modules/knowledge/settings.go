package knowledge

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/j0x3n/x-console/backend/internal/server/httpx"
	"github.com/j0x3n/x-console/backend/internal/server/modules/knowledge/api"
	"github.com/j0x3n/x-console/backend/internal/server/settings"
)

const (
	// OptionsKey holds the module's settings.
	OptionsKey         = "knowledge.options"
	googleAPIKeySecret = "knowledge.google_api_key"

	// DefaultModel is the embedding model used when the setting is empty.
	DefaultModel       = "text-embedding-3-small"
	DefaultGoogleModel = "gemini-embedding-001"
	DefaultGoogleBase  = "https://generativelanguage.googleapis.com/v1beta/openai"
)

func defaults() api.KnowledgeSettings {
	return api.KnowledgeSettings{Enabled: false, Model: "", Sources: slices.Clone(AllSources)}
}

func (m *Module) options(ctx context.Context) api.KnowledgeSettings {
	var saved api.KnowledgeSettings
	err := m.d.Settings.Get(ctx, OptionsKey, &saved)
	if err == nil {
		if saved.Sources == nil {
			saved.Sources = []string{}
		}
		return saved
	}
	if !errors.Is(err, settings.ErrNotSet) {
		m.d.Log.Warn("load knowledge settings", "err", err)
	}
	return defaults()
}

func isGoogleProvider(o api.KnowledgeSettings) bool {
	return o.EmbedProvider != nil && *o.EmbedProvider == api.Google
}

func googleBaseURL(o api.KnowledgeSettings) string {
	if o.GoogleBaseUrl != nil && strings.TrimSpace(*o.GoogleBaseUrl) != "" {
		return strings.TrimSpace(*o.GoogleBaseUrl)
	}
	return DefaultGoogleBase
}

// model is the embedding model in use.
func model(o api.KnowledgeSettings) string {
	if o.Model != "" {
		return o.Model
	}
	if isGoogleProvider(o) {
		return DefaultGoogleModel
	}
	return DefaultModel
}

// providerID is the AI provider for embeddings, 0 for the fast AI one (B197).
func providerID(o api.KnowledgeSettings) int64 {
	if o.ProviderId == nil || *o.ProviderId < 0 {
		return 0
	}
	return *o.ProviderId
}

// indexKey tells vectors from different providers and models apart, so that
// switching either rebuilds the index. Without a chosen provider it is the
// model alone, as before B197.
func indexKey(o api.KnowledgeSettings) string {
	if isGoogleProvider(o) {
		return "google/" + model(o)
	}
	if id := providerID(o); id > 0 {
		return fmt.Sprintf("p%d/%s", id, model(o))
	}
	return model(o)
}

func (m *Module) googleAPIKey(ctx context.Context) string {
	var key string
	err := m.d.Settings.Get(ctx, googleAPIKeySecret, &key)
	if err != nil {
		if !errors.Is(err, settings.ErrNotSet) {
			m.d.Log.Warn("load knowledge google api key", "err", err)
		}
		return ""
	}
	return strings.TrimSpace(key)
}

func (m *Module) settingsView(ctx context.Context, o api.KnowledgeSettings) api.KnowledgeSettings {
	view := m.withFolderPaths(ctx, o)
	view.GoogleApiKey = nil
	view.ClearGoogleApiKey = nil
	view.GoogleApiKeySet = ptr(m.googleAPIKey(ctx) != "")
	return view
}

func validateGoogleBaseURL(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	if utf8.RuneCountInString(trimmed) > 200 {
		return "", httpx.Invalid("Google 接口地址太长了")
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", httpx.Invalid("Google 接口地址要是 http 或 https 地址")
	}
	return strings.TrimRight(u.String(), "/"), nil
}

// GetKnowledgeSettings implements api.ServerInterface.
func (m *Module) GetKnowledgeSettings(w http.ResponseWriter, r *http.Request) {
	httpx.JSON(w, http.StatusOK, m.settingsView(r.Context(), m.options(r.Context())))
}

// PutKnowledgeSettings implements api.ServerInterface.
func (m *Module) PutKnowledgeSettings(w http.ResponseWriter, r *http.Request) {
	var body api.KnowledgeSettings
	if err := httpx.Decode(r, &body); fail(w, r, err) {
		return
	}
	body.Model = strings.TrimSpace(body.Model)
	if utf8.RuneCountInString(body.Model) > 100 {
		httpx.Fail(w, r, httpx.Invalid("模型名太长了"))
		return
	}
	if body.EmbedProvider != nil && !body.EmbedProvider.Valid() {
		httpx.Fail(w, r, httpx.Invalid("不认识的嵌入来源"))
		return
	}
	if body.GoogleBaseUrl != nil {
		cleanURL, err := validateGoogleBaseURL(*body.GoogleBaseUrl)
		if err != nil {
			httpx.Fail(w, r, err)
			return
		}
		if cleanURL == "" {
			body.GoogleBaseUrl = nil
		} else {
			body.GoogleBaseUrl = &cleanURL
		}
	}
	var clean []string
	for _, s := range AllSources {
		if slices.Contains(body.Sources, s) {
			clean = append(clean, s)
		}
	}
	for _, s := range body.Sources {
		if !slices.Contains(AllSources, s) {
			httpx.Fail(w, r, httpx.Invalid("不认识的来源："+s))
			return
		}
	}
	if clean == nil {
		clean = []string{}
	}
	body.Sources = clean
	if err := m.cleanDriveFolders(r.Context(), &body); err != nil {
		httpx.Fail(w, r, httpx.Invalid(err.Error()))
		return
	}
	if isGoogleProvider(body) {
		body.ProviderId = nil
	} else if id := providerID(body); id > 0 {
		if em, ok := m.embedder(); !ok || !em.Available(r.Context(), id) {
			httpx.Fail(w, r, httpx.Invalid("找不到这个 AI 供应商"))
			return
		}
	} else {
		body.ProviderId = nil
	}
	if body.ClearGoogleApiKey != nil && *body.ClearGoogleApiKey {
		if err := m.d.Settings.Delete(r.Context(), googleAPIKeySecret); fail(w, r, err) {
			return
		}
	} else if body.GoogleApiKey != nil {
		if key := strings.TrimSpace(*body.GoogleApiKey); key != "" {
			if utf8.RuneCountInString(key) > 200 {
				httpx.Fail(w, r, httpx.Invalid("Google API Key 太长了"))
				return
			}
			if err := m.d.Settings.SetSecret(r.Context(), googleAPIKeySecret, key); fail(w, r, err) {
				return
			}
		}
	}
	body.GoogleApiKey = nil
	body.GoogleApiKeySet = nil
	body.ClearGoogleApiKey = nil
	err := m.d.Settings.Set(r.Context(), OptionsKey, body)
	m.d.Audit.Record(r.Context(), "knowledge.settings", "", map[string]any{
		"enabled":       body.Enabled,
		"sources":       body.Sources,
		"embedProvider": body.EmbedProvider,
		"provider":      providerID(body),
		"driveFolders":  driveFolderIDs(body),
	}, err)
	if fail(w, r, err) {
		return
	}
	httpx.JSON(w, http.StatusOK, m.settingsView(r.Context(), body))
}
