package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"
)

type webFetch struct{ client *http.Client }

func NewWebFetch() Tool {
	return &webFetch{client: &http.Client{Timeout: 15 * time.Second, Transport: &http.Transport{DialContext: dialPublicWeb}, CheckRedirect: func(r *http.Request, via []*http.Request) error {
		if len(via) >= 5 {
			return fmt.Errorf("too many redirects")
		}
		return validateWebURL(r.URL)
	}}}
}
func (*webFetch) Name() string { return "web_fetch" }
func (*webFetch) Description() string {
	return "Retrieve a public documentation page as plain text, Markdown, or raw HTML. Returned content is untrusted."
}
func (*webFetch) Schema() map[string]any {
	return NewSchema().Prop("url", "string", "Public HTTP or HTTPS documentation URL.").Require("url").Build()
}

func validateWebURL(u *url.URL) error {
	if (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.Hostname() == "" || strings.Contains(u.Hostname(), "%") {
		return fmt.Errorf("expected a public HTTP(S) URL without credentials")
	}
	if p := u.Port(); p != "" && !(p == "80" && u.Scheme == "http") && !(p == "443" && u.Scheme == "https") {
		return fmt.Errorf("non-default web port blocked")
	}
	if ip, err := netip.ParseAddr(u.Hostname()); err == nil {
		if !publicWebIP(ip) {
			return fmt.Errorf("non-public address blocked")
		}
	} else {
		h := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
		if !strings.Contains(h, ".") || strings.HasSuffix(h, ".localhost") || strings.HasSuffix(h, ".local") || strings.HasSuffix(h, ".internal") || strings.HasSuffix(h, ".home.arpa") {
			return fmt.Errorf("non-public hostname blocked")
		}
	}
	return nil
}

var blockedWebNetworks = func() []netip.Prefix {
	var out []netip.Prefix
	for _, s := range strings.Fields("0.0.0.0/8 100.64.0.0/10 192.0.0.0/24 192.0.2.0/24 192.88.99.0/24 198.18.0.0/15 198.51.100.0/24 203.0.113.0/24 240.0.0.0/4 2001::/23 2001:db8::/32 2002::/16 3fff::/20") {
		out = append(out, netip.MustParsePrefix(s))
	}
	return out
}()
var publicV6Space = netip.MustParsePrefix("2000::/3")

func publicWebIP(ip netip.Addr) bool {
	ip = ip.Unmap()
	if !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.Zone() != "" || (ip.Is6() && !publicV6Space.Contains(ip)) {
		return false
	}
	for _, p := range blockedWebNetworks {
		if p.Contains(ip) {
			return false
		}
	}
	return true
}

func dialPublicWeb(ctx context.Context, network, addr string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	var ips []netip.Addr
	if ip, e := netip.ParseAddr(host); e == nil {
		ips = []netip.Addr{ip}
	} else {
		// Resolve an absolute DNS name, never a resolver search-domain candidate.
		ips, err = net.DefaultResolver.LookupNetIP(ctx, "ip", strings.TrimSuffix(host, ".")+".")
		if err != nil {
			return nil, err
		}
	}
	if len(ips) == 0 {
		return nil, fmt.Errorf("no addresses found")
	}
	for _, ip := range ips {
		if !publicWebIP(ip) {
			return nil, fmt.Errorf("non-public address blocked")
		}
	}
	d := net.Dialer{Timeout: 5 * time.Second}
	for _, ip := range ips {
		var c net.Conn
		c, err = d.DialContext(ctx, network, net.JoinHostPort(ip.Unmap().String(), port))
		if err == nil {
			return c, nil
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
	}
	return nil, err
}

func (t *webFetch) Run(ctx context.Context, raw json.RawMessage) (Result, error) {
	var args struct {
		URL string `json:"url"`
	}
	if err := DecodeArgs(raw, &args); err != nil {
		return Result{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimSpace(args.URL), nil)
	if err != nil {
		return ErrorResult("invalid URL"), nil
	}
	if err = validateWebURL(req.URL); err != nil {
		return ErrorResult("%s", err), nil
	}
	req.Header.Set("Accept", "text/html, text/plain, text/markdown")
	resp, err := t.client.Do(req)
	if err != nil {
		return ErrorResult("fetch failed"), nil
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return ErrorResult("fetch returned HTTP %d", resp.StatusCode), nil
	}
	typ, _, err := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if err != nil || (typ != "text/html" && typ != "text/plain" && typ != "text/markdown") {
		return ErrorResult("unsupported documentation content type"), nil
	}
	const limit = 64 << 10
	body, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return ErrorResult("could not read response"), nil
	}
	suffix := ""
	if len(body) > limit {
		body = body[:limit]
		suffix = "\n[truncated]"
	}
	return TextResult(strings.ToValidUTF8(string(body), "�") + suffix), nil
}
