package httpproxy

import (
	"context"
	"net"

	"github.com/wzshiming/anyproxy"
	"github.com/wzshiming/anyproxy/internal/perconn"
	"github.com/wzshiming/cmux"
	"github.com/wzshiming/cmux/pattern"
	"github.com/wzshiming/httpproxy"
)

// patterns matches the requests of HTTP/1.x proxy only, which is CONNECT
// and the request with an absolute URL of http.
var patterns = pattern.Pattern[pattern.HTTP_PROXY]

func NewServeConn(ctx context.Context, scheme string, address string, conf *anyproxy.Config) (anyproxy.ServeConn, []string, error) {
	s, err := httpproxy.NewSimpleServer(scheme + "://" + address)
	if err != nil {
		return nil, nil, err
	}
	s.Context = ctx
	if conf.Users != nil {
		auth := map[string]string{}
		for _, user := range conf.Users {
			password, _ := user.Password()
			auth[user.Username()] = password
		}
		s.Authentication = httpproxy.BasicAuthFunc(func(username, password string) bool {
			expected, ok := auth[username]
			return ok && expected == password
		})
	}
	s.Logger = conf.Logger
	if conf.Dialer != nil {
		s.ProxyDial = conf.Dialer.DialContext
	}
	s.BytesPool = conf.BytesPool
	if conf.ConnContext == nil {
		return &s.Server, patterns, nil
	}
	return cmux.HandlerFunc(func(conn net.Conn) {
		server := perconn.Clone(&s.Server)
		server.Context = perconn.Context(ctx, conn, conf)
		server.ServeConn(conn)
	}), patterns, nil
}
