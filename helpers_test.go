package audit_test

import (
	"io"
	"maps"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/elastic/elastic-transport-go/v8/elastictransport"
	"github.com/elastic/go-elasticsearch/v9"
	laravel "go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/crypt"
	"go.laravel.com/laraveltest"
	"go.laravel.com/routing"
	"go.laravel.com/web"

	audit "github.com/tsitsishvili/laravel-go-audit"
	elastic "github.com/tsitsishvili/laravel-go-elastic"
)

type request struct {
	Method, Path, Body string
}

// es is a stubbed Elasticsearch node. answer decides each reply; without one
// every request gets 200 and an empty object.
type es struct {
	mu       sync.Mutex
	requests []request
	answer   func(method, path string) (status int, body string)
}

func (s *es) RoundTrip(req *http.Request) (*http.Response, error) {
	body := ""
	if req.Body != nil {
		raw, err := io.ReadAll(req.Body)
		if err != nil {
			return nil, err
		}
		body = string(raw)
	}

	s.mu.Lock()
	s.requests = append(s.requests, request{req.Method, req.URL.RequestURI(), body})
	answer := s.answer
	s.mu.Unlock()

	status, payload := http.StatusOK, "{}"
	if answer != nil {
		status, payload = answer(req.Method, req.URL.Path)
	}

	return &http.Response{
		StatusCode: status,
		Header:     http.Header{"Content-Type": {"application/json"}, "X-Elastic-Product": {"Elasticsearch"}},
		Body:       io.NopCloser(strings.NewReader(payload)),
		Request:    req,
	}, nil
}

func (s *es) sent() []request {
	s.mu.Lock()
	defer s.mu.Unlock()

	return append([]request(nil), s.requests...)
}

// lines lists what was sent as "METHOD /path".
func (s *es) lines() []string {
	var lines []string
	for _, req := range s.sent() {
		lines = append(lines, req.Method+" "+req.Path)
	}

	return lines
}

// replies answers each "METHOD /path" in answers. Anything else is absent
// when read and accepted when written, as on an empty cluster.
func replies(answers map[string][2]any) func(method, path string) (int, string) {
	return func(method, path string) (int, string) {
		if answer, ok := answers[method+" "+path]; ok {
			return answer[0].(int), answer[1].(string)
		}
		if method == http.MethodGet || method == http.MethodHead {
			return http.StatusNotFound, `{"error":{"reason":"not found"}}`
		}

		return http.StatusOK, "{}"
	}
}

// activityLog is a log type like the one the activity package installs.
func activityLog(cfg *audit.Config) {
	cfg.Logs = append(cfg.Logs, audit.Log{
		Name:          "activity_logs",
		SchemaVersion: 4,
		Properties:    map[string]any{"action": map[string]any{"type": "keyword"}},
	})
}

// options builds an application that reads neither the shell's variables nor
// a .env file.
func options(node *es, env map[string]string, configure ...func(cfg *audit.Config)) laravel.Options {
	vars := map[string]string{
		"APP_ENV":        string(config.Testing),
		"APP_KEY":        crypt.GenerateKey(crypt.AES256CBC),
		"SESSION_DRIVER": "memory",
		"FEATURE_STORE":  "memory",
	}
	maps.Copy(vars, env)
	environment := config.NewEnv(vars)

	return laravel.Options{
		Config: config.FromEnv(environment),
		Env:    environment,
		Routes: laravel.Routes{Web: func(route *routing.Router, _ *config.Config) {
			route.Get("/write", func(r *web.Request) *web.Response {
				if err := audit.From(r).Write(r, "activity_logs", map[string]any{"action": "page.viewed"}); err != nil {
					return web.Fail(err)
				}

				return web.Text("written")
			})
		}},
		Packages: []laravel.Package{
			elastic.New(func(cfg *elastic.Config) {
				cfg.Options = append(cfg.Options, elasticsearch.WithTransportOptions(elastictransport.WithTransport(node)))
			}),
			audit.New(configure...),
		},
	}
}

func newApp(t *testing.T, node *es, env map[string]string, configure ...func(cfg *audit.Config)) *laraveltest.Client {
	t.Helper()

	return laraveltest.New(t, options(node, env, append([]func(cfg *audit.Config){activityLog}, configure...)...))
}

func startErr(env map[string]string, configure ...func(cfg *audit.Config)) error {
	app, err := laravel.New(options(&es{}, env, configure...))
	if err == nil {
		_ = app.Close()
	}

	return err
}
