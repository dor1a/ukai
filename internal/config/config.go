// Package config reads ukai's settings from UKAI_* environment variables.
package config

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Auth values accepted in UKAI_AUTH.
// DefaultListen is the address ukai serves on when UKAI_LISTEN is not set.
const DefaultListen = ":8868"

const (
	AuthNone = "none"
	AuthOIDC = "oidc"
)

// Config holds the settings ukai needs to start.
type Config struct {
	Auth        string
	Listen      string
	DataDir     string
	DownloadDir string
	Concurrency int
	JobHistory  int
	YtDlp       string
	// SubsInterval is how often every subscription is checked.
	SubsInterval time.Duration
	// OIDC is set when Auth is oidc.
	OIDC OIDC
	// APITokens turn the API on. Each script or bot has its own token.
	APITokens []APIToken
	// LinkPreview is what link previews show.
	LinkPreview LinkPreview
}

// LinkPreview holds what link previews show.
type LinkPreview struct {
	// PublicURL is where browsers reach ukai, without a trailing slash. The
	// preview's address and image need it.
	PublicURL string
	// Image replaces the built-in card.
	Image string
}

// APIToken is one caller of the API.
type APIToken struct {
	// Name says who called in the log, such as "kizuna".
	Name  string
	Token string
}

var tokenName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,31}$`)

// OIDC holds the sign-in settings.
type OIDC struct {
	// PublicURL is where browsers reach ukai, without a trailing slash.
	PublicURL    string
	Issuer       string
	ClientID     string
	ClientSecret string
	// Group is the group a user must be in to use ukai.
	Group       string
	GroupsClaim string
	Scopes      []string
	SessionKey  []byte
	// Gravatar shows the signed-in user's Gravatar in the top bar.
	Gravatar bool
}

// Load reads the settings through getenv, which is os.Getenv outside tests.
func Load(getenv func(string) string) (Config, error) {
	get := func(key, def string) string {
		if v := strings.TrimSpace(getenv(key)); v != "" {
			return v
		}
		return def
	}

	c := Config{
		Auth:   strings.ToLower(get("UKAI_AUTH", "")),
		Listen: get("UKAI_LISTEN", DefaultListen),
		YtDlp:  get("UKAI_YTDLP", "/usr/local/bin/yt-dlp"),
	}
	var err error
	if c.DataDir, err = filepath.Abs(get("UKAI_DATA_DIR", "/data")); err != nil {
		return Config{}, fmt.Errorf("UKAI_DATA_DIR: %w", err)
	}
	if c.DownloadDir, err = filepath.Abs(get("UKAI_DOWNLOAD_DIR", "/downloads")); err != nil {
		return Config{}, fmt.Errorf("UKAI_DOWNLOAD_DIR: %w", err)
	}

	switch c.Auth {
	case AuthNone:
	case AuthOIDC:
		if c.OIDC, err = loadOIDC(get); err != nil {
			return Config{}, err
		}
	case "":
		return Config{}, fmt.Errorf("UKAI_AUTH is required: set it to %q or %q", AuthOIDC, AuthNone)
	default:
		return Config{}, fmt.Errorf("UKAI_AUTH must be %q or %q, got %q", AuthOIDC, AuthNone, c.Auth)
	}

	if c.Concurrency, err = intIn(get("UKAI_CONCURRENCY", "2"), "UKAI_CONCURRENCY", 1, 16); err != nil {
		return Config{}, err
	}
	if c.JobHistory, err = intIn(get("UKAI_JOB_HISTORY", "200"), "UKAI_JOB_HISTORY", 1, 100000); err != nil {
		return Config{}, err
	}
	if c.APITokens, err = loadAPITokens(get); err != nil {
		return Config{}, err
	}
	if c.LinkPreview, err = loadLinkPreview(get); err != nil {
		return Config{}, err
	}
	if c.SubsInterval, err = durationIn(get("UKAI_SUBS_INTERVAL", "6h"), "UKAI_SUBS_INTERVAL", 10*time.Minute, 7*24*time.Hour); err != nil {
		return Config{}, err
	}
	// ukai deletes stale partial files under the data directory. If the two
	// directories overlapped, that clean-up could reach downloaded files.
	if Overlap(c.DataDir, c.DownloadDir) {
		return Config{}, fmt.Errorf("UKAI_DATA_DIR (%s) and UKAI_DOWNLOAD_DIR (%s) must not be the same directory or inside each other", c.DataDir, c.DownloadDir)
	}
	return c, nil
}

// loadAPITokens reads UKAI_API_TOKENS, a list of names, and each name's
// token from UKAI_API_TOKEN_<NAME>, with dashes as underscores.
func loadAPITokens(get func(key, def string) string) ([]APIToken, error) {
	var out []APIToken
	var errs []error
	seen := map[string]bool{}
	for _, name := range strings.FieldsFunc(get("UKAI_API_TOKENS", ""), func(r rune) bool { return r == ',' || r == ' ' }) {
		if !tokenName.MatchString(name) {
			errs = append(errs, fmt.Errorf("UKAI_API_TOKENS: %q is not a name of lower-case letters, digits and dashes", name))
			continue
		}
		if seen[name] {
			errs = append(errs, fmt.Errorf("UKAI_API_TOKENS names %q twice", name))
			continue
		}
		seen[name] = true
		key := "UKAI_API_TOKEN_" + strings.ToUpper(strings.ReplaceAll(name, "-", "_"))
		tok := get(key, "")
		switch {
		case tok == "":
			errs = append(errs, fmt.Errorf("%s is required: UKAI_API_TOKENS names %q", key, name))
		case len(tok) < 32:
			errs = append(errs, fmt.Errorf("%s must be at least 32 bytes, got %d", key, len(tok)))
		default:
			for _, t := range out {
				if t.Token == tok {
					errs = append(errs, fmt.Errorf("%s is the same token as %q; give each caller its own", key, t.Name))
				}
			}
			out = append(out, APIToken{Name: name, Token: tok})
		}
	}
	return out, errors.Join(errs...)
}

func loadOIDC(get func(key, def string) string) (OIDC, error) {
	o := OIDC{
		PublicURL:    strings.TrimRight(get("UKAI_PUBLIC_URL", ""), "/"),
		Issuer:       get("UKAI_OIDC_ISSUER", ""),
		ClientID:     get("UKAI_OIDC_CLIENT_ID", ""),
		ClientSecret: get("UKAI_OIDC_CLIENT_SECRET", ""),
		Group:        get("UKAI_OIDC_ALLOWED_GROUP", "ukai-users"),
		GroupsClaim:  get("UKAI_OIDC_GROUPS_CLAIM", "groups"),
		Scopes:       strings.Fields(get("UKAI_OIDC_SCOPES", "openid profile email")),
		SessionKey:   []byte(get("UKAI_SESSION_KEY", "")),
	}
	var errs []error
	for _, v := range []struct{ key, value string }{
		{"UKAI_PUBLIC_URL", o.PublicURL},
		{"UKAI_OIDC_ISSUER", o.Issuer},
		{"UKAI_OIDC_CLIENT_ID", o.ClientID},
		{"UKAI_OIDC_CLIENT_SECRET", o.ClientSecret},
		{"UKAI_SESSION_KEY", string(o.SessionKey)},
	} {
		if v.value == "" {
			errs = append(errs, fmt.Errorf("%s is required when UKAI_AUTH=%s", v.key, AuthOIDC))
		}
	}
	if n := len(o.SessionKey); n > 0 && n < 32 {
		errs = append(errs, fmt.Errorf("UKAI_SESSION_KEY must be at least 32 bytes, got %d", n))
	}
	if o.PublicURL != "" && !rootURL(o.PublicURL) {
		errs = append(errs, fmt.Errorf("UKAI_PUBLIC_URL must be an http or https address with no path, query or user name, such as https://ukai.example.com, got %q", redacted(o.PublicURL)))
	}
	if !slices.Contains(o.Scopes, "openid") {
		errs = append(errs, fmt.Errorf("UKAI_OIDC_SCOPES must include openid, got %q", strings.Join(o.Scopes, " ")))
	}
	g, err := strconv.ParseBool(get("UKAI_GRAVATAR", "false"))
	if err != nil {
		errs = append(errs, fmt.Errorf("UKAI_GRAVATAR must be true or false, got %q", get("UKAI_GRAVATAR", "")))
	}
	o.Gravatar = g
	return o, errors.Join(errs...)
}

// loadLinkPreview reads what link previews show. UKAI_PUBLIC_URL, which oidc
// needs anyway, makes the preview's address and image absolute; with none,
// previews have no address and no built-in card. UKAI_OG_IMAGE replaces the
// card, and shows without a public URL too.
func loadLinkPreview(get func(key, def string) string) (LinkPreview, error) {
	p := LinkPreview{
		PublicURL: strings.TrimRight(get("UKAI_PUBLIC_URL", ""), "/"),
		Image:     get("UKAI_OG_IMAGE", ""),
	}
	var errs []error
	if p.PublicURL != "" && !rootURL(p.PublicURL) {
		errs = append(errs, fmt.Errorf("UKAI_PUBLIC_URL must be an http or https address with no path, query or user name, such as https://ukai.example.com, got %q", redacted(p.PublicURL)))
	}
	if p.Image != "" && !imageURL(p.Image) {
		errs = append(errs, fmt.Errorf("UKAI_OG_IMAGE must be an http or https address with a host and no user name, such as https://cdn.example.com/ukai.png, got %q", redacted(p.Image)))
	}
	return p, errors.Join(errs...)
}

// rootURL tells whether s is an http or https address with no path, query
// or fragment: the server serves from the root, and the address goes into
// pages, so it must hold no user name or password either.
func rootURL(s string) bool {
	u, err := url.Parse(s)
	return err == nil && webURL(u) && u.Path == "" && !strings.ContainsAny(s, "?#")
}

// imageURL tells whether s is an address a link preview can fetch the
// picture from. It goes into pages too.
func imageURL(s string) bool {
	u, err := url.Parse(s)
	return err == nil && webURL(u)
}

// webURL tells whether u is http or https with a well-formed host name, a
// port in range if it has one, and no user name or password.
func webURL(u *url.URL) bool {
	if (u.Scheme != "https" && u.Scheme != "http") || !hostName(u.Hostname()) || u.User != nil {
		return false
	}
	if p := u.Port(); p != "" {
		n, err := strconv.Atoi(p)
		return err == nil && n >= 1 && n <= 65535
	}
	return true
}

// hostName tells whether h is an IP address or a host name with no empty
// label and, in ASCII, only letters, digits, hyphens and underscores. Other
// characters pass, for an internationalized name; the browser checks the rest.
func hostName(h string) bool {
	if net.ParseIP(h) != nil {
		return true
	}
	h = strings.TrimSuffix(h, ".")
	if h == "" {
		return false
	}
	for _, l := range strings.Split(h, ".") {
		if l == "" {
			return false
		}
		for _, c := range l {
			if c < 0x80 && !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_') {
				return false
			}
		}
	}
	return true
}

// redacted is s for an error message, with any password hidden.
func redacted(s string) string {
	if u, err := url.Parse(s); err == nil {
		return u.Redacted()
	}
	return "the address given"
}

// Overlap reports whether two clean absolute paths are the same directory or
// one lies inside the other. Symbolic links are not resolved.
func Overlap(a, b string) bool {
	return a == b || inside(a, b) || inside(b, a)
}

func inside(child, parent string) bool {
	rel, err := filepath.Rel(parent, child)
	if err != nil || filepath.IsAbs(rel) {
		return false
	}
	return rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func durationIn(s, key string, lo, hi time.Duration) (time.Duration, error) {
	d, err := time.ParseDuration(s)
	if err != nil || d < lo || d > hi {
		return 0, fmt.Errorf("%s must be a duration such as 6h, from %s to %s, got %q", key, lo, hi, s)
	}
	return d, nil
}

func intIn(s, key string, lo, hi int) (int, error) {
	n, err := strconv.Atoi(s)
	if err != nil || n < lo || n > hi {
		return 0, fmt.Errorf("%s must be a whole number from %d to %d, got %q", key, lo, hi, s)
	}
	return n, nil
}
