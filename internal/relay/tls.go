package relay

import (
	"crypto/tls"
	"net"
	"time"
)

var dialTimeout = 15 * time.Second

func tlsDial(addr, serverName string) (net.Conn, error) {
	d := &net.Dialer{Timeout: dialTimeout}
	return tls.DialWithDialer(d, "tcp", addr, &tls.Config{ServerName: serverName, MinVersion: tls.VersionTLS12})
}
