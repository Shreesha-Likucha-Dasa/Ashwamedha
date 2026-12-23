package netutil

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"time"
)

// LocalDNSProxy is a loopback-only HTTP/HTTPS CONNECT tunnel powered by Go's pure-Go DNS resolver.
// It lets statically linked Rust/musl binaries (like Zerodha's official `kite` CLI) resolve hostnames
// on unrooted Android devices where /etc/resolv.conf does not exist — zero TLS interception.
type LocalDNSProxy struct {
	ln     net.Listener
	srv    *http.Server
	addr   string
	closed chan struct{}
}

func StartLocalDNSProxy() (*LocalDNSProxy, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("listen local dns proxy: %w", err)
	}
	p := &LocalDNSProxy{
		ln:     ln,
		addr:   "http://" + ln.Addr().String(),
		closed: make(chan struct{}),
	}
	p.srv = &http.Server{
		Handler:           http.HandlerFunc(p.serve),
		ReadHeaderTimeout: 10 * time.Second,
	}
	go func() {
		defer close(p.closed)
		_ = p.srv.Serve(ln)
	}()
	return p, nil
}

// URL returns the proxy URL (e.g. http://127.0.0.1:41234).
func (p *LocalDNSProxy) URL() string {
	if p == nil {
		return ""
	}
	return p.addr
}

func (p *LocalDNSProxy) Close() error {
	if p == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	err := p.srv.Shutdown(ctx)
	<-p.closed
	return err
}

func (p *LocalDNSProxy) serve(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodConnect {
		p.handleConnect(w, r)
		return
	}
	// Plain HTTP absolute-URI forward fallback.
	if !r.URL.IsAbs() {
		http.Error(w, "proxy requires CONNECT or absolute URL", http.StatusBadRequest)
		return
	}
	outReq := r.Clone(r.Context())
	outReq.RequestURI = ""
	outReq.Header.Del("Proxy-Connection")
	tr := &http.Transport{
		DialContext: (&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
	}
	resp, err := tr.RoundTrip(outReq)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()
	for k, vals := range resp.Header {
		for _, v := range vals {
			w.Header().Add(k, v)
		}
	}
	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, resp.Body)
}

func (p *LocalDNSProxy) handleConnect(w http.ResponseWriter, r *http.Request) {
	hostPort := strings.TrimSpace(r.Host)
	if hostPort == "" {
		hostPort = strings.TrimSpace(r.RequestURI)
	}
	if _, _, err := net.SplitHostPort(hostPort); err != nil {
		hostPort = net.JoinHostPort(hostPort, "443")
	}

	dialer := &net.Dialer{Timeout: 12 * time.Second, KeepAlive: 30 * time.Second}
	upstream, err := dialer.DialContext(r.Context(), "tcp", hostPort)
	if err != nil {
		http.Error(w, fmt.Sprintf("dial %s: %v", hostPort, err), http.StatusBadGateway)
		return
	}

	hj, ok := w.(http.Hijacker)
	if !ok {
		_ = upstream.Close()
		http.Error(w, "hijacking not supported", http.StatusInternalServerError)
		return
	}
	clientConn, clientBuf, err := hj.Hijack()
	if err != nil {
		_ = upstream.Close()
		return
	}

	if _, err := clientConn.Write([]byte("HTTP/1.1 200 Connection Established\r\n\r\n")); err != nil {
		_ = upstream.Close()
		_ = clientConn.Close()
		return
	}

	go pipeBidirectional(clientConn, clientBuf, upstream)
}

func pipeBidirectional(client net.Conn, clientBuf *bufio.ReadWriter, upstream net.Conn) {
	defer client.Close()
	defer upstream.Close()

	done := make(chan struct{}, 2)
	go func() {
		if clientBuf != nil && clientBuf.Reader.Buffered() > 0 {
			_, _ = io.CopyN(upstream, clientBuf, int64(clientBuf.Reader.Buffered()))
		}
		_, _ = io.Copy(upstream, client)
		if tc, ok := upstream.(*net.TCPConn); ok {
			_ = tc.CloseWrite()
		}
		done <- struct{}{}
	}()
	go func() {
		_, _ = io.Copy(client, upstream)
		if tc, ok := client.(*net.TCPConn); ok {
			_ = tc.CloseWrite()
		}
		done <- struct{}{}
	}()
	<-done
}

// NeedsLocalDNSProxy returns true when /etc/resolv.conf is absent (Android) so musl child binaries need tunneling.
func NeedsLocalDNSProxy() bool {
	_, err := osStatResolv()
	return err != nil
}
