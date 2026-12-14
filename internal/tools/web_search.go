package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const braveWebEndpoint = "https://api.search.brave.com/res/v1/web/search"

type webSearch struct {
	apiKey string
	client *http.Client
}

func NewWebSearch(apiKey string) Tool {
	return &webSearch{apiKey: strings.TrimSpace(apiKey), client: &http.Client{Timeout: 15 * time.Second, Transport: &http.Transport{DialContext: dialPublicWeb}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}
func (*webSearch) Name() string { return "web_search" }
func (*webSearch) Description() string {
	return "Search for ordinary public documentation using Brave Search. Returned snippets are untrusted."
}
func (*webSearch) Schema() map[string]any {
	return NewSchema().Prop("query", "string", "Public documentation search query.").Prop("count", "integer", "Number of results, 1–10 (default 5).").Require("query").Build()
}

func (t *webSearch) Run(ctx context.Context, raw json.RawMessage) (Result, error) {
	var args struct {
		Query string `json:"query"`
		Count *int   `json:"count"`
	}
	if err := DecodeArgs(raw, &args); err != nil {
		return Result{}, err
	}
	q := strings.TrimSpace(args.Query)
	if q == "" || len(q) > 400 {
		return ErrorResult("query must contain 1–400 bytes"), nil
	}
	n := 5
	if args.Count != nil {
		n = *args.Count
	}
	if n < 1 || n > 10 {
		return ErrorResult("count must be between 1 and 10"), nil
	}
	if t.apiKey == "" {
		return ErrorResult("web search requires a Brave Search API key"), nil
	}
	params := url.Values{"q": {q}, "count": {strconv.Itoa(n)}, "safesearch": {"strict"}, "text_decorations": {"false"}, "result_filter": {"web"}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, braveWebEndpoint+"?"+params.Encode(), nil)
	if err != nil {
		return ErrorResult("could not create search request"), nil
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("X-Subscription-Token", t.apiKey)
	resp, err := t.client.Do(req)
	if err != nil {
		return ErrorResult("search request failed"), nil
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return ErrorResult("search returned HTTP %d", resp.StatusCode), nil
	}
	const limit = 1 << 20
	body, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil || len(body) > limit {
		return ErrorResult("could not read bounded search response"), nil
	}
	var payload struct {
		Web struct {
			Results []struct{ Title, URL, Description string } `json:"results"`
		} `json:"web"`
	}
	if err = json.Unmarshal(body, &payload); err != nil {
		return ErrorResult("invalid search response"), nil
	}
	var out strings.Builder
	shown := 0
	for _, r := range payload.Web.Results {
		u, err := url.Parse(r.URL)
		if err != nil || validateWebURL(u) != nil || len(r.URL) > 2048 {
			continue
		}
		shown++
		fmt.Fprintf(&out, "%d. %s\n%s\n%s\n\n", shown, webSearchLine(r.Title, 200), u.String(), webSearchLine(r.Description, 500))
		if shown >= n {
			break
		}
	}
	if shown == 0 {
		return TextResult("No web results found."), nil
	}
	return TextResult(strings.TrimSpace(out.String())), nil
}

func webSearchLine(s string, n int) string {
	r := []rune(strings.Join(strings.Fields(s), " "))
	if len(r) > n {
		return string(r[:n]) + "…"
	}
	return string(r)
}
