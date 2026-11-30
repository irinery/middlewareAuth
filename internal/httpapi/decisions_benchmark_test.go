package httpapi

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/irinery/middlewareAuth/pkg/client"
)

const benchmarkNoFallback = "http://127.0.0.1:0"

func BenchmarkDecisionTransport(b *testing.B) {
	h := decisionHandlerWithStub(b, nil)
	httpServer := httptest.NewServer(h)
	b.Cleanup(httpServer.Close)
	tlsServer := httptest.NewTLSServer(h)
	b.Cleanup(tlsServer.Close)
	socket := fixtureUnixServer(b, h.DecisionUnixHandler())
	transports := []struct {
		name    string
		base    string
		options func(*client.ClientOptions)
	}{
		{name: "HTTP_TCP", base: httpServer.URL, options: func(o *client.ClientOptions) {
			o.HTTPClient = warmBenchmarkClient(http.DefaultClient)
		}},
		{name: "HTTP_Unix", base: benchmarkNoFallback, options: func(o *client.ClientOptions) {
			o.DecisionUnixSocket = socket
		}},
		{name: "HTTPS_TCP", base: tlsServer.URL, options: func(o *client.ClientOptions) {
			o.HTTPClient = warmBenchmarkClient(tlsServer.Client())
		}},
		{name: "WSS", base: benchmarkNoFallback, options: func(o *client.ClientOptions) {
			o.HTTPClient = warmBenchmarkClient(tlsServer.Client())
			o.DecisionWebSocketURL = "wss" + strings.TrimPrefix(tlsServer.URL, "https")
		}},
	}
	for _, transport := range transports {
		for _, parallel := range []int{1, 8} {
			b.Run(fmt.Sprintf("%s/concurrency_%d", transport.name, parallel), func(b *testing.B) {
				sdk := fixtureClient(b, transport.base, transport.options)
				request := fixtureRequest("O cliente confirmou a entrega.")
				measureDecisions(b, sdk, request, parallel)
			})
		}
	}
}

func warmBenchmarkClient(base *http.Client) *http.Client {
	transport := base.Transport
	if transport == nil {
		transport = http.DefaultTransport
	}
	configured := transport.(*http.Transport).Clone()
	configured.MaxIdleConnsPerHost = 8
	configured.Proxy = nil
	return &http.Client{Transport: configured}
}

func measureDecisions(b *testing.B, sdk *client.Client, request client.DecisionRequest, parallel int) {
	b.Helper()
	run := func(count int, timings []time.Duration) {
		var wg sync.WaitGroup
		failures := make(chan error, parallel)
		for worker := 0; worker < min(parallel, count); worker++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for n := worker; n < count; n += parallel {
					start := time.Now()
					if _, err := sdk.Decisions.Evaluate(context.Background(), request); err != nil {
						failures <- err
						return
					}
					if timings != nil {
						timings[n] = time.Since(start)
					}
				}
			}()
		}
		wg.Wait()
		select {
		case err := <-failures:
			b.Fatal(err)
		default:
		}
	}
	run(8*parallel, nil)
	timings := make([]time.Duration, b.N)
	b.ResetTimer()
	run(b.N, timings)
	b.StopTimer()
	slices.Sort(timings)
	b.ReportMetric(float64(timings[(95*len(timings)+99)/100-1])/float64(time.Microsecond), "p95-us")
}
