package fishaudio

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestRequest(t *testing.T) {
	ctx := context.Background()
	audio := func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "audio/mpeg")
		_, _ = io.WriteString(w, "ID3\x00\xff")
	}
	rec, client := newRecorder(t, reply(503, `{}`, "Retry-After", "0"), audio)
	resp, err := client.Request(ctx, "get", "/v1/new/audio", &RequestParams{Query: map[string]any{
		"ids": []string{"a", "b"}, "n": 2, "gone": Null[string](), "unset": nil,
	}})
	if err != nil || string(resp.Body) != "ID3\x00\xff" || resp.StatusCode != 200 || rec.n() != 2 {
		t.Fatalf("resp %+v err %v after %d requests", resp, err, rec.n())
	}
	if q := rec.get()[1].query; q != "ids=a&ids=b&n=2" {
		t.Errorf("query %q", q)
	}

	// Any other method is sent once; the body is JSON with the extra fields.
	rec, client = newRecorder(t, reply(503, `{}`), reply(200, `{"ok":true}`))
	_, err = client.Request(ctx, "POST", "/v1/new", &RequestParams{Body: map[string]any{"a": 1}},
		RequestOptions{AdditionalBodyParams: map[string]any{"b": 2}})
	var server *ServerError
	if !errors.As(err, &server) || rec.n() != 1 || rec.get()[0].body != `{"a":1,"b":2}` {
		t.Fatalf("err %v after %d requests, body %q", err, rec.n(), rec.get()[0].body)
	}

	rec, client = newRecorder(t, reply(200, `{"ok":true}`))
	resp, err = client.Request(ctx, "POST", "/v1/upload", &RequestParams{Form: map[string]any{
		"file": File{Name: "faq.md", Content: strings.NewReader("# FAQ")}, "name": "faq",
	}})
	var ok struct{ OK bool }
	if err != nil || resp.JSON(&ok) != nil || !ok.OK {
		t.Fatalf("resp %+v err %v", resp, err)
	}
	if b := rec.get()[0].body; !strings.Contains(b, "Content-Type: text/markdown") || !strings.Contains(b, "# FAQ") ||
		!strings.Contains(b, `name="name"`) {
		t.Errorf("form %q", b)
	}

	for _, bad := range []struct {
		method, path string
		params       *RequestParams
	}{
		{"GET", "https://elsewhere.example/x", nil},
		{"GET", "//elsewhere.example/x", nil},
		{"GET", "/v1/x?page=2", nil},
		{"GET", "/v1/x", &RequestParams{Body: 1}},
		{"POST", "/v1/x", &RequestParams{Body: 1, Form: map[string]any{}}},
	} {
		if _, err := client.Request(ctx, bad.method, bad.path, bad.params); err == nil {
			t.Errorf("%s %s %+v: no error", bad.method, bad.path, bad.params)
		}
	}
}

// An update with no fields still sends a form, empty; a file needs a name
// and content, and a text file is not sent as binary.
func TestAgents_Forms(t *testing.T) {
	ctx := context.Background()
	rec, client := newRecorder(t, reply(200, `{"source_id":"s1"}`))
	if _, err := client.Agents.Knowledge.Sources.Update(ctx, "s1", nil); err != nil {
		t.Fatal(err)
	}
	if ct := rec.get()[0].header.Get("Content-Type"); !strings.HasPrefix(ct, "multipart/form-data; boundary=") {
		t.Errorf("Content-Type %q", ct)
	}
	for _, f := range []File{{Content: strings.NewReader("x")}, {Name: "a.txt"}} {
		_, err := client.Agents.Knowledge.Sources.Create(ctx, &KnowledgeSourcesCreateParams{Source: Value(f)})
		if err == nil || rec.n() != 1 {
			t.Errorf("%+v: err %v after %d requests", f, err, rec.n())
		}
	}
	for name, want := range map[string]string{"a.MD": "text/markdown", "b.text": "text/plain", "c.pdf": "application/pdf", "d.mp3": "audio/mpeg", "e.unknown-ext": "application/octet-stream",
		"f.WAV": "audio/wav", "g.ogg": "audio/ogg", "h.m4a": "audio/mp4"} {
		if got := (File{Name: name}).contentType(); got != want {
			t.Errorf("%s: %s, want %s", name, got, want)
		}
	}
}
