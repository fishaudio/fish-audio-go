package fishaudio

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"
)

// fixture is one call of testdata/agents.json, the file the generator writes
// into all three SDKs: what a caller passes, the request that must leave the
// SDK, and what the API answers.
type fixture struct {
	Name       string                     `json:"name"`
	PathParams []string                   `json:"path_params"`
	Arguments  map[string]json.RawMessage `json:"arguments"`
	Request    struct {
		Method string            `json:"method"`
		Path   string            `json:"path"`
		Query  map[string]string `json:"query"`
		JSON   json.RawMessage   `json:"json"`
	} `json:"request"`
	Response struct {
		Status int             `json:"status"`
		Items  string          `json:"items"`
		Body   json.RawMessage `json:"body"`
	} `json:"response"`
}

// TestAgents_Fixtures calls every generated method with the fixture's
// arguments and checks the request on the wire and the decoded answer, so a
// method that puts an argument in the wrong place fails here as it would in
// Python and TypeScript.
func TestAgents_Fixtures(t *testing.T) {
	data, err := os.ReadFile("testdata/agents.json")
	if err != nil {
		t.Fatal(err)
	}
	var fixtures []fixture
	if err := json.Unmarshal(data, &fixtures); err != nil {
		t.Fatal(err)
	}
	for _, f := range fixtures {
		t.Run(f.Name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != f.Request.Method || r.URL.EscapedPath() != f.Request.Path {
					t.Errorf("request %s %s, want %s %s", r.Method, r.URL.EscapedPath(), f.Request.Method, f.Request.Path)
				}
				query := map[string]string{}
				for k, v := range r.URL.Query() {
					query[k] = strings.Join(v, ",")
				}
				if len(query) != 0 || len(f.Request.Query) != 0 {
					if !reflect.DeepEqual(query, f.Request.Query) {
						t.Errorf("query %v, want %v", query, f.Request.Query)
					}
				}
				body, _ := io.ReadAll(r.Body)
				if f.Request.JSON != nil {
					assertSameJSON(t, "body", body, f.Request.JSON)
					if ct := r.Header.Get("Content-Type"); ct != "application/json" {
						t.Errorf("Content-Type %q", ct)
					}
				} else if len(body) != 0 {
					t.Errorf("body %s, want none", body)
				}
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(f.Response.Status)
				_, _ = w.Write(f.Response.Body)
			}))
			defer srv.Close()

			client := NewClient(WithAPIKey("k"), WithBaseURL(srv.URL))
			results := callFixture(t, client, f)
			if errValue := results[len(results)-1]; !errValue.IsNil() {
				t.Fatalf("error: %v", errValue.Interface())
			}
			if len(results) == 1 {
				return
			}
			got := results[0].Interface()
			if f.Response.Items != "" {
				items := reflect.ValueOf(got).Elem().FieldByName("Items")
				var want map[string][]json.RawMessage
				_ = json.Unmarshal(f.Response.Body, &want)
				if items.Len() != len(want[f.Response.Items]) {
					t.Errorf("%d items, want %d", items.Len(), len(want[f.Response.Items]))
				}
			}
			raw := reflect.ValueOf(got).MethodByName("RawJSON").Call(nil)[0].Bytes()
			assertSameJSON(t, "RawJSON", raw, f.Response.Body)
			again, err := json.Marshal(got)
			if err != nil {
				t.Fatal(err)
			}
			if f.Response.Items == "" {
				// Decoded and written again, the answer is what was sent.
				assertSameJSON(t, "decoded and written again", again, f.Response.Body)
			}
		})
	}
}

// callFixture finds the method of client.Agents that f names and calls it.
func callFixture(t *testing.T, client *Client, f fixture) []reflect.Value {
	t.Helper()
	parts := strings.Split(f.Name, ".")
	service := reflect.ValueOf(client.Agents)
	for _, p := range parts[1 : len(parts)-1] {
		service = service.Elem().FieldByName(goFieldName(p))
	}
	m := service.MethodByName(goFieldName(parts[len(parts)-1]))
	if !m.IsValid() {
		t.Fatalf("no method for %s", f.Name)
	}
	args := []reflect.Value{reflect.ValueOf(context.Background())}
	for _, id := range f.PathParams {
		args = append(args, reflect.ValueOf(id))
	}
	if m.Type().NumIn() > len(args)+1 {
		params := reflect.New(m.Type().In(len(args)).Elem())
		fillParams(t, params.Elem(), f.Arguments)
		args = append(args, params)
	}
	return m.Call(args)
}

// fillParams sets each field of v whose json, query or form name is in args.
func fillParams(t *testing.T, v reflect.Value, args map[string]json.RawMessage) {
	t.Helper()
	used := 0
	for i := 0; i < v.NumField(); i++ {
		field := v.Type().Field(i)
		for _, key := range []string{"json", "query", "form"} {
			name := field.Tag.Get(key)
			if arg, ok := args[name]; ok && name != "" {
				if err := json.Unmarshal(arg, v.Field(i).Addr().Interface()); err != nil {
					t.Fatalf("%s: %v", name, err)
				}
				used++
			}
		}
	}
	if used != len(args) {
		t.Fatalf("%d of %d arguments have a field", used, len(args))
	}
}

func goFieldName(snake string) string {
	var b strings.Builder
	for _, w := range strings.Split(snake, "_") {
		switch w {
		case "llm", "sip", "id", "url", "api":
			b.WriteString(strings.ToUpper(w))
		default:
			b.WriteString(strings.ToUpper(w[:1]) + w[1:])
		}
	}
	return b.String()
}

func assertSameJSON(t *testing.T, what string, got, want []byte) {
	t.Helper()
	var g, w any
	if err := json.Unmarshal(got, &g); err != nil {
		t.Fatalf("%s: %v: %s", what, err, got)
	}
	_ = json.Unmarshal(want, &w)
	if !reflect.DeepEqual(g, w) {
		t.Errorf("%s:\n got %s\nwant %s", what, got, want)
	}
}
