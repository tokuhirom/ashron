package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/tokuhirom/ashron/internal/api"
	"github.com/tokuhirom/ashron/internal/config"
)

const (
	searchResults       = 8
	searchTimeout       = 30 * time.Second
	maxSearchSnippet    = 1500
	maxSearchReplyBytes = 5 << 20
)

type searchHit struct{ title, url, text string }

// WebSearch asks the configured search service.
func WebSearch(ctx context.Context, cfg *config.ToolsConfig, toolCallID string, argsJSON string) api.ToolResult {
	var args struct {
		Query string `json:"query"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
		return errorResult(toolCallID, fmt.Errorf("invalid arguments: %w", err))
	}
	if strings.TrimSpace(args.Query) == "" {
		return errorResult(toolCallID, errors.New("query is required"))
	}
	if cfg.WebSearch == nil {
		return errorResult(toolCallID, errors.New("web search is not configured"))
	}

	ctx, cancel := context.WithTimeout(ctx, searchTimeout)
	defer cancel()
	hits, err := searchWeb(ctx, cfg.WebSearch, args.Query)
	if err != nil {
		return errorResult(toolCallID, fmt.Errorf("%s: %w", cfg.WebSearch.Provider, err))
	}
	if len(hits) == 0 {
		return api.ToolResult{ToolCallID: toolCallID, Output: "No results."}
	}
	var out strings.Builder
	for i, h := range hits[:min(len(hits), searchResults)] {
		fmt.Fprintf(&out, "%d. %s\n   %s\n", i+1, h.title, h.url)
		if text := strings.Join(strings.Fields(h.text), " "); text != "" {
			fmt.Fprintf(&out, "   %s\n", clipLine(text, maxSearchSnippet))
		}
	}
	return api.ToolResult{ToolCallID: toolCallID, Output: out.String()}
}

func searchWeb(ctx context.Context, cfg *config.WebSearchConfig, query string) ([]searchHit, error) {
	base := strings.TrimSuffix(cfg.BaseURL, "/")
	var hits []searchHit
	switch cfg.Provider {
	case "exa":
		var res struct {
			Results []struct {
				Title, URL string
				Highlights []string
			}
		}
		err := searchRequest(ctx, http.MethodPost, base+"/search", map[string]any{
			"query": query, "numResults": searchResults, "contents": map[string]any{"highlights": true},
		}, map[string]string{"x-api-key": cfg.APIKey}, &res)
		for _, r := range res.Results {
			hits = append(hits, searchHit{r.Title, r.URL, strings.Join(r.Highlights, " … ")})
		}
		return hits, err

	case "tavily":
		var res struct {
			Results []struct{ Title, URL, Content string }
		}
		err := searchRequest(ctx, http.MethodPost, base+"/search", map[string]any{
			"query": query, "max_results": searchResults,
		}, map[string]string{"Authorization": "Bearer " + cfg.APIKey}, &res)
		for _, r := range res.Results {
			hits = append(hits, searchHit{r.Title, r.URL, r.Content})
		}
		return hits, err

	case "brave":
		var res struct {
			Web struct {
				Results []struct{ Title, URL, Description string }
			}
		}
		params := url.Values{"q": {query}, "count": {fmt.Sprint(searchResults)}}
		err := searchRequest(ctx, http.MethodGet, base+"/res/v1/web/search?"+params.Encode(), nil,
			map[string]string{"X-Subscription-Token": cfg.APIKey}, &res)
		for _, r := range res.Web.Results {
			hits = append(hits, searchHit{r.Title, r.URL, r.Description})
		}
		return hits, err

	case "searxng":
		var res struct {
			Results []struct{ Title, URL, Content string }
		}
		headers := map[string]string{}
		if cfg.APIKey != "" {
			headers["Authorization"] = "Bearer " + cfg.APIKey
		}
		params := url.Values{"q": {query}, "format": {"json"}}
		err := searchRequest(ctx, http.MethodGet, base+"/search?"+params.Encode(), nil, headers, &res)
		for _, r := range res.Results {
			hits = append(hits, searchHit{r.Title, r.URL, r.Content})
		}
		return hits, err
	}
	return nil, errors.New("unknown search provider")
}

func searchRequest(ctx context.Context, method, target string, payload any, headers map[string]string, result any) error {
	var body io.Reader
	if payload != nil {
		b, err := json.Marshal(payload)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, target, body)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "ashron/1.0")
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxSearchReplyBytes))
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s: %s", resp.Status, clipLine(strings.TrimSpace(string(data)), 500))
	}
	if err := json.Unmarshal(data, result); err != nil {
		return fmt.Errorf("unexpected reply: %w", err)
	}
	return nil
}
