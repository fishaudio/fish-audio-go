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
	PathParams []json.RawMessage          `json:"path_params"`
	Arguments  map[string]json.RawMessage `json:"arguments"`
	Request    struct {
		Method string            `json:"method"`
		Path   string            `json:"path"`
		Query  map[string]string `json:"query"`
		JSON   json.RawMessage   `json:"json"`
		Form   map[string]string `json:"form"`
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
			var text string
			isText := len(f.Response.Body) > 0 && f.Response.Body[0] == '"'
			if isText {
				if err := json.Unmarshal(f.Response.Body, &text); err != nil {
					t.Fatal(err)
				}
			}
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
				if f.Request.Form != nil {
					checkForm(t, r, f.Request.Form)
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(f.Response.Status)
					_, _ = w.Write(f.Response.Body)
					return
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
				if isText {
					w.Header().Set("Content-Type", "text/csv")
					w.WriteHeader(f.Response.Status)
					_, _ = io.WriteString(w, text)
					return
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
			if isText {
				if got != text {
					t.Errorf("body %q, want %q", got, text)
				}
				return
			}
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
	name := goFieldName(parts[len(parts)-1])
	m := service.MethodByName(name)
	// A method that gained parameters after its release keeps its signature,
	// and one named WithParams takes them.
	if withParams := service.MethodByName(name + "WithParams"); withParams.IsValid() {
		m = withParams
	}
	if !m.IsValid() {
		t.Fatalf("no method for %s", f.Name)
	}
	args := []reflect.Value{reflect.ValueOf(context.Background())}
	for _, raw := range f.PathParams {
		id := reflect.New(m.Type().In(len(args)))
		if err := json.Unmarshal(raw, id.Interface()); err != nil {
			t.Fatalf("path parameter %s: %v", raw, err)
		}
		args = append(args, id.Elem())
	}
	if m.Type().NumIn() > len(args)+1 {
		in := m.Type().In(len(args))
		if in.Kind() == reflect.Interface {
			args = append(args, variant(t, in, f.Arguments))
		} else {
			params := reflect.New(in.Elem())
			fillParams(t, params.Elem(), f.Arguments)
			args = append(args, params)
		}
	}
	return m.Call(args)
}

// variants are the members of each body with variants; the fixtures use the
// first.
var variants = map[reflect.Type][]reflect.Type{
	reflect.TypeOf((*PhoneNumbersCreateParams)(nil)).Elem(): {
		reflect.TypeOf(PhoneNumberPurchasePayload{}), reflect.TypeOf(SIPNumberImportPayload{}),
	},
}

func variant(t *testing.T, in reflect.Type, args map[string]json.RawMessage) reflect.Value {
	t.Helper()
	members, ok := variants[in]
	if !ok {
		t.Fatalf("no variants listed for %s", in)
	}
	params := reflect.New(members[0])
	fillParams(t, params.Elem(), args)
	return params
}

// checkForm checks a multipart/form-data request against the fixture's
// fields; a file's fixture value is its content.
func checkForm(t *testing.T, r *http.Request, want map[string]string) {
	t.Helper()
	if err := r.ParseMultipartForm(1 << 20); err != nil {
		t.Fatalf("form: %v", err)
	}
	got := map[string]string{}
	for k, v := range r.MultipartForm.Value {
		got[k] = strings.Join(v, ",")
	}
	for k, files := range r.MultipartForm.File {
		if _, alsoText := got[k]; alsoText || len(files) != 1 {
			t.Errorf("%s: %d files and text %v, want one file", k, len(files), alsoText)
		}
		f, _ := files[0].Open()
		data, _ := io.ReadAll(f)
		got[k] = string(data)
		if files[0].Filename != k+".txt" || files[0].Header.Get("Content-Type") != "text/plain" {
			t.Errorf("file %s: name %q, type %q", k, files[0].Filename, files[0].Header.Get("Content-Type"))
		}
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("form %v, want %v", got, want)
	}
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
				if key == "form" && isFileField(field.Type) {
					var text string
					_ = json.Unmarshal(arg, &text)
					file := reflect.ValueOf(File{Name: name + ".txt", Content: strings.NewReader(text)})
					if field.Type == fileType {
						v.Field(i).Set(file)
					} else {
						v.Field(i).Set(reflect.ValueOf(Value(file.Interface().(File))))
					}
					used++
					continue
				}
				if err := json.Unmarshal(arg, v.Field(i).Addr().Interface()); err != nil {
					t.Fatalf("%s: %v", name, err)
				}
				// An Opt takes a value of another type as absent: here that is
				// a generated field of the wrong type.
				if o, ok := v.Field(i).Interface().(optional); ok && o.absent() && string(arg) != "null" {
					t.Fatalf("%s: %s does not fit %s", name, arg, field.Type)
				}
				used++
			}
		}
	}
	if used != len(args) {
		t.Fatalf("%d of %d arguments have a field", used, len(args))
	}
}

func isFileField(t reflect.Type) bool {
	return t == fileType || t == reflect.TypeOf(Opt[File]{})
}

func goFieldName(snake string) string {
	var b strings.Builder
	for _, w := range strings.Split(snake, "_") {
		switch w {
		case "llm", "sip", "id", "url", "api":
			b.WriteString(strings.ToUpper(w))
		case "whatsapp":
			b.WriteString("WhatsApp")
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
