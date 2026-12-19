package server

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"net/http/httptest"
	"testing"
	"time"
)

func TestPP365PinnedTLSRetriesResetWithVerification(t *testing.T) {
	certSource := httptest.NewTLSServer(nil)
	defer certSource.Close()
	for _, reject := range []bool{false, true} {
		t.Run(map[bool]string{false: "valid", true: "invalid pin"}[reject], func(t *testing.T) {
			listener, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer listener.Close()
			serverResult := make(chan string, 1)
			go func() {
				first, err := listener.Accept()
				if err != nil {
					serverResult <- "accept failed"
					return
				}
				var b [1]byte
				_, _ = io.ReadFull(first, b[:])
				_ = first.(*net.TCPConn).SetLinger(0)
				_ = first.Close()
				second, err := listener.Accept()
				if err != nil {
					serverResult <- "accept failed"
					return
				}
				defer second.Close()
				server := tls.Server(second, &tls.Config{Certificates: certSource.TLS.Certificates})
				_ = server.Handshake()
				serverResult <- server.ConnectionState().ServerName
			}()
			pinError := errors.New("pin mismatch")
			cfg := &tls.Config{ServerName: "example.com", InsecureSkipVerify: true, VerifyConnection: func(state tls.ConnectionState) error {
				if reject || len(state.PeerCertificates) != 1 || !state.PeerCertificates[0].Equal(certSource.Certificate()) {
					return pinError
				}
				return state.PeerCertificates[0].VerifyHostname("example.com")
			}}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			dial := (&net.Dialer{}).DialContext
			conn, err := dialPP365PinnedTLS(ctx, "tcp", listener.Addr().String(), dial, cfg)
			if reject {
				if !errors.Is(err, pinError) {
					t.Fatalf("expected verification error, got %v", err)
				}
			} else if err != nil {
				t.Fatal(err)
			}
			if conn != nil {
				defer conn.Close()
			}
			select {
			case name := <-serverResult:
				if name != "" {
					t.Fatalf("unexpected SNI: %q", name)
				}
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
		})
	}
}
