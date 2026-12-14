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
	c := merge(docs)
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

// Route is one row of the overview: an operation under its public route with the security its spec declares.
type Route struct {
	Service string `json:"service"`
	Group   string `json:"group,omitempty"`
	Method  string `json:"method"`
	// Route is the public URL (server origin + path prefix + spec path), or the proxy path without a server-url.
	Route       string `json:"route"`
	Summary     string `json:"summary,omitempty"`
	Description string `json:"description,omitempty"`
	Deprecated  bool   `json:"deprecated,omitempty"`
	// Security as in the overview: "none declared", "none (public)", or the alternatives ("or") of
	// schemes needed together ("+"), each with its type and OAuth scopes, e.g. "oauth (oauth2): read, write".
	Security string `json:"security"`
	// Clash names the path and service that has the same route+method; the route is then not in the document.
	Clash string `json:"clash,omitempty"`
}

// Routes returns every row of the overview (see Combine) and the problems listed under "Not included".
func Routes(docs []Doc) ([]Route, []string) {
	c := merge(docs)
	return c.routes, c.problems
}

func merge(docs []Doc) *combiner {
	c := &combiner{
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
	return c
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
	routes     []Route

	cell       *strings.Replacer // Markdown table cell escaping
	unsafeName *regexp.Regexp    // characters not allowed in component names
	template   *regexp.Regexp    // {param} in a path
}

// service is the state of one doc while it is merged.
type service struct {
	name, group string
	prefix      string
	doc         map[string]any
	schemes     map[string]any // securitySchemes under their original names
	tagNames    []string
	tagDefined  map[string]bool
}

func (c *combiner) add(d Doc) error {
	doc, notes, err := load(d.Spec, c.unsafeName)
	if err != nil {
		return err
	}
	for _, n := range notes {
		c.problems = append(c.problems, d.Name+": "+n)
	}
	s := &service{name: d.Name, group: d.Group, prefix: c.prefix(d.Name), doc: doc, tagDefined: map[string]bool{}}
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
		summary = strings.TrimSpace(summary + " ⚠ only listed here: same route as " + clash)
	}
	row := Route{
		Service: s.name, Group: s.group, Method: strings.ToUpper(method), Route: origin + route,
		Summary: str(op["summary"]), Description: str(op["description"]), Deprecated: op["deprecated"] == true,
		Security: describe(sec, hasSec, s.schemes), Clash: clash,
	}
	c.routes = append(c.routes, row)
	fmt.Fprintf(&c.overview, "| %s | `%s` | %s | %s |\n", row.Method, c.cell.Replace(row.Route),
		c.cell.Replace(summary), c.cell.Replace(row.Security))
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
// problem and returns the path and service it clashes with. Paths that differ only in parameter
// names (/link/{id}, /link/{lid}) are one path to OpenAPI and clash too, whatever the method.
func (c *combiner) claim(route, method, name string) string {
	blank := c.template.ReplaceAllString(route, "{}")
	if first, seen := c.routeKey[blank]; seen && (first != route || c.owner[blank+" "+method] != "") {
		clash := "`" + first + "` in " + cmp.Or(c.owner[blank+" "+method], c.owner[blank])
		c.problems = append(c.problems, fmt.Sprintf("%s %s of %s: same route as %s; listed in its table only",
			strings.ToUpper(method), route, name, clash))
		return clash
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

// load decodes a prepared spec; Swagger 2.0 is converted to OpenAPI 3. It also
// returns notes on what had to be patched to get there.
func load(spec []byte, unsafeName *regexp.Regexp) (map[string]any, []string, error) {
	doc, err := decode(spec)
	if err != nil || doc["swagger"] != "2.0" {
		return doc, nil, err
	}
	notes := safeV2Names(doc, unsafeName)
	if spec, err = json.Marshal(doc); err != nil {
		return nil, nil, err
	}
	var v2 openapi2.T
	if err = json.Unmarshal(spec, &v2); err != nil {
		return nil, nil, fmt.Errorf("reading Swagger 2.0: %w", err)
	}
	v3, err := openapi2conv.ToV3(&v2)
	if err != nil {
		return nil, nil, fmt.Errorf("converting Swagger 2.0: %w", err)
	}
	if spec, err = json.Marshal(v3); err != nil {
		return nil, nil, err
	}
	doc, err = decode(spec)
	return doc, notes, err
}

func decode(spec []byte) (map[string]any, error) {
	var doc map[string]any
	dec := json.NewDecoder(bytes.NewReader(spec))
	dec.UseNumber()
	return doc, dec.Decode(&doc)
}

// safeV2Names renames definitions, parameters and responses whose names the conversion cannot
// resolve as a JSON pointer (generic types like "List[example.com/lib/Item]") and rewrites the
// refs to them. A ref to nothing becomes an empty schema, so it costs only itself, not the service.
func safeV2Names(doc map[string]any, unsafeName *regexp.Regexp) []string {
	targets := map[string]string{} // "definitions/<name as written>" -> "definitions/<safe name>"
	for _, sec := range []string{"definitions", "parameters", "responses"} {
		m, _ := doc[sec].(map[string]any)
		for _, name := range sortedKeys(m) {
			base := unsafeName.ReplaceAllString(name, "_")
			safe := base
			for i := 2; safe != name && m[safe] != nil; i++ {
				safe = fmt.Sprintf("%s%d", base, i)
			}
			m[safe] = m[name]
			if safe != name {
				delete(m, name)
			}
			targets[sec+"/"+name] = sec + "/" + safe
		}
	}
	var notes []string
	seen := map[string]bool{}
	walkRefs(doc, func(owner map[string]any, ref string) {
		if to, known := v2Target(ref, targets); known {
			owner["$ref"] = to
			return
		}
		delete(owner, "$ref")
		if !seen[ref] {
			seen[ref] = true
			notes = append(notes, fmt.Sprintf("$ref %q points nowhere, left empty", ref))
		}
	})
	return notes
}

// v2Target maps a local ref into one of the renamed sections; any other ref is returned as is.
func v2Target(ref string, targets map[string]string) (string, bool) {
	rest, local := strings.CutPrefix(ref, "#/")
	sec, raw, hasName := strings.Cut(rest, "/")
	if !local || !hasName || (sec != "definitions" && sec != "parameters" && sec != "responses") {
		return ref, true
	}
	name := raw
	if u, err := url.PathUnescape(raw); err == nil {
		name = u
	}
	name = strings.NewReplacer("~1", "/", "~0", "~").Replace(name)
	// The name may itself contain "/" (unescaped), or the ref point into the entry: longest match wins.
	for n := name; ; {
		if to, ok := targets[sec+"/"+n]; ok {
			return "#/" + to + name[len(n):], true
		}
		i := strings.LastIndex(n, "/")
		if i < 0 {
			return ref, false
		}
		n = n[:i]
	}
}

func walkRefs(v any, f func(owner map[string]any, ref string)) {
	switch t := v.(type) {
	case map[string]any:
		if ref, ok := t["$ref"].(string); ok {
			f(t, ref)
		}
		for _, e := range t {
			walkRefs(e, f)
		}
	case []any:
		for _, e := range t {
			walkRefs(e, f)
		}
	}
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
