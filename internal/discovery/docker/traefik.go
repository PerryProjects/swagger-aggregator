package docker

import (
	"slices"
	"strings"

	"github.com/perryprojects/docker-swagger-aggregator/internal/discovery"
)

const (
	traefikRouterPrefix     = "traefik.http.routers."
	traefikMiddlewarePrefix = "traefik.http.middlewares."
	traefikRuleSuffix       = ".rule"
)

// TraefikServerURL derives the public base URL from Traefik router labels, and whether the container sees the URL's
// path (keepPath: nothing strips it on the way). Deliberately conservative; it gives up (ok false) unless exactly one
// public URL results:
//   - only routers whose rule is exactly Host(`x`), or Host(`x`) && PathPrefix(`/p`) (either order);
//   - with a path prefix, every middleware of the router must be defined in these labels, so that it is known what
//     happens to the path: a StripPrefix of exactly that prefix strips it, middlewares that do not touch the path
//     keep it, anything else that rewrites paths (or a middleware from another provider or container) gives up;
//   - only routers with TLS configured through labels (`.tls=true` or `.tls.*`), so the scheme is https; entrypoint-level
//     TLS and middlewares in the static config are invisible here.
func TraefikServerURL(labels map[string]string) (string, bool, bool) {
	type derived struct {
		url      string
		keepPath bool
	}
	found := map[derived]bool{}
	for key, rule := range labels {
		router, found1 := strings.CutPrefix(key, traefikRouterPrefix)
		if !found1 {
			continue
		}
		router, found1 = strings.CutSuffix(router, traefikRuleSuffix)
		if !found1 || strings.Contains(router, ".") {
			continue
		}
		host, prefix, ok := discovery.HostPathRule(rule)
		if !ok || !routerHasTLS(labels, router) {
			continue
		}
		keep := false
		if prefix != "" {
			if keep, ok = keepsPath(labels, router, prefix); !ok {
				continue
			}
		}
		found[derived{"https://" + host + strings.TrimRight(prefix, "/"), keep}] = true
	}
	if len(found) != 1 {
		return "", false, false
	}
	for d := range found {
		return d.url, d.keepPath, true
	}
	return "", false, false
}

// keepsPath reports whether the router's middlewares leave prefix in the path (true) or strip it (false); ok is false
// when that is not known from these labels.
func keepsPath(labels map[string]string, router, prefix string) (bool, bool) {
	strip := false
	for ref := range strings.SplitSeq(labels[traefikRouterPrefix+router+".middlewares"], ",") {
		ref = strings.TrimSpace(ref)
		if ref == "" {
			continue
		}
		name, provider, _ := strings.Cut(ref, "@")
		if provider != "" && provider != "docker" {
			return false, false // defined in another provider (file, kubernetes, ...)
		}
		typ, opts := middleware(labels, name)
		switch typ {
		case "": // not in these labels: another container's, or none
			return false, false
		case "stripprefix":
			if !slices.Contains(splitList(opts["prefixes"]), prefix) {
				return false, false
			}
			strip = true
		case "addprefix", "replacepath", "replacepathregex", "stripprefixregex", "chain":
			return false, false // rewrites the path in a way not followed here, or hides other middlewares
		}
	}
	return !strip, true
}

// middleware returns the type of a middleware defined in labels (lower case, e.g. "stripprefix") and its options
// (lower-case keys); "" if it is not defined there.
func middleware(labels map[string]string, name string) (string, map[string]string) {
	typ := ""
	opts := map[string]string{}
	for key, v := range labels {
		rest, ok := strings.CutPrefix(key, traefikMiddlewarePrefix+name+".")
		if !ok {
			continue
		}
		t, opt, _ := strings.Cut(strings.ToLower(rest), ".")
		typ = t
		opts[opt] = v
	}
	return typ, opts
}

func splitList(s string) []string {
	var out []string
	for p := range strings.SplitSeq(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func routerHasTLS(labels map[string]string, router string) bool {
	prefix := traefikRouterPrefix + router + ".tls"
	if labels[prefix] == "true" {
		return true
	}
	for key := range labels {
		if strings.HasPrefix(key, prefix+".") {
			return true
		}
	}
	return false
}
