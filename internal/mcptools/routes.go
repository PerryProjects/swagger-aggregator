package mcptools

import (
	"cmp"
	"context"
	"slices"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/perryprojects/docker-swagger-aggregator/internal/combine"
)

type routesIn struct {
	Service string `json:"service,omitempty" jsonschema:"only the routes of this service (name as in list_services); default all"`
}

type routesOut struct {
	Routes []combine.Route `json:"routes"`
	// Problems are what the "All APIs" document lists under "Not included".
	Problems    []string `json:"problems,omitempty"    jsonschema:"specs left out, broken refs and route clashes"`
	Unavailable []string `json:"unavailable,omitempty" jsonschema:"services without a readable spec (no spec yet, or an error)"`
}

// listRoutes merges all specs as the "All APIs" document does (so clashes between services show up
// even with a service filter) and returns its overview rows.
func (h *handlers) listRoutes(
	ctx context.Context,
	_ *mcp.CallToolRequest,
	in routesIn,
) (*mcp.CallToolResult, routesOut, error) {
	svcs, err := h.b.Services(ctx)
	if err != nil {
		return nil, routesOut{}, err
	}
	if in.Service != "" && !slices.ContainsFunc(svcs, func(s Service) bool { return s.Name == in.Service }) {
		return nil, routesOut{}, toolError(in.Service, ErrUnknown)
	}
	slices.SortFunc(svcs, func(a, b Service) int { // the order of the UI and the "All APIs" document
		return cmp.Or(strings.Compare(a.Group, b.Group), cmp.Compare(a.Order, b.Order), strings.Compare(a.Name, b.Name))
	})
	specs := make([][]byte, len(svcs))
	forEach(svcs, func(i int, s Service) {
		specs[i], _ = h.b.Spec(ctx, s.Name) // nil: listed as unavailable below
	})
	out := routesOut{Routes: []combine.Route{}}
	docs := make([]combine.Doc, 0, len(svcs))
	for i, s := range svcs {
		if specs[i] == nil {
			out.Unavailable = append(out.Unavailable, s.Name)
			continue
		}
		docs = append(docs, combine.Doc{Name: s.Name, Group: s.Group, Spec: specs[i]})
	}
	routes, problems := combine.Routes(docs)
	for _, r := range routes {
		if in.Service == "" || r.Service == in.Service {
			out.Routes = append(out.Routes, r)
		}
	}
	for _, p := range problems { // "<service>: …" or "<METHOD> <route> of <service>: …"
		if in.Service == "" || strings.HasPrefix(p, in.Service+":") || strings.Contains(p, " of "+in.Service+":") {
			out.Problems = append(out.Problems, p)
		}
	}
	return nil, out, nil
}
