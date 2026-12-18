package web

import (
	"net/http"
	"strings"
	"testing"
)

const telegram = "TelegramBot (like TwitterBot)"

func asAgent(ua string, more map[string]string) map[string]string {
	h := map[string]string{"User-Agent": ua}
	for k, v := range more {
		h[k] = v
	}
	return h
}

// With sign-in on, a link-preview fetcher gets the link-preview page on any
// page, and people are still sent to sign in.
func TestLinkPreviewWithSignIn(t *testing.T) {
	_, s := authSite(t, false)
	s.UseLinkPreview(LinkPreview{PublicURL: publicURL})
	h := s.Handler()
	for _, path := range []string{"/", "/subs", "/jobs"} {
		rec := do(h, "GET", path, nil, asAgent(telegram, nil))
		body := rec.Body.String()
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: %d", path, rec.Code)
		}
		for _, want := range []string{
			`<meta property="og:title" content="ukai">`,
			`<meta property="og:description" content="` + description + `">`,
			`<meta property="og:url" content="https://ukai.example.com/">`,
			`<meta property="og:image" content="https://ukai.example.com/static/og.png?v=test">`,
			`<meta property="og:image:width" content="1200">`,
			`<meta name="twitter:card" content="summary_large_image">`,
			`href="/login">Sign in</a>`,
		} {
			if !strings.Contains(body, want) {
				t.Errorf("%s: no %s in\n%s", path, want, body)
			}
		}
		if !strings.Contains(rec.Header().Get("Vary"), "User-Agent") {
			t.Errorf("%s: Vary %q", path, rec.Header().Get("Vary"))
		}
	}
	for _, ua := range []string{"Mozilla/5.0 (Macintosh) Safari/605.1.15", ""} {
		if rec := do(h, "GET", "/", nil, asAgent(ua, nil)); rec.Code != http.StatusSeeOther || !strings.HasPrefix(rec.Header().Get("Location"), "/login") {
			t.Errorf("%q: %d %s", ua, rec.Code, rec.Header().Get("Location"))
		}
	}
	if rec := do(h, "GET", "/jobs", nil, asAgent(telegram, htmx)); rec.Code != http.StatusUnauthorized {
		t.Errorf("HTMX: %d", rec.Code)
	}
	if rec := do(h, "POST", "/jobs", nil, asAgent(telegram, nil)); rec.Code == http.StatusOK {
		t.Errorf("POST: %d", rec.Code)
	}
	if rec := do(h, "HEAD", "/", nil, asAgent("Discordbot/2.0", nil)); rec.Code != http.StatusOK {
		t.Errorf("HEAD: %d", rec.Code)
	}
	if rec := do(h, "GET", "/static/og.png", nil, asAgent(telegram, nil)); rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "image/png" {
		t.Errorf("card: %d %s", rec.Code, rec.Header().Get("Content-Type"))
	}
}

// UKAI_OG_IMAGE replaces the card, and with no public URL the preview has no
// address and no image. Without sign-in, every page carries the preview.
func TestLinkPreviewSettings(t *testing.T) {
	_, s := authSite(t, false)
	s.UseLinkPreview(LinkPreview{PublicURL: publicURL, Image: "https://cdn.example.com/card.png"})
	body := do(s.Handler(), "GET", "/", nil, asAgent(telegram, nil)).Body.String()
	if !strings.Contains(body, `<meta property="og:image" content="https://cdn.example.com/card.png">`) || strings.Contains(body, "og:image:width") {
		t.Errorf("own image:\n%s", body)
	}
	body = do(server(t, &stubJobs{}), "GET", "/", nil, nil).Body.String()
	if strings.Contains(body, "og:image") || strings.Contains(body, "og:url") || !strings.Contains(body, `<meta name="twitter:card" content="summary">`) {
		t.Errorf("no public URL:\n%s", body)
	}
	s2, err := New(&stubJobs{}, nil, "", nil, "test")
	if err != nil {
		t.Fatal(err)
	}
	s2.UseLinkPreview(LinkPreview{PublicURL: publicURL})
	if body := do(s2.Handler(), "GET", "/", nil, nil).Body.String(); !strings.Contains(body, `<meta property="og:image" content="https://ukai.example.com/static/og.png?v=test">`) {
		t.Errorf("without sign-in:\n%s", body)
	}
}

func TestPreviewAgent(t *testing.T) {
	for ua, want := range map[string]bool{
		"TelegramBot (like TwitterBot)":                                     true,
		"Mozilla/5.0 (compatible; Discordbot/2.0; +https://discordapp.com)": true,
		"facebookexternalhit/1.1;kakaotalk-scrap/1.0;":                      true,
		"Mozilla/5.0 (compatible; line-poker/1.0)":                          true,
		"Slackbot-LinkExpanding 1.0 (+https://api.slack.com/robots)":        true,
		"Mozilla/5.0 (iPhone) KAKAOTALK 10.4.5":                             false,
		"Mozilla/5.0 (Linux; Android 14) Line/14.1.0":                       false,
		"Mozilla/5.0 (Macintosh) Safari/605.1.15":                           false,
	} {
		if previewAgent(ua) != want {
			t.Errorf("%q: want %v", ua, want)
		}
	}
}
