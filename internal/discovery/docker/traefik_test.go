package docker_test

import (
	"testing"

	"github.com/perryprojects/docker-swagger-aggregator/internal/discovery/docker"
)

func TestTraefikServerURL(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		labels map[string]string
		want   string // "" = no derivation
		keep   bool   // the container sees the path prefix
	}{
		{"host + tls=true", map[string]string{
			"traefik.http.routers.api.rule": "Host(`api.example.com`)",
			"traefik.http.routers.api.tls":  "true",
		}, "https://api.example.com", false},
		{"host + certresolver counts as tls", map[string]string{
			"traefik.http.routers.api.rule":             "Host(`api.example.com`)",
			"traefik.http.routers.api.tls.certresolver": "le",
		}, "https://api.example.com", false},
		{"http and https routers, same host", map[string]string{
			"traefik.http.routers.api.rule":        "Host(`api.example.com`)",
			"traefik.http.routers.api-sec.rule":    "Host(`api.example.com`)",
			"traefik.http.routers.api-sec.tls":     "true",
			"traefik.http.routers.api.entrypoints": "web",
		}, "https://api.example.com", false},
		{
			"no tls label: scheme unknown",
			map[string]string{"traefik.http.routers.api.rule": "Host(`api.example.com`)"},
			"",
			false,
		},
		{"path prefix stripped by a StripPrefix in the labels", map[string]string{
			"traefik.http.routers.api.rule":                            "Host(`a.example.com`) && PathPrefix(`/bifi`)",
			"traefik.http.routers.api.tls":                             "true",
			"traefik.http.routers.api.middlewares":                     "bifi-strip@docker, auth",
			"traefik.http.middlewares.bifi-strip.stripPrefix.prefixes": "/bifi",
			"traefik.http.middlewares.auth.basicauth.users":            "x:y",
		}, "https://a.example.com/bifi", false},
		{"path prefix kept: no path-changing middleware, either rule order", map[string]string{
			"traefik.http.routers.api.rule": "PathPrefix(`/v1/`) && Host(`a.example.com`)",
			"traefik.http.routers.api.tls":  "true",
		}, "https://a.example.com/v1", true},
		{"middleware from the file provider: unknown", map[string]string{
			"traefik.http.routers.api.rule":        "Host(`a.example.com`) && PathPrefix(`/v1`)",
			"traefik.http.routers.api.tls":         "true",
			"traefik.http.routers.api.middlewares": "strip@file",
		}, "", false},
		{"middleware of another container: unknown", map[string]string{
			"traefik.http.routers.api.rule":        "Host(`a.example.com`) && PathPrefix(`/v1`)",
			"traefik.http.routers.api.tls":         "true",
			"traefik.http.routers.api.middlewares": "shared-strip",
		}, "", false},
		{"strip prefix of another path", map[string]string{
			"traefik.http.routers.api.rule":                   "Host(`a.example.com`) && PathPrefix(`/v1`)",
			"traefik.http.routers.api.tls":                    "true",
			"traefik.http.routers.api.middlewares":            "s",
			"traefik.http.middlewares.s.stripprefix.prefixes": "/v2",
		}, "", false},
		{"path rewritten otherwise", map[string]string{
			"traefik.http.routers.api.rule":                "Host(`a.example.com`) && PathPrefix(`/v1`)",
			"traefik.http.routers.api.tls":                 "true",
			"traefik.http.routers.api.middlewares":         "c",
			"traefik.http.middlewares.c.chain.middlewares": "s",
		}, "", false},
		{"other path rules are not handled", map[string]string{
			"traefik.http.routers.api.rule": "Host(`a.example.com`) && Path(`/v1`)",
			"traefik.http.routers.api.tls":  "true",
		}, "", false},
		{"regexp / or rules are not handled", map[string]string{
			"traefik.http.routers.api.rule": "Host(`a.example.com`) || Host(`b.example.com`)",
			"traefik.http.routers.api.tls":  "true",
		}, "", false},
		{"two different hosts", map[string]string{
			"traefik.http.routers.a.rule": "Host(`a.example.com`)", "traefik.http.routers.a.tls": "true",
			"traefik.http.routers.b.rule": "Host(`b.example.com`)", "traefik.http.routers.b.tls": "true",
		}, "", false},
		{"no traefik labels", map[string]string{"foo": "bar"}, "", false},
	}
	for _, tt := range tests {
		got, keep, ok := docker.TraefikServerURL(tt.labels)
		if got != tt.want || ok != (tt.want != "") || keep != tt.keep {
			t.Errorf("%s: got (%q, keep %v, %v), want %q, keep %v", tt.name, got, keep, ok, tt.want, tt.keep)
		}
	}
}
