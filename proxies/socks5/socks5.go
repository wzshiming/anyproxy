package socks5

import (
	"context"
	"net"

	"github.com/wzshiming/anyproxy"
	"github.com/wzshiming/anyproxy/internal/perconn"
	"github.com/wzshiming/cmux/pattern"
	"github.com/wzshiming/socks5"
)

var patterns = pattern.Pattern[pattern.SOCKS5]

func NewServeConn(ctx context.Context, scheme string, address string, conf *anyproxy.Config) (anyproxy.ServeConn, []string, error) {
	s, err := socks5.NewSimpleServer(scheme + "://" + address)
	if err != nil {
		return nil, nil, err
	}
	if conf.Users != nil {
		auth := map[string]string{}
		for _, user := range conf.Users {
			password, _ := user.Password()
			auth[user.Username()] = password
		}
		s.Authentication = socks5.AuthenticationFunc(func(cmd socks5.Command, username, password string) bool {
			expected, ok := auth[username]
			return ok && expected == password
		})
	}
	s.Context = ctx
	s.Logger = conf.Logger
	if conf.Dialer != nil {
		s.ProxyDial = conf.Dialer.DialContext
	}
	if conf.ListenConfig != nil {
		s.ProxyListen = conf.ListenConfig.Listen
	}
	s.BytesPool = conf.BytesPool
	if conf.ConnContext == nil && conf.ListenPacketConfig == nil {
		return s, patterns, nil
	}
	return perconn.New(s, func(conn net.Conn) {
		server := perconn.Clone(&s.Server)
		server.Context = perconn.Context(ctx, conn, conf)
		if conf.ListenPacketConfig != nil {
			defer listenPacketThrough(server, conf.ListenPacketConfig)()
		}
		server.ServeConn(conn)
	}), patterns, nil
}

// listenPacketThrough has server, which serves a single connection, open the socket to the targets of its UDP association
// with config. The returned function closes that socket.
func listenPacketThrough(server *socks5.Server, config anyproxy.ListenPacketConfig) (closeTarget func()) {
	var target net.PacketConn
	// The socket to the targets opens before the relay, as only until then a refusal is answered with a failure reply.
	server.ProxyListenPacket = func(ctx context.Context, network, address string) (net.PacketConn, error) {
		var err error
		target, err = config.ListenPacket(ctx, "udp", ":0")
		if err != nil {
			return nil, err
		}
		return (&net.ListenConfig{}).ListenPacket(ctx, network, address)
	}
	server.ProxyOutgoingListenPacket = func(context.Context, string, string) (net.PacketConn, error) {
		return target, nil
	}
	return func() {
		if target != nil {
			target.Close()
		}
	}
}
