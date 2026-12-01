package healthcheck

import (
	"context"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func testClientFactory(ts *httptest.Server) func(time.Duration) *http.Client {
	return func(timeout time.Duration) *http.Client {
		jar, _ := cookiejar.New(nil)
		return &http.Client{
			Timeout:   timeout,
			Transport: ts.Client().Transport,
			Jar:       jar,
		}
	}
}

func TestProbeBrowserGETPassesHead404AndBotUA404(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodHead {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		ua := r.Header.Get("User-Agent")
		if !strings.Contains(ua, "Mozilla/5.0") || strings.Contains(ua, "wimotek-url-healthcheck") {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("<!doctype html><title>OK</title>"))
	}))
	defer ts.Close()

	res := probeWithClientFactory(context.Background(), ts.URL+"/0861e0e8", 5, true, 0, testClientFactory(ts))
	if res.Status != "healthy" || res.HTTPCode != http.StatusOK {
		t.Fatalf("expected healthy 200, got status=%s code=%d err=%s", res.Status, res.HTTPCode, res.Error)
	}
}

func TestProbeRetriesTransientCDN525AndPreservesCookies(t *testing.T) {
	var entryHits atomic.Int32
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/entry":
			if entryHits.Add(1) == 1 {
				w.WriteHeader(525)
				return
			}
			http.SetCookie(w, &http.Cookie{Name: "gate", Value: "pass", Path: "/"})
			http.Redirect(w, r, "/panel", http.StatusFound)
		case "/panel":
			c, err := r.Cookie("gate")
			if err != nil || c.Value != "pass" {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			w.WriteHeader(http.StatusOK)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer ts.Close()

	res := probeWithClientFactory(context.Background(), ts.URL+"/entry", 5, true, 0, testClientFactory(ts))
	if res.Status != "healthy" || res.HTTPCode != http.StatusOK {
		t.Fatalf("expected healthy 200 after retry & redirect cookie, got status=%s code=%d err=%s", res.Status, res.HTTPCode, res.Error)
	}
	if entryHits.Load() != 2 {
		t.Fatalf("expected 2 entry hits (initial 525 + 1 retry), got %d", entryHits.Load())
	}
}

func TestProbeGenuine404StaysInvalidWithoutRetry(t *testing.T) {
	var hits atomic.Int32
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusNotFound)
	}))
	defer ts.Close()

	res := probeWithClientFactory(context.Background(), ts.URL+"/missing", 5, true, 0, testClientFactory(ts))
	if res.Status != "invalid" || res.HTTPCode != http.StatusNotFound {
		t.Fatalf("expected invalid 404, got status=%s code=%d err=%s", res.Status, res.HTTPCode, res.Error)
	}
	if hits.Load() != 1 {
		t.Fatalf("expected 1 hit without retry on 404, got %d", hits.Load())
	}
}

func TestProbeBlocksInternalLoopbackByDefault(t *testing.T) {
	res := Probe(context.Background(), "http://127.0.0.1:8080/secret", 3)
	if res.Status != "invalid" || !strings.Contains(res.Error, "内网") {
		t.Fatalf("expected internal loopback block, got status=%s err=%s", res.Status, res.Error)
	}
}

func TestProbeIgnoresSelfSignedTLSCertificate(t *testing.T) {
	safeClient := newSafeHTTPClient(5 * time.Second)
	tr, ok := safeClient.Transport.(*http.Transport)
	if !ok || tr.TLSClientConfig == nil || !tr.TLSClientConfig.InsecureSkipVerify {
		t.Fatalf("expected newSafeHTTPClient transport to have TLSClientConfig.InsecureSkipVerify=true")
	}

	ts := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("<!doctype html><title>Self-Signed Panel</title>"))
	}))
	defer ts.Close()

	res := probeWithClientFactory(context.Background(), ts.URL+"/panel", 5, true, 0, func(timeout time.Duration) *http.Client {
		return newProbeHTTPClient(timeout, false)
	})
	if res.Status != "healthy" || res.HTTPCode != http.StatusOK {
		t.Fatalf("expected healthy 200 on self-signed TLS server, got status=%s code=%d err=%s", res.Status, res.HTTPCode, res.Error)
	}
}
