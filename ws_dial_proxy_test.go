package fishaudio

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"testing"
	"time"
)

// fakeProxy is a proxy on a local port. It records each CONNECT request and
// hands the connection to answer, which decides what the proxy does with it.
type fakeProxy struct {
	addr   string
	asked  chan *http.Request
	closed chan struct{} // one value per connection the client has closed
}

func startFakeProxy(t *testing.T, tlsConfig *tls.Config, answer func(net.Conn)) *fakeProxy {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	if tlsConfig != nil {
		ln = tls.NewListener(ln, tlsConfig)
	}
	t.Cleanup(func() { _ = ln.Close() })
	p := &fakeProxy{addr: ln.Addr().String(), asked: make(chan *http.Request, 10), closed: make(chan struct{}, 10)}
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer func() { _ = conn.Close() }()
				req, err := http.ReadRequest(bufio.NewReader(conn))
				if err != nil {
					return
				}
				p.asked <- req
				answer(conn)
				// Ends when the client closes its side.
				_, _ = io.Copy(io.Discard, conn)
				p.closed <- struct{}{}
			}()
		}
	}()
	return p
}

// request returns the next CONNECT request the proxy received.
func (p *fakeProxy) request(t *testing.T) *http.Request {
	t.Helper()
	select {
	case req := <-p.asked:
		return req
	case <-time.After(wsEndTimeout):
		t.Fatal("the proxy received no request")
		return nil
	}
}

// waitClosed fails the test if the client keeps its proxy connection open.
func (p *fakeProxy) waitClosed(t *testing.T) {
	t.Helper()
	select {
	case <-p.closed:
	case <-time.After(wsEndTimeout):
		t.Error("the connection to the proxy is still open")
	}
}

// replyWith answers CONNECT with raw bytes and leaves the connection open.
func replyWith(raw string) func(net.Conn) {
	return func(conn net.Conn) { _, _ = io.WriteString(conn, raw) }
}

// tunnelTo answers CONNECT with 200 and connects the client to target.
func tunnelTo(target string) func(net.Conn) {
	return func(conn net.Conn) {
		server, err := net.Dial("tcp", target)
		if err != nil {
			return
		}
		defer func() { _ = server.Close() }()
		_, _ = io.WriteString(conn, "HTTP/1.1 200 Connection established\r\n\r\n")
		go func() { _, _ = io.Copy(conn, server); _ = conn.Close() }()
		_, _ = io.Copy(server, conn)
	}
}

// useProxy sends the test's realtime streams through proxyURL.
func useProxy(t *testing.T, proxyURL string) {
	t.Helper()
	u, err := url.Parse(proxyURL)
	if err != nil {
		t.Fatal(err)
	}
	old := wsProxy
	wsProxy = http.ProxyURL(u)
	t.Cleanup(func() { wsProxy = old })
}

func shortHandshake(t *testing.T) {
	t.Helper()
	old := wsHandshakeTimeout
	wsHandshakeTimeout = 200 * time.Millisecond
	t.Cleanup(func() { wsHandshakeTimeout = old })
}

// proxiedClient has a host that does not resolve: only a proxy can reach it.
func proxiedClient(scheme string) *Client {
	return NewClient(WithAPIKey("test-key"), WithBaseURL(scheme+"://api.example.invalid"))
}

// unauthorizedServer answers every upgrade with 401, which shows as an
// AuthenticationError that the handshake reached the server.
func unauthorizedServer(t *testing.T) string {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	t.Cleanup(server.Close)
	return server.Listener.Addr().String()
}

func wantReachedServer(t *testing.T, err error) {
	t.Helper()
	var authErr *AuthenticationError
	if !errors.As(err, &authErr) {
		t.Errorf("StreamWebSocket() error = %v, want the server's 401 through the proxy", err)
	}
}

// Both streams read the proxy variables. net/http reads them once per
// process, so the dial runs in a child process.
func TestWebSocketDial_ProxyEnvironment(t *testing.T) {
	if name := os.Getenv("FISH_TEST_DIAL_STREAM"); name != "" {
		ctx, cancel := context.WithTimeout(context.Background(), wsEndTimeout)
		defer cancel()
		_ = dialStreams[name](ctx, proxiedClient("https"))
		return
	}
	for name := range dialStreams {
		for _, noProxy := range []string{"", "api.example.invalid"} {
			t.Run(name+"/NO_PROXY="+noProxy, func(t *testing.T) {
				proxy := startFakeProxy(t, nil, replyWith("HTTP/1.1 403 Forbidden\r\n\r\n"))
				cmd := exec.Command(os.Args[0], "-test.run=^TestWebSocketDial_ProxyEnvironment$")
				for _, kv := range os.Environ() {
					if key, _, _ := strings.Cut(kv, "="); !strings.HasSuffix(strings.ToLower(key), "_proxy") {
						cmd.Env = append(cmd.Env, kv)
					}
				}
				cmd.Env = append(cmd.Env, "FISH_TEST_DIAL_STREAM="+name, "HTTPS_PROXY=http://"+proxy.addr, "NO_PROXY="+noProxy)
				if out, err := cmd.CombinedOutput(); err != nil {
					t.Fatalf("child process: %v\n%s", err, out)
				}
				if noProxy != "" {
					if n := len(proxy.asked); n != 0 {
						t.Errorf("the proxy received %d requests for a host in NO_PROXY", n)
					}
					return
				}
				if req := proxy.request(t); req.Method != http.MethodConnect || req.Host != "api.example.invalid:443" {
					t.Errorf("the proxy received %s %s, want CONNECT api.example.invalid:443", req.Method, req.Host)
				}
			})
		}
	}
}

// A whole TTS stream runs through the tunnel, past the handshake timeout.
func TestWebSocketDial_StreamThroughProxy(t *testing.T) {
	shortHandshake(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := wsUpgrader.Upgrade(w, r, nil)
		if err != nil {
			t.Errorf("Upgrade error: %v", err)
			return
		}
		defer func() { _ = conn.Close() }()
		time.Sleep(2 * wsHandshakeTimeout)
		_ = wsSend(conn, wsResponse{Event: "audio", Audio: []byte("audio")})
		_ = wsSend(conn, wsResponse{Event: "finish", Reason: "stop"})
		_, _, _ = conn.ReadMessage()
	}))
	defer server.Close()
	proxy := startFakeProxy(t, nil, tunnelTo(server.Listener.Addr().String()))
	useProxy(t, "http://"+proxy.addr)

	stream, err := proxiedClient("http").TTS.StreamWebSocket(context.Background(), closedTextChan(), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = stream.Close() }()
	audio, err := stream.Collect()
	if err != nil || string(audio) != "audio" {
		t.Errorf("Collect() = %q, %v, want the audio", audio, err)
	}
}

// The proxy gets the credentials of its URL, percent-decoded, and the server
// never does.
func TestWebSocketDial_ProxyAuthorization(t *testing.T) {
	for name, open := range dialStreams {
		t.Run(name, func(t *testing.T) {
			proxy := startFakeProxy(t, nil, tunnelTo(unauthorizedServer(t)))
			useProxy(t, "http://us%20er:p%40ss@"+proxy.addr)
			wantReachedServer(t, dialWithin(t, context.Background(), open, proxiedClient("http")))
			got := proxy.request(t).Header.Get("Proxy-Authorization")
			if want := "Basic dXMgZXI6cEBzcw=="; got != want { // us er:p@ss
				t.Errorf("Proxy-Authorization = %q, want %q", got, want)
			}
		})
	}
}

// An https:// proxy is spoken to over TLS, with its certificate checked.
func TestWebSocketDial_HTTPSProxy(t *testing.T) {
	certs := httptest.NewTLSServer(nil)
	defer certs.Close()
	for name, open := range dialStreams {
		t.Run(name, func(t *testing.T) {
			proxy := startFakeProxy(t, &tls.Config{Certificates: certs.TLS.Certificates}, tunnelTo(unauthorizedServer(t)))
			useProxy(t, "https://"+proxy.addr)

			wsProxyRoots = x509.NewCertPool()
			defer func() { wsProxyRoots = nil }()
			var unknown x509.UnknownAuthorityError
			if err := dialWithin(t, context.Background(), open, proxiedClient("http")); !errors.As(err, &unknown) {
				t.Errorf("StreamWebSocket() error = %v, want an unknown authority", err)
			}

			wsProxyRoots.AddCert(certs.Certificate())
			wantReachedServer(t, dialWithin(t, context.Background(), open, proxiedClient("http")))
		})
	}
}

// A refused CONNECT is an error with the status, with or without a reason
// phrase, and leaves no connection behind. gorilla's own proxy code panics
// on the first and has an empty error for the second.
func TestWebSocketDial_ProxyRefuses(t *testing.T) {
	for _, reply := range []string{
		"HTTP/1.1 407\r\n\r\n",
		"HTTP/1.1 407 \r\n\r\n",
		"HTTP/1.1 407 Proxy Authentication Required\r\nContent-Length: 2\r\n\r\nno",
		// A proxy's 402 is not the API asking for credit.
		"HTTP/1.1 402 Payment Required\r\n\r\n",
	} {
		for name, open := range dialStreams {
			t.Run(name, func(t *testing.T) {
				proxy := startFakeProxy(t, nil, replyWith(reply))
				useProxy(t, "http://user:secret@"+proxy.addr)
				err := dialWithin(t, context.Background(), open, proxiedClient("https"))
				status := reply[len("HTTP/1.1 "):len("HTTP/1.1 407")]
				if err == nil || !strings.Contains(err.Error(), status) {
					t.Errorf("reply %q: StreamWebSocket() error = %v, want the status %s", reply, err, status)
				}
				if err != nil && strings.Contains(err.Error(), "secret") {
					t.Errorf("StreamWebSocket() error = %v, shows the proxy password", err)
				}
				// The proxy's refusal is not the API's.
				var apiErr *APIError
				var payment *PaymentRequiredError
				if errors.As(err, &apiErr) || errors.As(err, &payment) {
					t.Errorf("StreamWebSocket() error = %v, want no APIError", err)
				}
				proxy.waitClosed(t)
				stacks := make([]byte, 1<<20)
				stacks = stacks[:runtime.Stack(stacks, true)]
				if strings.Contains(string(stacks), "dialWebSocket") {
					t.Errorf("a goroutine of the dial is still running:\n%s", stacks)
				}
			})
		}
	}
}

// Whoever stays silent, the server or the proxy, the dial ends with a
// timeout when ctx has no deadline.
func TestWebSocketDial_HandshakeTimeout(t *testing.T) {
	if wsHandshakeTimeout != 45*time.Second {
		t.Errorf("wsHandshakeTimeout = %v, documented as 45s", wsHandshakeTimeout)
	}
	shortHandshake(t)
	wantTimeout := func(t *testing.T, err error) {
		t.Helper()
		var netErr net.Error
		if !errors.As(err, &netErr) || !netErr.Timeout() {
			t.Errorf("StreamWebSocket() error = %v, want a timeout", err)
		}
	}
	for name, open := range dialStreams {
		t.Run(name+"/server", func(t *testing.T) {
			wantTimeout(t, dialWithin(t, context.Background(), open, withholdingServer(t, 0)))
		})
		t.Run(name+"/proxy", func(t *testing.T) {
			proxy := startFakeProxy(t, nil, replyWith(""))
			useProxy(t, "http://"+proxy.addr)
			wantTimeout(t, dialWithin(t, context.Background(), open, proxiedClient("https")))
			proxy.waitClosed(t)
		})
	}
}

// ctx ends while the proxy holds the CONNECT: that is the error, well before
// the handshake timeout.
func TestWebSocketDial_ContextEndsDuringConnect(t *testing.T) {
	for name, open := range dialStreams {
		t.Run(name+"/canceled", func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			proxy := startFakeProxy(t, nil, func(net.Conn) { cancel() })
			useProxy(t, "http://"+proxy.addr)
			if err := dialWithin(t, ctx, open, proxiedClient("https")); !errors.Is(err, context.Canceled) {
				t.Errorf("StreamWebSocket() error = %v, want %v", err, context.Canceled)
			}
			proxy.waitClosed(t)
		})
		t.Run(name+"/deadline", func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
			defer cancel()
			proxy := startFakeProxy(t, nil, replyWith(""))
			useProxy(t, "http://"+proxy.addr)
			if err := dialWithin(t, ctx, open, proxiedClient("https")); !errors.Is(err, context.DeadlineExceeded) {
				t.Errorf("StreamWebSocket() error = %v, want %v", err, context.DeadlineExceeded)
			}
			proxy.waitClosed(t)
		})
	}
}

// A SOCKS proxy is left to gorilla, under both names Go's HTTP client knows.
func TestWebSocketDial_SOCKSProxy(t *testing.T) {
	for _, scheme := range []string{"socks5", "socks5h"} {
		for name, open := range dialStreams {
			t.Run(scheme+"/"+name, func(t *testing.T) {
				ln, err := net.Listen("tcp", "127.0.0.1:0")
				if err != nil {
					t.Fatal(err)
				}
				defer func() { _ = ln.Close() }()
				greeting := make(chan byte, 1)
				go func() {
					conn, err := ln.Accept()
					if err != nil {
						return
					}
					defer func() { _ = conn.Close() }()
					var first [1]byte
					_, _ = io.ReadFull(conn, first[:])
					greeting <- first[0]
				}()
				useProxy(t, scheme+"://"+ln.Addr().String())
				if err := dialWithin(t, context.Background(), open, proxiedClient("https")); err == nil {
					t.Error("StreamWebSocket() error = nil, want the closed proxy connection")
				}
				select {
				case version := <-greeting:
					if version != 5 {
						t.Errorf("the proxy received %#x first, want SOCKS version 5", version)
					}
				case <-time.After(wsEndTimeout):
					t.Error("the SOCKS proxy was not asked")
				}
			})
		}
	}
}

// A SOCKS proxy accepts the connection but never answers the greeting.
// gorilla returns the timeout as text, without a net.Error.
func TestWebSocketDial_SOCKSDeadlines(t *testing.T) {
	shortHandshake(t)
	shortSettle(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }() // accepts in its backlog
	useProxy(t, "socks5://"+ln.Addr().String())
	client := proxiedClient("https")
	for name, open := range dialStreams {
		t.Run(name+"/SDK", func(t *testing.T) {
			err := dialWithin(t, context.Background(), open, client)
			var ce *APIConnectionError
			if !errors.As(err, &ce) || !ce.Timeout() {
				t.Errorf("err = %v, want a connection timeout", err)
			}
		})
		t.Run(name+"/caller", func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
			defer cancel()
			err := dialWithin(t, lateContext{Context: ctx, open: context.Background()}, open, client)
			var ce *APIConnectionError
			if !errors.Is(err, context.DeadlineExceeded) || errors.As(err, &ce) {
				t.Errorf("err = %v, want the caller's deadline only", err)
			}
		})
	}
}

func TestProxyAddr(t *testing.T) {
	for in, want := range map[string]string{
		"http://proxy":          "proxy:80",
		"https://proxy":         "proxy:443",
		"socks5://proxy":        "proxy:1080",
		"socks5h://proxy":       "proxy:1080",
		"http://u:p@proxy:3128": "proxy:3128",
		"http://[::1]":          "[::1]:80",
		"http://[::1]:3128":     "[::1]:3128",
	} {
		u, err := url.Parse(in)
		if err != nil {
			t.Fatal(err)
		}
		if got := proxyAddr(u); got != want {
			t.Errorf("proxyAddr(%q) = %q, want %q", in, got, want)
		}
	}
}

// Through an https:// proxy a secure stream is TLS inside TLS: closing it at
// once waits for neither layer when the peer has stopped reading.
func TestCloseAtOnce_NestedTLS(t *testing.T) {
	certs := httptest.NewTLSServer(nil)
	defer certs.Close()
	client, server := net.Pipe()
	defer func() { _ = server.Close() }()
	for i := 0; i < 2; i++ {
		c := tls.Client(client, &tls.Config{InsecureSkipVerify: true, MaxVersion: tls.VersionTLS12})
		s := tls.Server(server, &tls.Config{Certificates: certs.TLS.Certificates})
		done := make(chan error, 1)
		go func() { done <- s.Handshake() }()
		if err := c.Handshake(); err != nil {
			t.Fatal(err)
		}
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		client, server = c, s
	}
	start := time.Now()
	closeAtOnce(client)
	if took := time.Since(start); took > wsEndTimeout {
		t.Errorf("closeAtOnce() took %v", took)
	}
}
