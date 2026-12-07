package tools

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/andre0xFF/zimaos-mcp/internal/zimaos"
)

// ComposeMode controls whether and how the installed-app compose resource is served.
type ComposeMode int

const (
	// ComposeOff does not register the installed compose resource. It is the zero value.
	ComposeOff ComposeMode = iota
	// ComposeRedacted serves the compose with secret values replaced by "<redacted>".
	ComposeRedacted
	// ComposeFull serves the compose as ZimaOS stores it, secrets included.
	ComposeFull
)

func (m ComposeMode) String() string {
	switch m {
	case ComposeRedacted:
		return "redacted"
	case ComposeFull:
		return "full"
	default:
		return "off"
	}
}

// ParseComposeMode maps a ZIMAOS_COMPOSE value to a mode. ok is false for an
// unknown value, which maps to ComposeOff (fail closed).
func ParseComposeMode(s string) (mode ComposeMode, ok bool) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "", "off":
		return ComposeOff, true
	case "redacted":
		return ComposeRedacted, true
	case "full":
		return ComposeFull, true
	}
	return ComposeOff, false
}

const (
	// InstalledComposeTemplate and StoreComposeTemplate are the resource URI templates.
	InstalledComposeTemplate = "zimaos://apps/{name}/compose"
	StoreComposeTemplate     = "zimaos://store/apps/{store_app_id}/compose"

	installedComposePrefix = "zimaos://apps/"
	storeComposePrefix     = "zimaos://store/apps/"
	composeSuffix          = "/compose"

	composeMIME     = "application/yaml"
	composeMaxBytes = 64 << 10
)

// uriParam extracts the single path segment between prefix and suffix.
func uriParam(uri, prefix, suffix string) (string, bool) {
	rest, ok := strings.CutPrefix(uri, prefix)
	if !ok {
		return "", false
	}
	return strings.CutSuffix(rest, suffix)
}

func fetchCompose(ctx context.Context, c *zimaos.Client, uri, path string, transform func([]byte) ([]byte, error)) (*mcp.ReadResourceResult, error) {
	raw, err := c.Do(ctx, http.MethodGet, path, nil, "", composeMIME)
	if err != nil {
		var se *zimaos.StatusError
		if errors.As(err, &se) && se.Code == http.StatusNotFound {
			return nil, mcp.ResourceNotFoundError(uri)
		}
		return nil, err
	}
	if transform != nil {
		if raw, err = transform(raw); err != nil {
			return nil, err
		}
	}
	if len(raw) > composeMaxBytes {
		return nil, fmt.Errorf("compose is %d bytes, limit %d", len(raw), composeMaxBytes)
	}
	return &mcp.ReadResourceResult{Contents: []*mcp.ResourceContents{{URI: uri, MIMEType: composeMIME, Text: string(raw)}}}, nil
}

func addComposeResources(s *mcp.Server, c *zimaos.Client, mode ComposeMode) {
	s.AddResourceTemplate(&mcp.ResourceTemplate{
		Name:        "store-app-compose",
		Description: "Docker compose YAML of an app in the ZimaOS app store, as published. Find ids with zimaos_store_apps.",
		MIMEType:    composeMIME,
		URITemplate: StoreComposeTemplate,
	}, func(ctx context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
		uri := req.Params.URI
		escaped, ok := uriParam(uri, storeComposePrefix, composeSuffix)
		id, err := url.PathUnescape(escaped)
		if !ok || err != nil || id == "" {
			return nil, fmt.Errorf("invalid store compose URI %q: expected %s with a non-empty store_app_id", uri, StoreComposeTemplate)
		}
		return fetchCompose(ctx, c, uri, pathStoreCompose(id), nil)
	})
	if mode == ComposeOff {
		return
	}
	desc := "Docker compose YAML of an installed app: images, ports, volumes, env var names and networks. zimaos_apps lists the installed app names."
	var transform func([]byte) ([]byte, error)
	if mode == ComposeRedacted {
		desc += " Secret values are redacted as <redacted>: do not post this compose back with zimaos_app_install_compose."
		transform = redactCompose
	}
	s.AddResourceTemplate(&mcp.ResourceTemplate{
		Name:        "installed-app-compose",
		Description: desc,
		MIMEType:    composeMIME,
		URITemplate: InstalledComposeTemplate,
	}, func(ctx context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
		uri := req.Params.URI
		name, ok := uriParam(uri, installedComposePrefix, composeSuffix)
		if !ok {
			return nil, fmt.Errorf("invalid compose URI %q: expected %s", uri, InstalledComposeTemplate)
		}
		if err := validName(name); err != nil {
			return nil, err
		}
		return fetchCompose(ctx, c, uri, pathComposeApp(name), transform)
	})
}
