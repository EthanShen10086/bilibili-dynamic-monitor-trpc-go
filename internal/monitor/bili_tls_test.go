package monitor

import (
	"crypto/tls"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	utls "github.com/refraction-networking/utls"
)

func TestChromeHTTP11SpecNegotiatesHTTP11(t *testing.T) {
	spec, err := chromeHTTP11Spec()
	if err != nil {
		t.Fatalf("chromeHTTP11Spec: %v", err)
	}
	found := false
	for _, ext := range spec.Extensions {
		if alpn, ok := ext.(*utls.ALPNExtension); ok {
			found = true
			if len(alpn.AlpnProtocols) != 1 || alpn.AlpnProtocols[0] != "http/1.1" {
				t.Fatalf("ALPN protocols = %v, want [http/1.1]", alpn.AlpnProtocols)
			}
		}
	}
	if !found {
		t.Fatal("expected ALPN extension in Chrome uTLS spec")
	}
}

func TestBiliTLSTransportHTTPSHandshake(t *testing.T) {
	var negotiatedProto string
	var tlsVer uint16
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.TLS != nil {
			negotiatedProto = r.TLS.NegotiatedProtocol
			tlsVer = r.TLS.Version
		}
		_, _ = w.Write([]byte("ok-utls"))
	}))
	defer srv.Close()

	baseTr, ok := srv.Client().Transport.(*http.Transport)
	if !ok {
		t.Fatal("expected *http.Transport from httptest server")
	}
	client := &http.Client{
		Transport: newBiliTLSTransport(baseTr.TLSClientConfig),
	}
	resp, err := client.Get(srv.URL)
	if err != nil {
		t.Fatalf("uTLS GET failed: %v", err)
	}
	defer closeBody(resp.Body)
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	if resp.StatusCode != http.StatusOK || string(body) != "ok-utls" {
		t.Fatalf("unexpected response: status=%d body=%q", resp.StatusCode, string(body))
	}
	if negotiatedProto != "" && negotiatedProto != "http/1.1" {
		t.Fatalf("negotiated protocol = %q, want http/1.1", negotiatedProto)
	}
	if tlsVer < tls.VersionTLS12 {
		t.Fatalf("TLS version = %x, want >= TLS 1.2", tlsVer)
	}
}
