package combine_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/perryprojects/docker-swagger-aggregator/internal/combine"
)

const orders = `{"openapi":"3.0.3","info":{"title":"Orders","version":"1"},
 "servers":[{"url":"https://api.example.com/orders"}],
 "security":[{"bearer":[]}],
 "components":{"securitySchemes":{"bearer":{"type":"http","scheme":"bearer"}},
  "schemas":{"Item":{"type":"object"},"Pet":{"oneOf":[{"$ref":"#/components/schemas/Item"}],"discriminator":{"propertyName":"t","mapping":{"i":"Item"}}}}},
 "paths":{
  "/items/{id}":{"parameters":[{"name":"id","in":"path","required":true,"schema":{"type":"string"}}],
   "get":{"operationId":"getItem","tags":["items"],"responses":{"200":{"description":"ok","content":{"application/json":{"schema":{"$ref":"#/components/schemas/Item"}}}}}}},
  "/health":{"get":{"security":[],"responses":{"200":{"description":"ok"}}}}}}`

// Swagger 2.0 behind the same-origin proxy, with its own Item and OAuth scopes.
const inventory = `{"swagger":"2.0","info":{"title":"Inventory","version":"2"},"basePath":"/api/proxy/abc",
 "securityDefinitions":{"oauth":{"type":"oauth2","flow":"implicit","authorizationUrl":"https://auth/x","scopes":{"read":"r"}}},
 "definitions":{"Item":{"type":"object"}},
 "paths":{"/health":{"get":{"description":"Liveness","deprecated":true,"security":[{"oauth":["read"]}],"responses":{"200":{"description":"ok","schema":{"$ref":"#/definitions/Item"}}}}}}}`

// Same path as orders on another host: OpenAPI paths carry no host, so it must not
// overwrite orders, and still shows up in the overview table with its real URL.
const clash = `{"openapi":"3.1.0","info":{"title":"Clash","version":"1"},"servers":[{"url":"https://other.example.com/orders"}],
 "paths":{"/items/{itemId}":{"get":{"summary":"Read","security":[{"key":[]}],"responses":{"200":{"description":"ok"}}}}}}`

func TestCombine(t *testing.T) {
	t.Parallel()
	out, err := combine.Combine([]combine.Doc{
		{Name: "orders", Group: "shop", Spec: []byte(orders)},
		{Name: "inventory", Spec: []byte(inventory)},
		{Name: "clash", Spec: []byte(clash)},
		{Name: "broken", Spec: []byte(`{"swagger":"2.0","paths":7}`)},
	})
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err = json.Unmarshal(out, &doc); err != nil {
		t.Fatal(err)
	}
	get := func(path ...string) any {
		var v any = doc
		for _, p := range path {
			m, _ := v.(map[string]any)
			v = m[p]
		}
		return v
	}
	js := func(v any) string { b, _ := json.Marshal(v); return string(b) }
	expect := func(what string, got any, want string) {
		t.Helper()
		if s := js(got); s != want {
			t.Errorf("%s:\n got %s\nwant %s", what, s, want)
		}
	}

	// PathPrefix becomes part of the route; the server keeps only the origin.
	op := get("paths", "/orders/items/{id}", "get")
	expect(
		"servers",
		get("paths", "/orders/items/{id}", "get", "servers"),
		`[{"description":"orders","url":"https://api.example.com"}]`,
	)
	expect(
		"path params pushed down",
		op.(map[string]any)["parameters"],
		`[{"in":"path","name":"id","required":true,"schema":{"type":"string"}}]`,
	)
	expect(
		"top-level security inherited and renamed",
		get("paths", "/orders/items/{id}", "get", "security"),
		`[{"orders_bearer":[]}]`,
	)
	expect("explicit public kept", get("paths", "/orders/health", "get", "security"), `[]`)
	expect(
		"ref",
		get("paths", "/orders/items/{id}", "get", "responses", "200", "content", "application/json", "schema", "$ref"),
		`"#/components/schemas/orders_Item"`,
	)
	expect("operationId", get("paths", "/orders/items/{id}", "get", "operationId"), `"orders_getItem"`)
	expect("tags", get("paths", "/orders/items/{id}", "get", "tags"), `["orders › items"]`)
	expect(
		"discriminator",
		get("components", "schemas", "orders_Pet", "discriminator", "mapping"),
		`{"i":"orders_Item"}`,
	)

	// Swagger 2.0: converted, relative proxy route, its own Item and scheme.
	expect(
		"v2 server",
		get("paths", "/api/proxy/abc/health", "get", "servers"),
		`[{"description":"inventory","url":"/"}]`,
	)
	expect("v2 security", get("paths", "/api/proxy/abc/health", "get", "security"), `[{"inventory_oauth":["read"]}]`)
	expect(
		"v2 ref",
		get(
			"paths",
			"/api/proxy/abc/health",
			"get",
			"responses",
			"200",
			"content",
			"application/json",
			"schema",
			"$ref",
		),
		`"#/components/schemas/inventory_Item"`,
	)
	if get("components", "securitySchemes", "inventory_oauth") == nil ||
		get("components", "schemas", "inventory_Item") == nil {
		t.Error("inventory components missing")
	}
	expect(
		"tag groups",
		doc["x-tagGroups"],
		`[{"name":"shop / orders","tags":["orders › orders","orders › items"]},{"name":"inventory","tags":["inventory › inventory"]}]`,
	)

	if _, has := get("paths").(map[string]any)["/orders/items/{itemId}"]; has {
		t.Error("clashing route was added")
	}
	desc := get("info", "description").(string) //nolint:forcetypeassert // test
	for _, want := range []string{
		"GET /orders/items/{itemId} of clash: same route as `/orders/items/{id}` in orders; listed in its table only",
		"| GET | `https://other.example.com/orders/items/{itemId}` | Read ⚠ only listed here: same route as `/orders/items/{id}` in orders | key |",
		"broken: left out",
		"| GET | `https://api.example.com/orders/items/{id}` |  | bearer (bearer) |",
		"| GET | `https://api.example.com/orders/health` |  | none (public) |",
		"| GET | `/api/proxy/abc/health` |  | oauth (oauth2): read |",
	} {
		if !strings.Contains(desc, want) {
			t.Errorf("overview lacks %q:\n%s", want, desc)
		}
	}
}

// Generic Go types as swag names them: "/" and "[" in definition names break the
// JSON-pointer resolution of the Swagger 2.0 conversion. A ref to nothing must not
// cost the whole service either.
func TestCombineOddSwaggerNames(t *testing.T) {
	t.Parallel()
	spec := `{"swagger":"2.0","info":{"title":"Odd","version":"1"},"basePath":"/odd",
	 "definitions":{"List[x.com/lib/Item]":{"type":"array","items":{"$ref":"#/definitions/Item"}},"Item":{"type":"object"},
	  "Box":{"type":"object","properties":{"in":{"$ref":"#/definitions/List%5Bx.com%2Flib%2FItem%5D"}}}},
	 "paths":{"/list":{"get":{"responses":{"200":{"description":"ok","schema":{"$ref":"#/definitions/List[x.com/lib/Item]"}}}}},
	  "/box":{"get":{"responses":{"200":{"description":"ok","schema":{"$ref":"#/definitions/Box"}},
	   "404":{"description":"gone","schema":{"$ref":"#/definitions/"}}}}}}}`
	out, err := combine.Combine([]combine.Doc{{Name: "odd", Spec: []byte(spec)}})
	if err != nil {
		t.Fatal(err)
	}
	s := string(out)
	for _, want := range []string{
		`"/odd/list":`,
		`"/odd/box":`,
		`"$ref":"#/components/schemas/odd_List_x.com_lib_Item_"`,
		`"odd_List_x.com_lib_Item_":{`,
		`odd: $ref \"#/definitions/\" points nowhere, left empty`,
	} {
		if !strings.Contains(s, want) {
			t.Errorf("output lacks %s:\n%s", want, s)
		}
	}
	if strings.Contains(s, "left out") {
		t.Errorf("service left out:\n%s", s)
	}
}

// Routes are the overview rows as data (for the MCP tool list_routes).
func TestRoutes(t *testing.T) {
	t.Parallel()
	routes, problems := combine.Routes([]combine.Doc{
		{Name: "orders", Group: "shop", Spec: []byte(orders)},
		{Name: "inventory", Spec: []byte(inventory)},
		{Name: "clash", Spec: []byte(clash)},
	})
	got := make([]string, 0, len(routes))
	for _, r := range routes {
		got = append(got, strings.Join([]string{r.Group, r.Service, r.Method, r.Route, r.Security, r.Clash}, "|"))
	}
	want := []string{
		"shop|orders|GET|https://api.example.com/orders/health|none (public)|",
		"shop|orders|GET|https://api.example.com/orders/items/{id}|bearer (bearer)|",
		"|inventory|GET|/api/proxy/abc/health|oauth (oauth2): read|",
		"|clash|GET|https://other.example.com/orders/items/{itemId}|key|`/orders/items/{id}` in orders",
	}
	if r := routes[2]; r.Description != "Liveness" || !r.Deprecated {
		t.Errorf("inventory health: description %q, deprecated %v", r.Description, r.Deprecated)
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("routes:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if len(problems) != 1 {
		t.Errorf("problems: %q", problems)
	}
}
