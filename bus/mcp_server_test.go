package bus

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"unsafe"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const mcpListTools = `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`

func mcpCall(tool, arguments string) string {
	return fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":%q,"arguments":%s}}`, tool, arguments)
}

func postMCP(server *Server, token, body string) *httptest.ResponseRecorder {
	request := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(body))
	request.Host = "127.0.0.1:4765"
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "application/json, text/event-stream")
	if token != "" {
		request.Header.Set("Authorization", "Bearer "+token)
	}
	response := httptest.NewRecorder()
	server.ServeHTTP(response, request)
	return response
}

// The SDK asks for the server twice per POST. Both answers must be the one server
// that serveMCP built, and that server must not outlive its request.
func TestMCPRequestUsesTheOneServerBuiltForIt(t *testing.T) {
	agents := setupAgents(t, ":memory:")
	defer agents.runtime.Close()
	server := NewServer(agents.runtime, ServerOptions{})
	sdk := server.mcpHandler
	built := []*mcp.Server{}
	server.mcpHandler = http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		mcpServer, _ := request.Context().Value(mcpServerKey{}).(*mcp.Server)
		require(t, mcpServer != nil, "the request carries no MCP server")
		if len(built) == 0 {
			// Mark the first request's server, so its answer shows which server gave it.
			mcp.AddTool(mcpServer, &mcp.Tool{Name: "marker"}, func(context.Context, *mcp.CallToolRequest, emptyInput) (*mcp.CallToolResult, any, error) {
				return nil, nil, nil
			})
		}
		built = append(built, mcpServer)
		sdk.ServeHTTP(response, request)
	})

	first := postMCP(server, agents.plannerToken, mcpListTools)
	require(t, first.Code == http.StatusOK && strings.Contains(first.Body.String(), `"marker"`), "the SDK used another server: status=%d body=%s", first.Code, first.Body)
	second := postMCP(server, agents.plannerToken, mcpListTools)
	require(t, second.Code == http.StatusOK && !strings.Contains(second.Body.String(), `"marker"`), "a server was reused by a later request: status=%d", second.Code)
	require(t, len(built) == 2 && built[0] != built[1], "want a separate server for each of 2 requests")

	for name, token := range map[string]string{"missing token": "", "unknown token": "not-a-credential"} {
		response := postMCP(server, token, mcpListTools)
		require(t, response.Code == http.StatusUnauthorized, "%s: status=%d body=%s", name, response.Code, response.Body)
	}
	require(t, len(built) == 2, "an unauthenticated request reached the MCP handler")

	// A request that skipped serveMCP has no server and is refused.
	server.mcpHandler = http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		sdk.ServeHTTP(response, request.WithContext(context.WithValue(request.Context(), mcpServerKey{}, nil)))
	})
	response := postMCP(server, agents.plannerToken, mcpListTools)
	require(t, response.Code == http.StatusBadRequest, "a request without a server was served: status=%d body=%s", response.Code, response.Body)
}

func TestMCPSchemaCacheKeepsResponsesIdentical(t *testing.T) {
	agents := setupAgents(t, ":memory:")
	defer agents.runtime.Close()
	cached := NewServer(agents.runtime, ServerOptions{})
	uncached := NewServer(agents.runtime, ServerOptions{})
	uncached.mcpSchemas = nil

	// The second round reads schemas that the first round stored.
	for round := range 2 {
		for name, test := range map[string]struct{ body, want string }{
			"initialize":        {`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"test","version":"1"}}}`, `"serverInfo"`},
			"tools/list":        {mcpListTools, `"inputSchema"`},
			"missing property":  {mcpCall("add_task", `{}`), "validating"},
			"unknown property":  {mcpCall("get_node_status", `{"unknown":true}`), "validating"},
			"wrong type":        {mcpCall("message_peer", `{"peer":1,"message":"hi"}`), "validating"},
			"nested wrong type": {mcpCall("message_peer", `{"peer":"reviewer","message":"hi","context":["text"]}`), "validating"},
			"above the maximum": {mcpCall("check_inbox", `{"limit":101}`), "validating"},
			"embedded struct":   {mcpCall("upload_attachment", `{"dataBase64":""}`), "validating"},
			"unknown tool":      {mcpCall("no_such_tool", `{}`), "no_such_tool"},
		} {
			got, want := postMCP(cached, agents.plannerToken, test.body), postMCP(uncached, agents.plannerToken, test.body)
			require(t, strings.Contains(want.Body.String(), test.want), "%s: the request did not test what it should: %s", name, want.Body)
			if got.Code != want.Code || got.Body.String() != want.Body.String() || !reflect.DeepEqual(got.Header(), want.Header()) {
				t.Errorf("round %d, %s: cached response differs\ncached:   %d %v %s\nuncached: %d %v %s", round, name, got.Code, got.Header(), got.Body, want.Code, want.Header(), want.Body)
			}
		}
	}
}

func TestMCPConcurrentCallersKeepTheirOwnIdentity(t *testing.T) {
	agents := setupAgents(t, ":memory:")
	defer agents.runtime.Close()
	server := NewServer(agents.runtime, ServerOptions{})
	start := make(chan struct{})
	var callers sync.WaitGroup
	for range 8 {
		for token, want := range map[string]string{agents.plannerToken: agents.planner.AgentID, agents.reviewerToken: agents.reviewer.AgentID} {
			callers.Go(func() {
				<-start
				for range 10 {
					response := postMCP(server, token, mcpCall("get_node_status", `{}`))
					var payload struct {
						Result struct {
							StructuredContent NodeStatus `json:"structuredContent"`
						} `json:"result"`
					}
					if err := json.Unmarshal(response.Body.Bytes(), &payload); err != nil {
						t.Errorf("status=%d: %v", response.Code, err)
						return
					}
					if got := payload.Result.StructuredContent.Identity.AgentID; got != want {
						t.Errorf("%s was answered as %q: status=%d body=%s", want, got, response.Code, response.Body)
						return
					}
				}
			})
		}
	}
	close(start)
	callers.Wait()
}

func TestMCPSchemaCacheDoesNotGrowWithRequests(t *testing.T) {
	agents := setupAgents(t, ":memory:")
	defer agents.runtime.Close()
	server := NewServer(agents.runtime, ServerOptions{})
	requests := []string{mcpListTools, mcpCall("get_node_status", `{}`), mcpCall("check_inbox", `{}`)}
	send := func() {
		for _, body := range requests {
			response := postMCP(server, agents.plannerToken, body)
			require(t, response.Code == http.StatusOK, "status=%d body=%s", response.Code, response.Body)
		}
	}
	send()
	want := mcpSchemaCacheEntries(t, server.mcpSchemas)
	require(t, want > 0, "the schema cache is not in use")
	for range 20 {
		send()
	}
	if got := mcpSchemaCacheEntries(t, server.mcpSchemas); got != want {
		t.Fatalf("the schema cache grew from %d to %d entries", want, got)
	}
}

// mcpSchemaCacheEntries counts every entry in the cache. The SDK does not expose a
// count, so this reads the cache's private sync.Map fields.
func mcpSchemaCacheEntries(t *testing.T, cache *mcp.SchemaCache) int {
	t.Helper()
	maps, entries := 0, 0
	value := reflect.ValueOf(cache).Elem()
	for i := range value.NumField() {
		if field := value.Field(i); field.Type() == reflect.TypeFor[sync.Map]() {
			maps++
			(*sync.Map)(unsafe.Pointer(field.UnsafeAddr())).Range(func(any, any) bool { entries++; return true })
		}
	}
	require(t, maps > 0, "mcp.SchemaCache no longer stores its entries in sync.Map fields; update this count")
	return entries
}
