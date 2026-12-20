# AWS Lambda proxy in Go

A small HTTP proxy that runs on AWS Lambda behind API Gateway. Use it when a browser app needs to call an API that doesn't send CORS headers, or when calls should leave from your own AWS account.

## How it works

Send the target address in the `url` parameter:

```
GET https://<your-api>/proxy?url=https://api.example.com/items&page=2
```

The proxy calls `https://api.example.com/items?page=2` with the same method, body and headers, and returns the response with a CORS header added.

## Settings

| Variable | Required | Example |
| --- | --- | --- |
| `ALLOWED_HOSTS` | Yes | `api.example.com,api.example.org` |
| `ALLOWED_ORIGIN` | For browser apps | `https://app.example.com` |

## Build and deploy

```sh
go test ./...
GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -tags lambda.norpc -o bootstrap .
zip function.zip bootstrap
```

Create a Lambda function with the `provided.al2023` runtime and the `arm64` architecture, upload `function.zip`, set the variables above, and add an API Gateway REST API with Lambda proxy integration.

For binary responses, add the content types under **Binary media types** in API Gateway. Browser preflight (`OPTIONS`) requests should be handled by API Gateway's own CORS setting.

## Security

- Only `https` addresses on hosts in `ALLOWED_HOSTS` are called, and redirects are checked too.
- Logs hold the method, host and status only, never headers, query values or bodies.
- The proxy doesn't identify callers. Protect the API Gateway endpoint with an authorizer, an API key or IAM.

## License

[MIT](LICENSE)
