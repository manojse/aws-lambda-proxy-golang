// Command aws-lambda-proxy-golang is a small HTTP proxy for AWS Lambda behind
// API Gateway. It forwards requests only to the hosts listed in ALLOWED_HOSTS.
package main

import (
	"context"
	"encoding/base64"
	"errors"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/aws/aws-lambda-go/events"
	"github.com/aws/aws-lambda-go/lambda"
)

const maxResponseBytes = 4 << 20 // Lambda allows about 6 MB, and base64 adds a third

// Headers that belong to one connection, or that API Gateway adds. Not forwarded.
var skipRequestHeaders = map[string]bool{
	"Accept-Encoding": true, "Connection": true, "Content-Length": true, "Host": true,
	"Postman-Token": true, "Transfer-Encoding": true, "User-Agent": true, "X-Amzn-Trace-Id": true,
	"X-Forwarded-For": true, "X-Forwarded-Port": true, "X-Forwarded-Proto": true,
}

var skipResponseHeaders = map[string]bool{
	"Connection": true, "Content-Length": true, "Transfer-Encoding": true,
	"Access-Control-Allow-Origin": true,
}

type proxy struct {
	allowed map[string]bool
	origin  string // Access-Control-Allow-Origin
	client  *http.Client
}

func newProxy(allowedHosts, origin string, transport http.RoundTripper) *proxy {
	p := &proxy{allowed: map[string]bool{}, origin: origin}
	for _, h := range strings.Split(allowedHosts, ",") {
		if h = strings.ToLower(strings.TrimSpace(h)); h != "" {
			p.allowed[h] = true
		}
	}
	p.client = &http.Client{
		Transport: transport,
		Timeout:   20 * time.Second,
		// A redirect must not lead to a host that isn't allowed.
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return errors.New("too many redirects")
			}
			return p.check(req.URL)
		},
	}
	return p
}

func (p *proxy) check(u *url.URL) error {
	if u.Scheme != "https" {
		return errors.New("only https URLs are allowed")
	}
	if !p.allowed[strings.ToLower(u.Hostname())] {
		return errors.New("this host is not allowed")
	}
	return nil
}

func (p *proxy) handle(ctx context.Context, in events.APIGatewayProxyRequest) (events.APIGatewayProxyResponse, error) {
	target, err := url.Parse(in.QueryStringParameters["url"])
	if err != nil || target.Host == "" {
		return p.fail(http.StatusBadRequest, "add a valid url parameter"), nil
	}
	if err := p.check(target); err != nil {
		return p.fail(http.StatusForbidden, err.Error()), nil
	}

	// Every query parameter except "url" goes to the target.
	extra := url.Values{}
	for k, v := range in.QueryStringParameters {
		if k != "url" {
			extra.Set(k, v)
		}
	}
	if len(extra) > 0 {
		if target.RawQuery != "" {
			target.RawQuery += "&"
		}
		target.RawQuery += extra.Encode()
	}

	body := in.Body
	if in.IsBase64Encoded {
		raw, err := base64.StdEncoding.DecodeString(in.Body)
		if err != nil {
			return p.fail(http.StatusBadRequest, "the body is not valid base64"), nil
		}
		body = string(raw)
	}
	req, err := http.NewRequestWithContext(ctx, in.HTTPMethod, target.String(), strings.NewReader(body))
	if err != nil {
		return p.fail(http.StatusBadRequest, "the request is not valid"), nil
	}
	for k, v := range in.Headers {
		if !skipRequestHeaders[http.CanonicalHeaderKey(k)] {
			req.Header.Set(k, v)
		}
	}

	res, err := p.client.Do(req)
	if err != nil {
		// Log the host only: the full URL, headers and body can hold secrets.
		log.Printf("%s %s failed", in.HTTPMethod, target.Hostname())
		return p.fail(http.StatusBadGateway, "could not reach the target"), nil
	}
	defer res.Body.Close()
	data, err := io.ReadAll(io.LimitReader(res.Body, maxResponseBytes+1))
	if err != nil || len(data) > maxResponseBytes {
		return p.fail(http.StatusBadGateway, "the response is too large or incomplete"), nil
	}
	log.Printf("%s %s %d", in.HTTPMethod, target.Hostname(), res.StatusCode)

	out := events.APIGatewayProxyResponse{StatusCode: res.StatusCode, MultiValueHeaders: map[string][]string{}}
	for k, v := range res.Header {
		if !skipResponseHeaders[k] {
			out.MultiValueHeaders[k] = v
		}
	}
	p.cors(&out)
	if utf8.Valid(data) {
		out.Body = string(data)
	} else {
		out.Body, out.IsBase64Encoded = base64.StdEncoding.EncodeToString(data), true
	}
	return out, nil
}

func (p *proxy) fail(status int, message string) events.APIGatewayProxyResponse {
	out := events.APIGatewayProxyResponse{StatusCode: status, Body: message, MultiValueHeaders: map[string][]string{"Content-Type": {"text/plain"}}}
	p.cors(&out)
	return out
}

func (p *proxy) cors(out *events.APIGatewayProxyResponse) {
	if p.origin != "" {
		out.MultiValueHeaders["Access-Control-Allow-Origin"] = []string{p.origin}
	}
}

func main() {
	p := newProxy(os.Getenv("ALLOWED_HOSTS"), os.Getenv("ALLOWED_ORIGIN"), nil)
	if len(p.allowed) == 0 {
		log.Fatal("set ALLOWED_HOSTS, for example: api.example.com,api.example.org")
	}
	lambda.Start(p.handle)
}
