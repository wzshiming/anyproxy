// Package perconn serves each connection with a server of its own, made of a template.
package perconn

import (
	"context"
	"net"
	"reflect"

	"github.com/wzshiming/anyproxy"
)

// Context is the context to serve conn with: that of conf.ConnContext, or ctx without one.
func Context(ctx context.Context, conn net.Conn, conf *anyproxy.Config) context.Context {
	if conf.ConnContext == nil {
		return ctx
	}
	return conf.ConnContext(ctx, conn)
}

// Clone is a new T with the exported fields of template. The unexported ones, which hold the state of a server such as
// its lock and its connections, are left zero.
func Clone[T any](template *T) *T {
	clone := new(T)
	from, to := reflect.ValueOf(template).Elem(), reflect.ValueOf(clone).Elem()
	for i := range from.NumField() {
		if from.Type().Field(i).IsExported() {
			to.Field(i).Set(from.Field(i))
		}
	}
	return clone
}

// proxyServer is a server of the proxy packages.
type proxyServer interface {
	ServeConn(conn net.Conn)
	ProxyURL() string
}

type server struct {
	proxyServer
	serve func(conn net.Conn)
}

func (s server) ServeConn(conn net.Conn) {
	s.serve(conn)
}

// New is template with serve in place of its ServeConn.
func New(template proxyServer, serve func(conn net.Conn)) anyproxy.ServeConn {
	return server{proxyServer: template, serve: serve}
}
