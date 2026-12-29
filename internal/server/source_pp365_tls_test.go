package server

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"syscall"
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

type pp365HandshakeFailure struct {
	net.Conn
	err error
}

func (f pp365HandshakeFailure) Write([]byte) (int, error) { return 0, f.err }

func TestPP365PinnedHandshakeRecovery(t *testing.T) {
	server := httptest.NewTLSServer(nil)
	defer server.Close()
	for _, tc := range []struct {
		name    string
		failure error
		cancel  bool
		want    int
	}{
		{"handshake timeout", context.DeadlineExceeded, false, 2},
		{"broken pipe", syscall.EPIPE, false, 2},
		{"canceled", syscall.ECONNRESET, true, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			calls := 0
			dial := func(ctx context.Context, network, addr string) (net.Conn, error) {
				calls++
				if calls > 1 {
					return (&net.Dialer{}).DialContext(ctx, network, addr)
				}
				a, b := net.Pipe()
				t.Cleanup(func() { b.Close() })
				if tc.cancel {
					cancel()
				}
				return pp365HandshakeFailure{a, tc.failure}, nil
			}
			verified := false
			cfg := &tls.Config{ServerName: "example.com", InsecureSkipVerify: true, VerifyConnection: func(cs tls.ConnectionState) error {
				verified = cs.PeerCertificates[0].Equal(server.Certificate())
				if !verified {
					return errors.New("certificate changed")
				}
				return cs.PeerCertificates[0].VerifyHostname("example.com")
			}}
			conn, err := dialPP365PinnedTLS(ctx, "tcp", server.Listener.Addr().String(), dial, cfg)
			if conn != nil {
				conn.Close()
			}
			if calls != tc.want || cfg.ServerName != "example.com" || (tc.cancel && err == nil) || (!tc.cancel && (err != nil || !verified)) {
				t.Fatalf("calls=%d verified=%v err=%v", calls, verified, err)
			}
		})
	}
}

func TestPP365ReadRecoveryBeforeHeaders(t *testing.T) {
	for _, tc := range []struct {
		name, method           string
		failures, status, want int
	}{
		{"version", "HEAD", 1, 200, 2},
		{"download", "GET", 1, 200, 2},
		{"bounded", "HEAD", 4, 200, 2},
		{"auth", "GET", 0, 401, 1},
		{"conflict", "HEAD", 0, 409, 1},
		{"exchange", "POST", 1, 200, 1},
		{"write", "PATCH", 1, 200, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != tc.method || r.Header.Get("Authorization") != "Bearer fake" {
					t.Error("request changed")
				}
				if int(calls.Add(1)) <= tc.failures {
					conn, _, err := w.(http.Hijacker).Hijack()
					if err != nil {
						t.Error(err)
						return
					}
					conn.Close()
					return
				}
				w.WriteHeader(tc.status)
			}))
			defer srv.Close()
			c := &pp365Client{http: srv.Client(), origin: srv.URL, doc: "test"}
			var body []byte
			if tc.method == "POST" || tc.method == "PATCH" {
				body = []byte("{}")
			}
			res, err := c.do(t.Context(), tc.method, "/v1/documents/test/download", "fake", body, "")
			if res != nil {
				res.Body.Close()
			}
			wantOK := tc.status == 200 && tc.failures < tc.want
			if int(calls.Load()) != tc.want || (err == nil) != wantOK {
				t.Fatalf("calls=%d err=%v", calls.Load(), err)
			}
		})
	}
}

func TestPP365NoReplayAfterDownloadStarted(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Length", "200")
		_, _ = w.Write([]byte("incomplete"))
	}))
	defer srv.Close()
	c := &pp365Client{http: srv.Client(), origin: srv.URL, doc: "test"}
	res, err := c.do(t.Context(), http.MethodGet, "/v1/documents/test/download", "fake", nil, "")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	_, err = io.ReadAll(res.Body)
	if !errors.Is(err, io.ErrUnexpectedEOF) || calls.Load() != 1 {
		t.Fatalf("calls=%d err=%v", calls.Load(), err)
	}
}
