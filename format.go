package fishaudio

import (
	"fmt"
	"strconv"
)

// Format prints a Client with every verb as its base URL and timeout, never
// its API key: fmt would otherwise print the key in the unexported apiKey
// field for %v, %+v, %#v and %s.
func (c Client) Format(f fmt.State, _ rune) {
	_, _ = fmt.Fprint(f, c.describe())
}

func (c Client) describe() string {
	return "fishaudio.Client{baseURL: " + strconv.Quote(c.baseURL) + ", timeout: " + c.timeout.String() + ", apiKey: <hidden>}"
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
