package perconn_test

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net"
	"net/url"
	"testing"
	"time"

	"github.com/wzshiming/anyproxy"
	_ "github.com/wzshiming/anyproxy/init"
	"github.com/wzshiming/anyproxy/internal/perconn"
	"github.com/wzshiming/shadowsocks"
	"golang.org/x/crypto/ssh"
)

type clientKey struct{}

// dialerFunc reports the client of the context of each dial, and fails it.
type dialerFunc func(ctx context.Context)

func (f dialerFunc) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	f(ctx)
	return nil, errors.New("dial blocked by test")
}

// TestConnContext checks that every protocol dials with the context ConnContext made for the connection.
func TestConnContext(t *testing.T) {
	const target = "192.0.2.1:80"
	write := func(data string) func(net.Conn) error {
		return func(conn net.Conn) error { _, err := io.WriteString(conn, data); return err }
	}
	for scheme, request := range map[string]func(conn net.Conn) error{
		"http":   write("CONNECT " + target + " HTTP/1.1\r\nHost: " + target + "\r\n\r\n"),
		"socks4": write("\x04\x01\x00\x50\xc0\x00\x02\x01\x00"),
		"socks5": func(conn net.Conn) error {
			if err := write("\x05\x01\x00")(conn); err != nil {
				return err
			}
			if _, err := io.ReadFull(conn, make([]byte, 2)); err != nil {
				return err
			}
			return write("\x05\x01\x00\x01\xc0\x00\x02\x01\x00\x50")(conn)
		},
		"ssh": func(conn net.Conn) error {
			c, chans, reqs, err := ssh.NewClientConn(conn, "", &ssh.ClientConfig{HostKeyCallback: ssh.InsecureIgnoreHostKey()})
			if err != nil {
				return err
			}
			go ssh.NewClient(c, chans, reqs).Dial("tcp", target)
			return nil
		},
		"ss": func(conn net.Conn) error {
			dialer, err := shadowsocks.NewDialer("ss://aes-256-gcm:secret@127.0.0.1:1")
			if err != nil {
				return err
			}
			dialer.ProxyDial = func(context.Context, string, string) (net.Conn, error) { return conn, nil }
			tunnel, err := dialer.DialContext(context.Background(), "tcp", target)
			if err != nil {
				return err
			}
			return write("hello")(tunnel)
		},
	} {
		t.Run(scheme, func(t *testing.T) {
			clients := make(chan any, 1)
			conf := &anyproxy.Config{
				Dialer: dialerFunc(func(ctx context.Context) { clients <- ctx.Value(clientKey{}) }),
				ConnContext: func(ctx context.Context, conn net.Conn) context.Context {
					return context.WithValue(ctx, clientKey{}, conn.RemoteAddr().String())
				},
			}
			if scheme == "ss" {
				conf.Users = []*url.Userinfo{url.UserPassword("aes-256-gcm", "secret")}
			}
			server, _, err := anyproxy.NewServeConn(t.Context(), scheme, "127.0.0.1:0", conf)
			if err != nil {
				t.Fatal(err)
			}
			address := serve(t, server)
			for range 2 {
				conn := dial(t, address)
				if err := request(conn); err != nil {
					t.Fatal(err)
				}
				select {
				case got := <-clients:
					if got != conn.LocalAddr().String() {
						t.Errorf("dialled for client %v, want %v", got, conn.LocalAddr())
					}
				case <-time.After(5 * time.Second):
					t.Fatal("nothing was dialled")
				}
			}
		})
	}
}

type listenPacketFunc func(ctx context.Context, network, address string) (net.PacketConn, error)

func (f listenPacketFunc) ListenPacket(ctx context.Context, network, address string) (net.PacketConn, error) {
	return f(ctx, network, address)
}

// closeRecorder tells when it is closed.
type closeRecorder struct {
	net.PacketConn
	closed chan struct{}
}

func (c closeRecorder) Close() error {
	err := c.PacketConn.Close()
	if err == nil {
		close(c.closed)
	}
	return err
}

// TestListenPacketConfig checks that a SOCKS5 UDP association reaches its targets from the socket ListenPacketConfig
// opened, which is closed with it, and that it is refused where that fails.
func TestListenPacketConfig(t *testing.T) {
	var refuse error
	opened := make(chan closeRecorder, 1)
	server, _, err := anyproxy.NewServeConn(t.Context(), "socks5", "127.0.0.1:0", &anyproxy.Config{
		ListenPacketConfig: listenPacketFunc(func(context.Context, string, string) (net.PacketConn, error) {
			if refuse != nil {
				return nil, refuse
			}
			conn, err := net.ListenPacket("udp", "127.0.0.1:0")
			if err != nil {
				return nil, err
			}
			recorder := closeRecorder{conn, make(chan struct{})}
			opened <- recorder
			return recorder, nil
		}),
	})
	if err != nil {
		t.Fatal(err)
	}
	address := serve(t, server)
	// associate returns the code of the reply and the port of the relay.
	associate := func() (net.Conn, byte, int) {
		conn := dial(t, address)
		if _, err := io.WriteString(conn, "\x05\x01\x00\x05\x03\x00\x01\x7f\x00\x00\x01\x00\x00"); err != nil {
			t.Fatal(err)
		}
		reply := make([]byte, 2+10)
		if _, err := io.ReadFull(bufio.NewReader(conn), reply); err != nil {
			t.Fatal(err)
		}
		return conn, reply[3], int(reply[10])<<8 | int(reply[11])
	}

	control, code, port := associate()
	if code != 0 {
		t.Fatalf("ASSOCIATE reply = %d, want 0", code)
	}
	outgoing := <-opened
	target, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer target.Close()
	client, err := net.Dial("udp", (&net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: port}).String())
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	to := target.LocalAddr().(*net.UDPAddr).Port
	if _, err := client.Write([]byte{0, 0, 0, 1, 127, 0, 0, 1, byte(to >> 8), byte(to), 'h', 'i'}); err != nil {
		t.Fatal(err)
	}
	target.SetDeadline(time.Now().Add(5 * time.Second))
	buf := make([]byte, 64)
	n, from, err := target.ReadFrom(buf)
	if err != nil {
		t.Fatal(err)
	}
	if string(buf[:n]) != "hi" || from.String() != outgoing.LocalAddr().String() {
		t.Errorf("target got %q from %v, want hi from %v", buf[:n], from, outgoing.LocalAddr())
	}
	control.Close()
	select {
	case <-outgoing.closed:
	case <-time.After(5 * time.Second):
		t.Fatal("the socket outlived its association")
	}

	refuse = errors.New("refused by test")
	if _, code, _ := associate(); code == 0 {
		t.Error("ASSOCIATE succeeded without a socket to the targets")
	}
}

func TestCloneCopiesExportedFieldsOnly(t *testing.T) {
	type template struct {
		Name  string
		state int
	}
	if got := *perconn.Clone(&template{"a", 1}); got != (template{Name: "a"}) {
		t.Errorf("Clone() = %+v, want the exported fields alone", got)
	}
}

func serve(t *testing.T, server anyproxy.ServeConn) (address string) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go server.ServeConn(conn)
		}
	}()
	return listener.Addr().String()
}

func dial(t *testing.T, address string) net.Conn {
	t.Helper()
	conn, err := net.Dial("tcp", address)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	conn.SetDeadline(time.Now().Add(5 * time.Second))
	return conn
}
