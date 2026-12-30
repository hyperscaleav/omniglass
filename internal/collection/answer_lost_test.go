package collection_test

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/collection"
	"github.com/hyperscaleav/omniglass/internal/driver"
	"github.com/hyperscaleav/omniglass/internal/nettest"
)

// silent accepts connections and never answers.
func silent(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var held []net.Conn
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			held = append(held, c)
		}
	}()
	t.Cleanup(func() {
		_ = l.Close()
		<-done
		for _, c := range held {
			_ = c.Close()
		}
	})
	return l.Addr().String()
}

// TestAnswerLost (#4253): only an exchange that went out and drew no answer
// is lost; a refused connection, or a failure the component answered, is not.
func TestAnswerLost(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	line := collection.NewLineExchanger()
	_, err := line.Exchange(ctx, nettest.RefusedAddr(t), "ON", time.Second)
	if err == nil || collection.AnswerLost(err) {
		t.Errorf("line, connection refused: lost = true or no error (%v)", err)
	}
	_, err = line.Exchange(ctx, silent(t), "ON", 200*time.Millisecond)
	if err == nil || !collection.AnswerLost(err) {
		t.Errorf("line, no answer: not lost (%v)", err)
	}

	post := func(target string) error {
		_, _, err := (&collection.Runner{HTTPFetch: collection.NewHTTPFetcher()}).DoHTTP(ctx, collection.HTTPExchange{
			Target: target, Request: driver.Request{Method: http.MethodPost, Path: "/on"}, Timeout: 500 * time.Millisecond, BodyCap: 1024}, nil)
		return err
	}
	if err := post(nettest.RefusedAddr(t)); err == nil || collection.AnswerLost(err) {
		t.Errorf("http, connection refused: lost = true or no error (%v)", err)
	}
	if err := post(silent(t)); err == nil || !collection.AnswerLost(err) {
		t.Errorf("http, no answer: not lost (%v)", err)
	}
	refusing := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusForbidden) }))
	defer refusing.Close()
	if err := post(strings.TrimPrefix(refusing.URL, "http://")); err != nil {
		t.Errorf("http, a 403 is an answer: err = %v", err)
	}
	// An answer that does not say the request did not run (#4253): a success
	// too long to read, and a gateway that heard nothing back.
	long := func(status int) string {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(status)
			_, _ = w.Write([]byte(strings.Repeat("x", 2048)))
		}))
		t.Cleanup(srv.Close)
		return strings.TrimPrefix(srv.URL, "http://")
	}
	if err := post(long(http.StatusOK)); err == nil || !collection.AnswerLost(err) {
		t.Errorf("http, an oversize 200: not lost (%v)", err)
	}
	if err := post(long(http.StatusForbidden)); err == nil || collection.AnswerLost(err) {
		t.Errorf("http, an oversize 403: lost = true or no error (%v)", err)
	}
	for status, want := range map[int]bool{
		http.StatusGatewayTimeout: true, http.StatusBadGateway: true, http.StatusServiceUnavailable: false,
		// A redirect often follows a form post that worked.
		http.StatusFound: true, http.StatusSeeOther: true, http.StatusForbidden: false,
	} {
		err := collection.JudgeHTTPAnswer(collection.HTTPAnswer{Status: status}, collection.HTTPExchange{})
		if err == nil || collection.AnswerLost(err) != want {
			t.Errorf("http %d: lost = %v, want %v (%v)", status, collection.AnswerLost(err), want, err)
		}
	}

	// A component that answers past the cap and ends no line did take the
	// line.
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	go func() {
		c, err := l.Accept()
		if err != nil {
			return
		}
		_, _ = c.Read(make([]byte, 64))
		_, _ = c.Write([]byte(strings.Repeat("x", 70*1024)))
		_ = c.Close()
	}()
	if _, err := line.Exchange(ctx, l.Addr().String(), "ON", 2*time.Second); err == nil || !collection.AnswerLost(err) {
		t.Errorf("line, an answer past the cap: not lost (%v)", err)
	}
}
