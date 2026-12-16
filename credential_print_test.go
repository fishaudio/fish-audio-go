package fishaudio

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log"
	"log/slog"
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"
)

const printKey = "sk-fish-LEAKTEST0123456789"
const callKey = "sk-fish-CALLTEST0123456789"

// Check both forms: fmt can skip a pointer receiver when it prints a value.
func checkPrinting(t *testing.T, ptr any) {
	t.Helper()
	for _, v := range []any{ptr, reflect.ValueOf(ptr).Elem().Interface()} {
		var leaks []string
		check := func(name, got string) {
			for _, key := range []string{printKey, callKey} {
				if strings.Contains(got, key) || strings.Contains(got, fmt.Sprintf("%x", key)) || strings.Contains(got, fmt.Sprintf("%X", key)) {
					leaks = append(leaks, name)
					break
				}
			}
		}
		// Not %p and %w: for a value they are wrong verbs (go vet reports them),
		// and fmt prints the fields of a wrong verb's argument without Format.
		for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%q", "%x", "%X", "%d", "%b", "%o", "%f", "%t", "%c", "%e", "%E", "%g", "%G", "%O", "%U", "%T", "%F"} {
			check(verb, fmt.Sprintf(verb, v))
		}
		check("Sprint", fmt.Sprint(v))
		check("Sprintln", fmt.Sprintln(v))
		if e, ok := v.(error); ok {
			check("Error", e.Error())
		}
		var buf bytes.Buffer
		writer := log.Writer()
		log.SetOutput(&buf)
		log.Print(v)
		log.SetOutput(writer)
		check("log.Print", buf.String())
		for name, h := range map[string]slog.Handler{"text": slog.NewTextHandler(&buf, nil), "json": slog.NewJSONHandler(&buf, nil)} {
			buf.Reset()
			slog.New(h).Info("print", "value", v, slog.Any("any", v))
			check("slog."+name, buf.String())
		}
		if data, err := json.Marshal(v); err == nil {
			check("Marshal", string(data))
		}
		if len(leaks) > 0 {
			t.Errorf("%T shows key with %v", v, leaks)
		}
	}
}

func TestCredentialServices(t *testing.T) {
	t.Setenv("FISH_API_KEY", printKey)
	for name, c := range map[string]*Client{"option": NewClient(WithAPIKey(printKey)), "env": NewClient()} {
		t.Run(name, func(t *testing.T) {
			var walk func(reflect.Value)
			walk = func(v reflect.Value) {
				checkPrinting(t, v.Interface())
				e := v.Elem()
				for i := 0; i < e.NumField(); i++ {
					if f := e.Field(i); e.Type().Field(i).IsExported() && f.Kind() == reflect.Pointer && f.Type().Elem().Kind() == reflect.Struct {
						walk(f)
					}
				}
			}
			walk(reflect.ValueOf(c))
			checkPrinting(t, &struct{ *DuplexService }{c.Duplex})
			checkPrinting(t, &struct{ DuplexService }{*c.Duplex})
		})
	}
}

func TestCredentialOptions(t *testing.T) {
	for _, opt := range []ClientOption{WithAPIKey(printKey), WithBaseURL("https://host/?key=" + printKey), WithTimeout(time.Second), WithHTTPClient(http.DefaultClient), WithMaxRetries(0)} {
		checkPrinting(t, &opt)
	}
	opt := Value(NewClient(WithAPIKey(printKey)))
	checkPrinting(t, &opt)
	for _, v := range []any{DefaultWebSocketOptions(), &RequestOptions{}, &RequestParams{}, &ASRProOptions{}, &DuplexReplyTextOptions{}, &BatchTimeoutError{}} {
		checkPrinting(t, v)
	}
}

func TestCredentialBaseURL(t *testing.T) {
	for _, base := range []string{"https://host/x?api_key=" + printKey, "https://" + printKey + ":pass@host/x?other=value#frag", "https://host/x#" + printKey} {
		c := NewClient(WithAPIKey(printKey), WithBaseURL(base))
		checkPrinting(t, c)
		checkPrinting(t, c.Account)
		if got := fmt.Sprint(c); !strings.Contains(got, `baseURL: "https://host/x"`) {
			t.Errorf("description: %s", got)
		}
	}
}

func TestCredentialEscapedPath(t *testing.T) {
	const key = "sk-demo/0123456789"
	c := NewClient(WithAPIKey(key), WithBaseURL("http://127.0.0.1/"+url.PathEscape(key)))
	if got := fmt.Sprint(c); !strings.Contains(got, "http://127.0.0.1/[redacted]") {
		t.Errorf("client: %s", got)
	}
	for _, path := range []string{"sk-demo%2f0123456789", "%73k-demo%2F0123456789"} {
		c := NewClient(WithAPIKey(key), WithBaseURL("http://127.0.0.1/"+path))
		for _, got := range []string{fmt.Sprint(c), fmt.Sprint(c.Duplex)} {
			if strings.Contains(got, "0123456789") {
				t.Errorf("client %s: %s", path, got)
			}
		}
	}
}

func TestCredentialURLsWithoutKey(t *testing.T) {
	const key = "sk-fish-SECRET0123"
	for _, base := range []string{
		"http:user:OTHERSECRET@127.0.0.1:8080/%73k-fish-SECRET0123",
		"https://user:OTHERSECRET@example.com/%73k-fish-SECRET0123/%zz?token=SIGNED",
	} {
		c := NewClient(WithAPIKey(key), WithBaseURL(base))
		if got := fmt.Sprint(c); strings.Contains(got, "SECRET") {
			t.Errorf("base URL printed a secret: %s", got)
		}
	}
	c := NewClient(WithAPIKey(key), WithBaseURL("https://host/items/%5Bredacted%5D"))
	if got := fmt.Sprint(c); !strings.Contains(got, "/items/%5Bredacted%5D") {
		t.Errorf("path without a key changed: %s", got)
	}
}
