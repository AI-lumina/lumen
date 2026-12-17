package update

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
)

func TestCheckMirrorAndMirrored(t *testing.T) {
	if err := CheckMirror("https://ghfast.top/"); err != nil {
		t.Fatalf("CheckMirror valid https: %v", err)
	}
	if err := CheckMirror("  https://ghfast.top/  "); err != nil {
		t.Fatalf("CheckMirror trimmed https: %v", err)
	}
	if err := CheckMirror("http://127.0.0.1:8080"); err != nil {
		t.Fatalf("CheckMirror valid http: %v", err)
	}
	if err := CheckMirror("http://:8080"); err == nil {
		t.Fatal("expected empty hostname mirror rejected")
	}
	if err := CheckMirror("ftp://bad.example"); err == nil {
		t.Fatal("expected ftp mirror rejected")
	}
	if err := CheckMirror("https://ghfast.top/with space"); err == nil {
		t.Fatal("expected mirror with whitespace rejected")
	}
	if err := CheckMirrorURL("http://insecure.example"); err == nil {
		t.Fatal("expected http mirror rejected by CheckMirrorURL")
	}
	if err := CheckMirrorURL("https://:443"); err == nil {
		t.Fatal("expected empty hostname mirror rejected by CheckMirrorURL")
	}
	if err := CheckMirrorURL("https://ghfast.top"); err != nil {
		t.Fatalf("CheckMirrorURL valid https: %v", err)
	}
	if err := CheckMirrorURL("https://ghfast.top/bad path"); err == nil {
		t.Fatal("expected mirror with whitespace rejected by CheckMirrorURL")
	}

	raw := "https://github.com/AI-lumina/lumen/releases/download/v0.3.0/lumen-v0.3.0-win64.zip"
	if got := mirrored("https://ghfast.top", raw); got != "https://ghfast.top/"+raw {
		t.Fatalf("mirrored = %q", got)
	}
	if got := mirrored("https://ghfast.top/", raw); got != "https://ghfast.top/"+raw {
		t.Fatalf("mirrored trailing slash = %q", got)
	}
	apiURL := "https://api.github.com/repos/AI-lumina/lumen/releases/latest"
	if got := mirrored("https://ghfast.top", apiURL); got != "https://ghfast.top/"+apiURL {
		t.Fatalf("mirrored subdomain = %q", got)
	}
	cdnURL := "https://objects.githubusercontent.com/abc"
	if got := mirrored("https://ghfast.top", cdnURL); got != "https://ghfast.top/"+cdnURL {
		t.Fatalf("mirrored githubusercontent = %q", got)
	}
	for _, off := range []string{"", "off", "direct"} {
		if got := mirrored(off, raw); got != raw {
			t.Fatalf("mirrored(%q) = %q, want raw", off, got)
		}
	}
	local := "http://127.0.0.1:8080/file.zip"
	if got := mirrored("https://ghfast.top", local); got != local {
		t.Fatalf("non-github url should not be mirrored, got %q", got)
	}
}

func TestCheckProxyAndRedact(t *testing.T) {
	for _, ok := range []string{
		"direct",
		"DIRECT",
		"Direct",
		"http://127.0.0.1:7890",
		"https://proxy.example:8443",
		"socks5://127.0.0.1:1080",
		"socks5h://user:pass@127.0.0.1:1080",
	} {
		if err := CheckProxy(ok); err != nil {
			t.Errorf("CheckProxy(%q) unexpected err: %v", ok, err)
		}
	}
	for _, bad := range []string{
		"http://:8080",
		"http://127.0.0.1:7890/bad path",
		"http://alice:sec%ret@127.0.0.1:7890",
		"alice:secret123@127.0.0.1:7890",
		"ftp://alice:secret123@proxy.example:21",
	} {
		err := CheckProxy(bad)
		if err == nil {
			t.Fatalf("CheckProxy(%q) expected error", bad)
		}
		if strings.Contains(err.Error(), "secret123") || strings.Contains(err.Error(), "sec%ret") {
			t.Fatalf("CheckProxy(%q) leaked password: %v", bad, err)
		}
	}
	if got := RedactProxy("http://alice:secret123@127.0.0.1:7890"); got != "http://***@127.0.0.1:7890" {
		t.Fatalf("RedactProxy = %q", got)
	}
	if got := RedactProxy("http://alice:sec%ret@127.0.0.1:7890"); got != "http://***@127.0.0.1:7890" {
		t.Fatalf("RedactProxy invalid percent = %q", got)
	}
	if got := RedactProxy("alice:secret123@127.0.0.1:7890"); got != "***@127.0.0.1:7890" {
		t.Fatalf("RedactProxy no scheme = %q", got)
	}
	if got := RedactProxy("  http://127.0.0.1:7890  "); got != "http://127.0.0.1:7890" {
		t.Fatalf("RedactProxy no userinfo = %q", got)
	}
}

func TestNetworkContextAndErrors(t *testing.T) {
	ctx := WithMirror(WithProxy(context.Background(), "http://127.0.0.1:7890"), "https://ghfast.top/")
	if MirrorOfContext(ctx) != "https://ghfast.top/" {
		t.Fatalf("MirrorOfContext = %q", MirrorOfContext(ctx))
	}
	if MirrorExplicitOff(ctx) {
		t.Fatal("MirrorExplicitOff should be false")
	}
	if ProxyOfContext(ctx) != "http://127.0.0.1:7890" {
		t.Fatalf("ProxyOfContext = %q", ProxyOfContext(ctx))
	}

	for _, off := range []string{"off", "direct"} {
		offCtx := WithMirror(context.Background(), off)
		if got := MirrorOfContext(offCtx); got != "" {
			t.Fatalf("MirrorOfContext(%q) = %q, want empty", off, got)
		}
		if !MirrorExplicitOff(offCtx) {
			t.Fatalf("MirrorExplicitOff(%q) = false, want true", off)
		}
	}

	if useHTTP1(ctx) || onAPIRoute(ctx) {
		t.Fatal("default http1/apiRoute should be false")
	}
	if !useHTTP1(withHTTP1(ctx)) {
		t.Fatal("withHTTP1 did not set flag")
	}
	if !onAPIRoute(withAPIRoute(ctx)) {
		t.Fatal("withAPIRoute did not set flag")
	}

	baseErr := errors.New("checksum mismatch")
	me := &MirrorError{Mirror: "https://ghfast.top", Err: baseErr}
	if !errors.Is(me, baseErr) {
		t.Fatal("MirrorError should unwrap to baseErr")
	}
	if got := MirrorOf(me); got != "https://ghfast.top" {
		t.Fatalf("MirrorOf = %q", got)
	}
	if got := MirrorOf(baseErr); got != "" {
		t.Fatalf("MirrorOf(non-mirror) = %q", got)
	}
	if !strings.Contains(me.Error(), "https://ghfast.top") {
		t.Fatalf("MirrorError.Error() = %q", me.Error())
	}

	var nilMirrorErr *MirrorError
	if nilMirrorErr.Error() != "" || nilMirrorErr.Unwrap() != nil {
		t.Fatalf("nil MirrorError should be safe: err=%q unwrap=%v", nilMirrorErr.Error(), nilMirrorErr.Unwrap())
	}
	if got := MirrorOf(nilMirrorErr); got != "" {
		t.Fatalf("MirrorOf(typed nil) = %q, want empty", got)
	}
	emptyErrMirror := &MirrorError{Mirror: "https://ghfast.top"}
	if emptyErrMirror.Unwrap() != nil || !strings.Contains(emptyErrMirror.Error(), "https://ghfast.top") {
		t.Fatalf("MirrorError with nil Err = %q", emptyErrMirror.Error())
	}
}

func TestDispatchTransportProxyAndClients(t *testing.T) {
	if sharedTransport.h1.ForceAttemptHTTP2 {
		t.Fatal("h1 transport should disable HTTP/2")
	}
	if sharedTransport.h1.TLSNextProto == nil || len(sharedTransport.h1.TLSNextProto) != 0 {
		t.Fatalf("h1 TLSNextProto should be non-nil empty map, got %v", sharedTransport.h1.TLSNextProto)
	}
	if !sharedTransport.h2.ForceAttemptHTTP2 {
		t.Fatal("h2 transport should attempt HTTP/2")
	}

	req, err := http.NewRequestWithContext(WithProxy(context.Background(), "http://127.0.0.1:7890"), http.MethodGet, "https://github.com", nil)
	if err != nil {
		t.Fatal(err)
	}
	proxyURL, err := sharedTransport.h2.Proxy(req)
	if err != nil || proxyURL == nil || proxyURL.String() != "http://127.0.0.1:7890" {
		t.Fatalf("proxy from context = (%v, %v)", proxyURL, err)
	}

	for _, directVal := range []string{"direct", "DIRECT", "Direct"} {
		directReq, err := http.NewRequestWithContext(WithProxy(context.Background(), directVal), http.MethodGet, "https://github.com", nil)
		if err != nil {
			t.Fatal(err)
		}
		proxyURL, err = sharedTransport.h2.Proxy(directReq)
		if err != nil || proxyURL != nil {
			t.Fatalf("direct proxy %q should return (nil, nil), got (%v, %v)", directVal, proxyURL, err)
		}
	}

	if metaClient.Timeout == 0 || metaClient.Transport != sharedTransport {
		t.Fatalf("unexpected metaClient: timeout=%v transport=%v", metaClient.Timeout, metaClient.Transport)
	}
	fc := fileClient()
	if fc.Timeout != 0 || fc.Transport != sharedTransport {
		t.Fatalf("unexpected fileClient: timeout=%v transport=%v", fc.Timeout, fc.Transport)
	}
}
