package netutil

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"testing"
)

func TestLocalDNSProxyConnectTunnel(t *testing.T) {
	// Start a tiny local echo TCP server simulating an upstream endpoint.
	upLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer upLn.Close()
	go func() {
		conn, err := upLn.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		line, _ := bufio.NewReader(conn).ReadString('\n')
		_, _ = io.WriteString(conn, "ECHO:"+line)
	}()

	proxy, err := StartLocalDNSProxy()
	if err != nil {
		t.Fatal(err)
	}
	defer proxy.Close()

	pu, _ := url.Parse(proxy.URL())
	conn, err := net.Dial("tcp", pu.Host)
	if err != nil {
		t.Fatalf("dial proxy: %v", err)
	}
	defer conn.Close()

	req := fmt.Sprintf("CONNECT %s HTTP/1.1\r\nHost: %s\r\n\r\n", upLn.Addr().String(), upLn.Addr().String())
	if _, err := io.WriteString(conn, req); err != nil {
		t.Fatal(err)
	}
	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, nil)
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 Connection Established, got resp=%v err=%v", resp, err)
	}
	_, _ = io.WriteString(conn, "hello-kite\n")
	got, err := br.ReadString('\n')
	if err != nil || got != "ECHO:hello-kite\n" {
		t.Fatalf("expected ECHO:hello-kite\\n, got %q (err=%v)", got, err)
	}
}
