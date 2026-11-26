// Command preview-e2e drives a built link-previews plugin the way the host
// does: it starts the binary over go-plugin, sends it settings, and calls the
// routes. It exists so the plugin can be exercised end to end — including
// against the live TMDB API — without a running Silo.
//
//	go run ./tools/preview-e2e -plugin ./plugin -item movie-tmdb-1340206 \
//	    -read-token "$TMDB_READ_TOKEN"
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/hashicorp/go-plugin"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/types/known/structpb"

	pluginv1 "github.com/Silo-Server/silo-plugin-sdk/pkg/pluginproto/silo/plugin/v1"
	sdkruntime "github.com/Silo-Server/silo-plugin-sdk/pkg/pluginsdk/runtime"
)

// connPlugin hands back the raw gRPC connection, so this tool can build any of
// the SDK's clients from it.
type connPlugin struct {
	plugin.NetRPCUnsupportedPlugin
}

func (p *connPlugin) GRPCClient(_ context.Context, _ *plugin.GRPCBroker, conn *grpc.ClientConn) (any, error) {
	return conn, nil
}

func (p *connPlugin) GRPCServer(*plugin.GRPCBroker, *grpc.Server) error {
	return fmt.Errorf("preview-e2e is a client only")
}

func main() {
	path := flag.String("plugin", "./plugin", "path to the built plugin binary")
	item := flag.String("item", "movie-tmdb-1340206", "content id to preview")
	apiKey := flag.String("api-key", "", "TMDB v3 API key")
	readToken := flag.String("read-token", "", "TMDB v4 read access token")
	language := flag.String("language", "en-US", "metadata language")
	siteName := flag.String("site-name", "Silo", "site name in the card")
	flag.Parse()

	client := plugin.NewClient(&plugin.ClientConfig{
		HandshakeConfig:  sdkruntime.HandshakeConfig(),
		Plugins:          plugin.PluginSet{sdkruntime.PluginSetName: &connPlugin{}},
		Cmd:              exec.Command(*path),
		AllowedProtocols: []plugin.Protocol{plugin.ProtocolGRPC},
	})
	defer client.Kill()

	rpcClient, err := client.Client()
	if err != nil {
		fail("start plugin: %v", err)
	}
	raw, err := rpcClient.Dispense(sdkruntime.PluginSetName)
	if err != nil {
		fail("dispense: %v", err)
	}
	conn, ok := raw.(*grpc.ClientConn)
	if !ok {
		fail("unexpected connection type %T", raw)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	// 1. The manifest the host reads at install time.
	manifest, err := pluginv1.NewRuntimeClient(conn).GetManifest(ctx, &pluginv1.GetManifestRequest{})
	if err != nil {
		fail("get manifest: %v", err)
	}
	fmt.Printf("manifest: %s v%s, %d routes, %d config entries\n",
		manifest.GetManifest().GetPluginId(),
		manifest.GetManifest().GetVersion(),
		len(manifest.GetManifest().GetHttpRoutes()),
		len(manifest.GetManifest().GetGlobalConfigSchema()))
	for _, route := range manifest.GetManifest().GetHttpRoutes() {
		fmt.Printf("  %s %s (%s) navigable=%v\n", route.GetMethod(), route.GetPath(), route.GetAccess(), route.GetNavigable())
	}

	// 2. Settings, exactly as the host sends them.
	entries := []*pluginv1.ConfigEntry{
		entry("tmdb", map[string]any{
			"api_key":    *apiKey,
			"read_token": *readToken,
			"language":   *language,
		}),
		entry("previews", map[string]any{
			"site_name":               *siteName,
			"prefer_backdrop":         true,
			"require_library_item":    false,
			"cache_ttl_seconds":       float64(3600),
			"max_requests_per_second": float64(5),
		}),
	}
	if _, err := pluginv1.NewRuntimeClient(conn).Configure(ctx, &pluginv1.ConfigureRequest{Config: entries}); err != nil {
		fail("configure: %v", err)
	}

	// 3. The admin's "test configuration" button.
	check, err := pluginv1.NewConfigurationChecksClient(conn).TestConfiguration(ctx, &pluginv1.TestConfigurationRequest{Config: entries})
	if err != nil {
		fail("test configuration: %v", err)
	}
	fmt.Printf("configuration check: ok=%v %s\n", check.GetOk(), check.GetMessage())

	// 4. The public preview routes, as a crawler would call them, plus the
	// member-only lookup the picker uses.
	routes := pluginv1.NewHttpRoutesClient(conn)
	calls := []struct{ path, item string }{
		{path: "/p/" + *item},
		{path: "/p/site"},
		{path: "/api/card", item: *item},
	}
	for _, call := range calls {
		req := &pluginv1.HandleHTTPRequest{Method: "GET", Path: call.path}
		if call.item != "" {
			req.Query = structOf(map[string]any{"item": call.item})
		}
		resp, err := routes.Handle(ctx, req)
		if err != nil {
			fail("%s: %v", call.path, err)
		}
		fmt.Printf("\n=== GET %s -> %d ===\n", call.path, resp.GetStatusCode())
		for key, value := range resp.GetHeaders() {
			fmt.Printf("  %s: %s\n", key, value)
		}
		fmt.Println(strings.TrimSpace(string(resp.GetBody())))
	}

	// 5. The logo a chat client fetches for the server's own card. Only the
	// status and size are printed: the body is a PNG.
	logo, err := routes.Handle(ctx, &pluginv1.HandleHTTPRequest{Method: "GET", Path: "/assets/site.png"})
	if err != nil {
		fail("/assets/site.png: %v", err)
	}
	fmt.Printf("\n=== GET /assets/site.png -> %d (%s, %d bytes) ===\n",
		logo.GetStatusCode(), logo.GetHeaders()["Content-Type"], len(logo.GetBody()))
}

func entry(key string, values map[string]any) *pluginv1.ConfigEntry {
	return &pluginv1.ConfigEntry{Key: key, Value: structOf(values)}
}

func structOf(values map[string]any) *structpb.Struct {
	payload, err := structpb.NewStruct(values)
	if err != nil {
		fail("build struct: %v", err)
	}
	return payload
}

func fail(format string, args ...any) {
	fmt.Fprintf(os.Stderr, format+"\n", args...)
	os.Exit(1)
}
