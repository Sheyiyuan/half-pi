package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/health/grpc_health_v1"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/facehttp"
)

func runReadyCLI(args []string, output io.Writer) error {
	flags := flag.NewFlagSet("ready", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	faceURL := flags.String("face-url", "https://127.0.0.1:15707", "Face HTTPS endpoint")
	handURL := flags.String("hand-url", "grpcs://127.0.0.1:15708", "Hand gRPC endpoint")
	caFile := flags.String("ca-file", "", "trusted gateway TLS certificate (PEM)")
	if err := flags.Parse(args); err != nil {
		return usage("%v", err)
	}
	if flags.NArg() != 0 {
		return usage("ready does not accept positional arguments")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	if err := checkGatewayReady(ctx, *faceURL, *handURL, *caFile); err != nil {
		return cliWrap("not_ready", 1, "probe gateway", err)
	}
	_, err := fmt.Fprintln(output, "ready")
	return err
}

func checkGatewayReady(ctx context.Context, faceURL, handURL, caFile string) error {
	face, err := gatewayProbeURL(faceURL, "https")
	if err != nil {
		return fmt.Errorf("Face endpoint: %w", err)
	}
	hand, err := gatewayProbeURL(handURL, "grpcs")
	if err != nil {
		return fmt.Errorf("Hand endpoint: %w", err)
	}
	client, err := facehttp.NewHTTPClient(caFile)
	if err != nil {
		return err
	}
	transport := client.Transport.(*http.Transport)
	transport.Proxy = nil
	defer transport.CloseIdleConnections()

	face.Path = facehttp.OpenAPIPath
	request, err := http.NewRequestWithContext(ctx, http.MethodHead, face.String(), nil)
	if err != nil {
		return fmt.Errorf("build Face HTTPS probe: %w", err)
	}
	response, err := client.Do(request)
	if err != nil {
		return fmt.Errorf("probe Face HTTPS: %w", err)
	}
	_ = response.Body.Close()
	if response.StatusCode != http.StatusOK || response.Header.Get("Content-Type") != "application/json" {
		return fmt.Errorf("Face OpenAPI unavailable: HTTP status %d", response.StatusCode)
	}

	// 两个端点使用同一信任配置，由各自的拨号地址校验证书名称。
	target := (&url.URL{Scheme: "dns", Path: "/" + hand.Host}).String()
	conn, err := grpc.NewClient(target, grpc.WithNoProxy(),
		grpc.WithTransportCredentials(credentials.NewTLS(transport.TLSClientConfig)))
	if err != nil {
		return fmt.Errorf("configure Hand gRPC probe: %w", err)
	}
	defer conn.Close()
	health, err := grpc_health_v1.NewHealthClient(conn).Check(ctx, &grpc_health_v1.HealthCheckRequest{})
	if err != nil {
		return fmt.Errorf("probe Hand gRPC: %w", err)
	}
	if health.GetStatus() != grpc_health_v1.HealthCheckResponse_SERVING {
		return fmt.Errorf("Hand gRPC health: %s", health.GetStatus())
	}
	return nil
}

func gatewayProbeURL(address, scheme string) (*url.URL, error) {
	endpoint, err := url.Parse(address)
	if err != nil || endpoint.Scheme != scheme || endpoint.Hostname() == "" || endpoint.Port() == "" ||
		endpoint.User != nil || endpoint.Path != "" || endpoint.ForceQuery || endpoint.RawQuery != "" || endpoint.Fragment != "" {
		return nil, fmt.Errorf("expected %s://host:port", scheme)
	}
	return endpoint, nil
}
