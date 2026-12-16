package fishaudio

import (
	"fmt"
	"net/url"
	"strconv"
	"strings"
)

// Format prints a Client with every verb as its base URL (scheme, host and
// path: a query or user info could hold a key) and timeout, never its API key:
// fmt would otherwise print the key in the unexported apiKey field for %v,
// %+v, %#v and %s.
func (c Client) Format(f fmt.State, _ rune) {
	_, _ = fmt.Fprint(f, c.describe())
}

func (c Client) describe() string {
	base := ""
	if u, err := url.Parse(c.baseURL); err == nil {
		u.User, u.RawQuery, u.ForceQuery, u.Fragment, u.Opaque = nil, "", false, "", ""
		base = maskURL(u, c.apiKey)
	}
	return "fishaudio.Client{baseURL: " + strconv.Quote(base) + ", timeout: " + c.timeout.String() + ", apiKey: <hidden>}"
}

// formatService prints a service as its type and its client, described as
// Client.Format does. fmt does not call Client.Format for the unexported
// client field of a service, so each service has a Format method too.
func formatService(f fmt.State, name string, c *Client) {
	client := "<nil>"
	if c != nil {
		client = c.describe()
	}
	_, _ = fmt.Fprint(f, "fishaudio."+name+"{client: "+client+"}")
}

// Format prints the service without the client's API key.
func (s TTSService) Format(f fmt.State, _ rune) { formatService(f, "TTSService", s.client) }

// Format prints the service without the client's API key.
func (s ASRService) Format(f fmt.State, _ rune) { formatService(f, "ASRService", s.client) }

// Format prints the service without the client's API key.
func (s VoicesService) Format(f fmt.State, _ rune) { formatService(f, "VoicesService", s.client) }

// Format prints the service without the client's API key.
func (s AccountService) Format(f fmt.State, _ rune) { formatService(f, "AccountService", s.client) }

// Format prints the service without the client's API key.
func (s DuplexService) Format(f fmt.State, _ rune) { formatService(f, "DuplexService", s.client) }

// maskURL masks key in u, also where its path holds the key in any escaped
// form: the path is then printed from its masked decoded form.
func maskURL(u *url.URL, key string) string {
	if !maskPath(u, key) {
		return maskKey(u.String(), key)
	}
	return maskKey(strings.ReplaceAll(u.String(), escapedRedacted, redacted), key)
}

// maskPath masks key in u's path, in any escaped form, and reports whether
// it did; the path then prints from its masked decoded form.
func maskPath(u *url.URL, key string) bool {
	masked := maskKey(u.Path, key)
	if masked == u.Path {
		return false
	}
	u.Path, u.RawPath = masked, ""
	return true
}

// escapedRedacted is [redacted] as a URL path prints it.
var escapedRedacted = url.PathEscape(redacted)
