package main

import (
	"bytes"
	"context"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/aws/aws-lambda-go/events"
)

func setup(t *testing.T) (*proxy, string) {
	t.Helper()
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/away":
			http.Redirect(w, r, "https://blocked.example/", http.StatusFound)
		case "/binary":
			w.Write([]byte{0xff, 0xfe, 0x00})
		default:
			b, _ := io.ReadAll(r.Body)
			w.Header().Add("Set-Cookie", "a=1")
			w.Header().Add("Set-Cookie", "b=2")
			w.WriteHeader(http.StatusCreated)
			io.WriteString(w, r.Method+"|"+r.URL.RawQuery+"|"+r.Header.Get("Authorization")+"|"+r.Header.Get("X-Forwarded-For")+"|"+string(b))
		}
	}))
	t.Cleanup(srv.Close)
	return newProxy(" 127.0.0.1 ,api.example.com", "https://app.example", srv.Client().Transport), srv.URL
}

func send(t *testing.T, p *proxy, in events.APIGatewayProxyRequest) events.APIGatewayProxyResponse {
	t.Helper()
	out, err := p.handle(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func get(u string) events.APIGatewayProxyRequest {
	return events.APIGatewayProxyRequest{HTTPMethod: "GET", QueryStringParameters: map[string]string{"url": u}}
}

func TestForwardsRequest(t *testing.T) {
	p, base := setup(t)
	var logs bytes.Buffer
	log.SetOutput(&logs)
	defer log.SetOutput(os.Stderr)
	out := send(t, p, events.APIGatewayProxyRequest{
		HTTPMethod:            "POST",
		QueryStringParameters: map[string]string{"url": base + "/x?a=1", "b": "2"},
		Headers:               map[string]string{"authorization": "Bearer secret", "x-forwarded-for": "10.0.0.1"},
		Body:                  "aGVsbG8=", IsBase64Encoded: true,
	})
	if want := "POST|a=1&b=2|Bearer secret||hello"; out.Body != want || out.StatusCode != 201 {
		t.Errorf("got %d %q, want %q", out.StatusCode, out.Body, want)
	}
	if len(out.MultiValueHeaders["Set-Cookie"]) != 2 {
		t.Error("lost a repeated header")
	}
	if out.MultiValueHeaders["Access-Control-Allow-Origin"][0] != "https://app.example" {
		t.Error("wrong CORS origin")
	}
	if strings.Contains(logs.String(), "secret") || strings.Contains(logs.String(), "hello") {
		t.Error("secrets were logged: " + logs.String())
	}
}

func TestBlocks(t *testing.T) {
	p, base := setup(t)
	for u, want := range map[string]int{
		"":                                  400,
		"not a url":                         400,
		"https://blocked.example/":          403,
		"http://api.example.com/":           403,
		"http://169.254.169.254/latest/":    403,
		"https://api.example.com.evil.com/": 403,
		"https://api.example.com@evil.com/": 403,
		base + "/away":                      502,
	} {
		if out := send(t, p, get(u)); out.StatusCode != want {
			t.Errorf("%q: got %d, want %d", u, out.StatusCode, want)
		}
	}
}

func TestBinaryResponse(t *testing.T) {
	p, base := setup(t)
	if out := send(t, p, get(base+"/binary")); !out.IsBase64Encoded || out.Body != "//4A" {
		t.Errorf("got %+v", out)
	}
}
