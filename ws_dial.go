package fishaudio

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"time"

	"github.com/gorilla/websocket"
)

// Settings of dialWebSocket; variables only so that tests can replace them.
var (
	// wsHandshakeTimeout limits the whole opening of a realtime stream: TCP,
	// proxy, TLS and the HTTP upgrade.
	wsHandshakeTimeout = 45 * time.Second
	// wsProxy chooses the proxy, as the default HTTP client does.
	wsProxy = http.ProxyFromEnvironment
	// wsProxyRoots verifies an https:// proxy; nil means the system's roots.
	wsProxyRoots *x509.CertPool
)

// dialWebSocket opens the connection of a realtime stream, through the proxy
// the environment names for wsURL, if any. It gives up after
// wsHandshakeTimeout, or when ctx ends if that is sooner.
func dialWebSocket(ctx context.Context, wsURL string, header http.Header, opts *WebSocketOptions) (*websocket.Conn, *http.Response, error) {
	// These are the headers gorilla v1.5.3 sets or reserves itself.
	for name := range header {
		switch name {
		case "Upgrade", "Connection", "Sec-Websocket-Key", "Sec-Websocket-Version", "Sec-Websocket-Extensions":
			return nil, nil, inputErrorf("websocket: duplicate header not allowed: %s", name)
		}
	}
	dialer := websocket.Dialer{
		HandshakeTimeout: wsHandshakeTimeout,
		ReadBufferSize:   opts.ReadBufferSize,
		WriteBufferSize:  opts.WriteBufferSize,
	}
	defer closeDialOnCancel(ctx, &dialer)()

	// gorilla v1.5.3 panics when an HTTP proxy refuses CONNECT without a
	// reason phrase, so it is never told about one: the SDK opens the tunnel
	// in the dial function, which gorilla calls after Proxy. SOCKS is left to
	// gorilla.
	var tunnel *url.URL
	dialer.Proxy = func(req *http.Request) (*url.URL, error) {
		proxy, err := wsProxy(req)
		if err != nil || proxy == nil {
			return nil, err
		}
		switch proxy.Scheme {
		case "http", "https":
			tunnel = proxy
			return nil, nil
		case "socks5", "socks5h":
			// gorilla knows only "socks5", for which it does what socks5h
			// asks (the proxy resolves the name), and needs a port.
			return &url.URL{Scheme: "socks5", User: proxy.User, Host: proxyAddr(proxy)}, nil
		}
		return proxy, nil
	}
	var deadline time.Time
	dial := dialer.NetDialContext
	dialer.NetDialContext = func(dialCtx context.Context, network, addr string) (net.Conn, error) {
		deadline, _ = dialCtx.Deadline()
		if tunnel == nil {
			return dial(dialCtx, network, addr)
		}
		conn, err := dial(dialCtx, network, proxyAddr(tunnel))
		if err != nil {
			return nil, fmt.Errorf("proxy %s: %w", tunnel.Host, err)
		}
		// gorilla puts the deadline on the connection only once it has it.
		if !deadline.IsZero() {
			_ = conn.SetDeadline(deadline)
		}
		if tunnel.Scheme == "https" {
			conn = tls.Client(conn, &tls.Config{ServerName: tunnel.Hostname(), RootCAs: wsProxyRoots})
		}
		if err := connectTunnel(conn, tunnel.User, addr); err != nil {
			closeAtOnce(conn)
			return nil, fmt.Errorf("proxy %s: %w", tunnel.Host, err)
		}
		return conn, nil
	}
	conn, resp, err := dialer.DialContext(ctx, wsURL, header)
	// gorilla turns a SOCKS greeting timeout into plain text. Use the
	// deadline it put on the socket when the error lost its Timeout method.
	if err != nil && resp == nil && !deadline.IsZero() && !time.Now().Before(deadline) && !hasTimeout(err) {
		err = &dialTimeout{err}
	}
	return conn, resp, err
}

type dialTimeout struct{ error }

func (e *dialTimeout) Timeout() bool { return true }
func (e *dialTimeout) Unwrap() error { return e.error }

// connectTunnel asks the HTTP proxy at the other end of conn for a tunnel to
// addr. Like net/http, it takes only a 200 as success.
func connectTunnel(conn net.Conn, user *url.Userinfo, addr string) error {
	req := &http.Request{
		Method: http.MethodConnect,
		URL:    &url.URL{Opaque: addr},
		Host:   addr,
		Header: make(http.Header),
	}
	if user != nil {
		password, _ := user.Password()
		basic := http.Request{Header: make(http.Header)}
		basic.SetBasicAuth(user.Username(), password)
		req.Header.Set("Proxy-Authorization", basic.Header.Get("Authorization"))
	}
	if err := req.Write(conn); err != nil {
		return fmt.Errorf("send CONNECT: %w", err)
	}
	// The reader can be dropped afterwards: the server says nothing before
	// the client does, so it holds no bytes of the tunnel.
	resp, err := http.ReadResponse(bufio.NewReader(conn), req)
	if err != nil {
		return fmt.Errorf("read CONNECT response: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("CONNECT %s refused: %d %s", addr, resp.StatusCode, http.StatusText(resp.StatusCode))
	}
	return nil
}

// proxyAddr is the host:port of a proxy, with net/http's default port for the
// scheme when the URL has none.
func proxyAddr(proxy *url.URL) string {
	port := proxy.Port()
	if port == "" {
		port = map[string]string{"http": "80", "https": "443", "socks5": "1080", "socks5h": "1080"}[proxy.Scheme]
	}
	return net.JoinHostPort(proxy.Hostname(), port)
}
