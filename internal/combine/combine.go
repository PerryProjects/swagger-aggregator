// Package combine merges the prepared specs of all services into one OpenAPI
// document: every operation under its full public route (server path + spec
// path, so PathPrefix routes stay apart) with the security it declares, plus a
// Markdown overview of all routes and their security in info.description.
package combine

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"github.com/getkin/kin-openapi/openapi2"
	"github.com/getkin/kin-openapi/openapi2conv"
)

// Doc is one service's spec as fetcher.Prepare returned it (OpenAPI 3.x or Swagger 2.0, JSON).
type Doc struct {
	Name  string
	Group string
	Spec  []byte
}

// Combine merges docs (in display order) into one OpenAPI 3.1 document.
// Component names, security scheme names and operationIds get a per-service
// prefix; tags become "<service> › <tag>" and are grouped per service with
// x-tagGroups. A route+method that two services share is kept for the first
// and listed under "Not included" in the overview, as is a spec that cannot be read.
func Combine(docs []Doc) ([]byte, error) {
	c := combiner{
		paths:      map[string]map[string]any{},
		components: map[string]map[string]any{},
		routeKey:   map[string]string{},
		owner:      map[string]string{},
		prefixes:   map[string]bool{},
		cell:       strings.NewReplacer("|", `\|`, "\r", "", "\n", " "),
		unsafeName: regexp.MustCompile(`[^A-Za-z0-9._-]+`),
		template:   regexp.MustCompile(`\{[^}]*\}`),
	}
	for _, d := range docs {
		if err := c.add(d); err != nil {
			c.problems = append(c.problems, fmt.Sprintf("%s: left out, %v", d.Name, err))
		}
	}
	var md strings.Builder
	md.WriteString("Every route of every service, with the security its spec declares. " +
		"Generated from the live specs.\n")
	if len(c.problems) > 0 {
		md.WriteString("\n## Not included\n\n")
		for _, p := range c.problems {
			md.WriteString("- " + c.cell.Replace(p) + "\n")
		}
	}
	md.WriteString(c.overview.String())

	out := map[string]any{
		"openapi":     "3.1.1",
		"info":        map[string]any{"title": "All APIs", "version": "combined", "description": md.String()},
		"paths":       c.paths,
		"tags":        c.tags,
		"x-tagGroups": c.groups,
	}
	if len(c.components) > 0 {
		out["components"] = c.components
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(out); err != nil {
		return nil, err
	}
	return bytes.TrimRight(buf.Bytes(), "\n"), nil
}

type combiner struct {
	paths      map[string]map[string]any
	components map[string]map[string]any
	tags       []map[string]any
	groups     []map[string]any
	routeKey   map[string]string // route with {params} blanked -> route as first written (OpenAPI treats both as one path)
	owner      map[string]string // blanked route (+ " " + method) -> service
	prefixes   map[string]bool
	problems   []string
	overview   strings.Builder

	cell       *strings.Replacer // Markdown table cell escaping
	unsafeName *regexp.Regexp    // characters not allowed in component names
	template   *regexp.Regexp    // {param} in a path
}

// service is the state of one doc while it is merged.
type service struct {
	name, prefix string
	doc          map[string]any
	schemes      map[string]any // securitySchemes under their original names
	tagNames     []string
	tagDefined   map[string]bool
}

func (c *combiner) add(d Doc) error {
	doc, err := load(d.Spec)
	if err != nil {
		return err
	}
	s := &service{name: d.Name, prefix: c.prefix(d.Name), doc: doc, tagDefined: map[string]bool{}}
	comps, _ := doc["components"].(map[string]any)
	s.schemes, _ = comps["securitySchemes"].(map[string]any)
	rewriteRefs(doc, s.prefix)
	c.addComponents(comps, s.prefix)

	title := d.Name
	if d.Group != "" {
		title = d.Group + " / " + d.Name
	}
	info, _ := doc["info"].(map[string]any)
	origin, prefix := split(doc["servers"])
	fmt.Fprintf(
		&c.overview,
		"\n## %s\n\n%s %s · base `%s`\n\n| Method | Route | Summary | Security |\n|---|---|---|---|\n",
		c.cell.Replace(title),
		c.cell.Replace(str(info["title"])),
		c.cell.Replace(str(info["version"])),
		origin+prefix,
	)

	tagDefs, _ := doc["tags"].([]any)
	for _, td := range tagDefs {
		if m, ok := td.(map[string]any); ok {
			if n, isStr := m["name"].(string); isStr {
				m["name"] = s.tag(n)
				s.tagDefined[s.tag(n)] = true
				c.tags = append(c.tags, m)
			}
		}
	}
	paths, _ := doc["paths"].(map[string]any)
	for _, key := range sortedKeys(paths) {
		c.addPathItem(s, key, paths[key])
	}
	for _, n := range s.tagNames {
		if !s.tagDefined[n] {
			c.tags = append(c.tags, map[string]any{"name": n})
		}
	}
	if len(s.tagNames) > 0 {
		c.groups = append(c.groups, map[string]any{"name": title, "tags": s.tagNames})
	}
	return nil
}

// tag returns the combined name of one of the service's tags and remembers it for its tag group.
func (s *service) tag(t string) string {
	name := s.name + " › " + t
	if !slices.Contains(s.tagNames, name) {
		s.tagNames = append(s.tagNames, name)
	}
	return name
}

func (c *combiner) addComponents(comps map[string]any, prefix string) {
	for typ, m := range comps {
		entries, ok := m.(map[string]any)
		if !ok || strings.HasPrefix(typ, "x-") {
			continue
		}
		if c.components[typ] == nil {
			c.components[typ] = map[string]any{}
		}
		for name, e := range entries {
			c.components[typ][prefix+name] = e
		}
	}
}

func (c *combiner) addPathItem(s *service, key string, v any) {
	item, ok := v.(map[string]any)
	if !ok {
		return
	}
	if _, isRef := item["$ref"]; isRef {
		c.problems = append(c.problems, fmt.Sprintf("%s: path %s is a $ref, left out", s.name, key))
		return
	}
	for _, m := range httpMethods() {
		if op, isOp := item[m].(map[string]any); isOp {
			c.addOperation(s, key, item, m, op)
		}
	}
}

func (c *combiner) addOperation(s *service, key string, item map[string]any, method string, op map[string]any) {
	servers := s.doc["servers"]
	if v, has := item["servers"]; has {
		servers = v
	}
	if v, has := op["servers"]; has {
		servers = v
	}
	origin, prefix := split(servers)
	route := prefix + key
	sec, hasSec := op["security"]
	if !hasSec {
		sec, hasSec = s.doc["security"]
	}
	// The table lists every route, also one that cannot be an operation of its own (see claim).
	summary := str(op["summary"])
	clash := c.claim(route, method, s.name)
	if clash != "" {
		summary = strings.TrimSpace(summary + " ⚠ only listed here: same route as in " + clash)
	}
	fmt.Fprintf(&c.overview, "| %s | `%s` | %s | %s |\n", strings.ToUpper(method), c.cell.Replace(origin+route),
		c.cell.Replace(summary), c.cell.Replace(describe(sec, hasSec, s.schemes)))
	if clash != "" {
		return
	}
	if hasSec {
		op["security"] = renameRequirements(sec, s.prefix)
	}
	if params := mergeParams(item["parameters"], op["parameters"]); len(params) > 0 {
		op["parameters"] = params
	} else {
		delete(op, "parameters")
	}
	if origin == "" {
		origin = "/"
	}
	op["servers"] = []any{map[string]any{"url": origin, "description": s.name}}
	tags, _ := op["tags"].([]any)
	if len(tags) == 0 {
		tags = []any{s.name}
	}
	for i, t := range tags {
		tags[i] = s.tag(fmt.Sprint(t))
	}
	op["tags"] = tags

	if c.paths[route] == nil {
		c.paths[route] = map[string]any{}
	}
	c.paths[route][method] = op
}

// claim reserves route+method for a service. If another service has it (OpenAPI
// paths carry no host, so the same path on two hosts clashes too), it records the
// problem and returns that service.
func (c *combiner) claim(route, method, name string) string {
	blank := c.template.ReplaceAllString(route, "{}")
	if first, seen := c.routeKey[blank]; seen && (first != route || c.owner[blank+" "+method] != "") {
		other := cmp.Or(c.owner[blank+" "+method], c.owner[blank])
		c.problems = append(c.problems, fmt.Sprintf("%s %s of %s: same route as in %s; listed in its table only",
			strings.ToUpper(method), route, name, other))
		return other
	}
	c.routeKey[blank] = route
	c.owner[blank+" "+method] = name
	if c.owner[blank] == "" {
		c.owner[blank] = name
	}
	return ""
}

// prefix returns a unique component-name-safe prefix for a service.
func (c *combiner) prefix(name string) string {
	base := c.unsafeName.ReplaceAllString(name, "_")
	p := base + "_"
	for i := 2; c.prefixes[p]; i++ {
		p = fmt.Sprintf("%s%d_", base, i)
	}
	c.prefixes[p] = true
	return p
}

func httpMethods() []string {
	return []string{"get", "put", "post", "delete", "options", "head", "patch", "trace"}
}

// load decodes a prepared spec; Swagger 2.0 is converted to OpenAPI 3.
func load(spec []byte) (map[string]any, error) {
	var head struct {
		Swagger string `json:"swagger"`
	}
	if json.Unmarshal(spec, &head) == nil && head.Swagger == "2.0" {
		var v2 openapi2.T
		if err := json.Unmarshal(spec, &v2); err != nil {
			return nil, fmt.Errorf("reading Swagger 2.0: %w", err)
		}
		v3, err := openapi2conv.ToV3(&v2)
		if err != nil {
			return nil, fmt.Errorf("converting Swagger 2.0: %w", err)
		}
		if spec, err = json.Marshal(v3); err != nil {
			return nil, err
		}
	}
	var doc map[string]any
	dec := json.NewDecoder(bytes.NewReader(spec))
	dec.UseNumber()
	if err := dec.Decode(&doc); err != nil {
		return nil, err
	}
	return doc, nil
}

// split turns the first server URL into origin ("https://host", "" for a
// relative URL) and path prefix ("/orders", no trailing slash).
func split(servers any) (string, string) {
	l, _ := servers.([]any)
	if len(l) == 0 {
		return "", ""
	}
	first, _ := l[0].(map[string]any)
	raw, _ := first["url"].(string)
	u, err := url.Parse(raw)
	if err != nil || strings.Contains(raw, "{") {
		return raw, "" // templated: keep as is
	}
	prefix := strings.TrimRight(u.Path, "/")
	u.Path, u.RawPath, u.RawQuery, u.Fragment = "", "", "", ""
	return u.String(), prefix
}

// rewriteRefs prefixes local component references, discriminator mappings and operationIds.
func rewriteRefs(v any, p string) {
	switch t := v.(type) {
	case map[string]any:
		for k, e := range t {
			s, isStr := e.(string)
			switch {
			case isStr && k == "$ref":
				t[k] = prefixRef(s, p)
			case isStr && k == "operationId":
				t[k] = p + s
			default:
				rewriteRefs(e, p)
			}
		}
		if d, ok := t["discriminator"].(map[string]any); ok {
			prefixMapping(d, p)
		}
	case []any:
		for _, e := range t {
			rewriteRefs(e, p)
		}
	}
}

func prefixMapping(discriminator map[string]any, p string) {
	m, _ := discriminator["mapping"].(map[string]any)
	for k, e := range m {
		s, isStr := e.(string)
		switch {
		case !isStr:
		case strings.Contains(s, "/"):
			m[k] = prefixRef(s, p)
		default:
			m[k] = p + s // bare schema name
		}
	}
}

func prefixRef(ref, p string) string {
	rest, ok := strings.CutPrefix(ref, "#/components/")
	if !ok {
		return ref
	}
	typ, name, ok := strings.Cut(rest, "/")
	if !ok {
		return ref
	}
	return "#/components/" + typ + "/" + p + name
}

func renameRequirements(v any, p string) []any {
	reqs, _ := v.([]any)
	out := make([]any, 0, len(reqs))
	for _, r := range reqs {
		m, _ := r.(map[string]any)
		n := make(map[string]any, len(m))
		for k, scopes := range m {
			n[p+k] = scopes
		}
		out = append(out, n)
	}
	return out
}

// mergeParams pushes path-item parameters down to the operation (they would
// otherwise apply to the other services' operations on the same route).
func mergeParams(itemParams, opParams any) []any {
	ops, _ := opParams.([]any)
	out := slices.Clone(ops)
	id := func(p any) string {
		m, _ := p.(map[string]any)
		if r, ok := m["$ref"].(string); ok {
			return r
		}
		return str(m["in"]) + ":" + str(m["name"])
	}
	items, _ := itemParams.([]any)
	for _, ip := range items {
		if !slices.ContainsFunc(ops, func(op any) bool { return id(op) == id(ip) }) {
			out = append(out, ip)
		}
	}
	return out
}

// describe renders a security requirement list for the overview table.
func describe(v any, has bool, schemes map[string]any) string {
	if !has {
		return "none declared"
	}
	reqs, _ := v.([]any)
	if len(reqs) == 0 {
		return "none (public)"
	}
	alts := make([]string, 0, len(reqs))
	for _, r := range reqs {
		m, _ := r.(map[string]any)
		alts = append(alts, describeRequirement(m, schemes))
	}
	return strings.Join(alts, " or ")
}

// describeRequirement renders one alternative: all its schemes are needed together.
func describeRequirement(req, schemes map[string]any) string {
	if len(req) == 0 {
		return "anonymous"
	}
	parts := make([]string, 0, len(req))
	for _, name := range sortedKeys(req) {
		s := name
		sc, _ := schemes[name].(map[string]any)
		kind := str(sc["type"])
		if kind == "http" {
			kind = str(sc["scheme"])
		}
		if kind != "" {
			s += " (" + kind + ")"
		}
		if scopes, _ := req[name].([]any); len(scopes) > 0 {
			names := make([]string, len(scopes))
			for i, scope := range scopes {
				names[i] = str(scope)
			}
			s += ": " + strings.Join(names, ", ")
		}
		parts = append(parts, s)
	}
	return strings.Join(parts, " + ")
}

func str(v any) string {
	if v == nil {
		return ""
	}
	return fmt.Sprint(v)
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}
