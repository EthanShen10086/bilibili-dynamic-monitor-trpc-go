package monitor

import (
	"context"
	"crypto/tls"
	"fmt"
	"net"
	"net/http"
	"time"

	utls "github.com/refraction-networking/utls"
)

func newBiliTLSTransport(baseTLS *tls.Config) *http.Transport {
	dialer := &net.Dialer{
		Timeout:   10 * time.Second,
		KeepAlive: 30 * time.Second,
	}
	return &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		DialContext:           dialer.DialContext,
		DialTLSContext:        dialChromeTLS(dialer, baseTLS),
		MaxIdleConns:          16,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
	}
}

func chromeHTTP11Spec() (utls.ClientHelloSpec, error) {
	spec, err := utls.UTLSIdToSpec(utls.HelloChrome_Auto)
	if err != nil {
		return utls.ClientHelloSpec{}, fmt.Errorf("chrome utls spec: %w", err)
	}
	for _, ext := range spec.Extensions {
		if alpn, ok := ext.(*utls.ALPNExtension); ok {
			alpn.AlpnProtocols = []string{"http/1.1"}
		}
	}
	return spec, nil
}

func dialChromeTLS(dialer *net.Dialer, baseTLS *tls.Config) func(ctx context.Context, network, addr string) (net.Conn, error) {
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, _, err := net.SplitHostPort(addr)
		if err != nil {
			host = addr
		}
		rawConn, err := dialer.DialContext(ctx, network, addr)
		if err != nil {
			return nil, err
		}
		cfg := &utls.Config{
			ServerName: host,
			MinVersion: tls.VersionTLS12,
		}
		if baseTLS != nil {
			cfg.RootCAs = baseTLS.RootCAs
			cfg.InsecureSkipVerify = baseTLS.InsecureSkipVerify
		}
		spec, err := chromeHTTP11Spec()
		if err != nil {
			closeBody(rawConn)
			return nil, err
		}
		uConn := utls.UClient(rawConn, cfg, utls.HelloCustom)
		if err := uConn.ApplyPreset(&spec); err != nil {
			closeBody(rawConn)
			return nil, err
		}
		if err := uConn.HandshakeContext(ctx); err != nil {
			closeBody(rawConn)
			return nil, err
		}
		return uConn, nil
	}
}
