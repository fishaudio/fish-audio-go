package fishaudio

import (
	"bytes"
	"cmp"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/textproto"
	"path"
	"reflect"
	"sort"
	"strings"
)

// File is a file sent to the Agent API, such as a knowledge source or a
// background sound:
//
//	f, err := os.Open("faq.md")
//	…
//	source, err := client.Agents.Knowledge.Sources.Create(ctx, &fishaudio.KnowledgeSourcesCreateParams{
//		Source: fishaudio.File{Name: "faq.md", Content: f},
//	})
//
// The SDK reads Content to the end before it sends the request, and does not
// close it.
type File struct {
	// Name is the file name the API sees, such as "faq.md".
	Name string
	// Content is the file's bytes.
	Content io.Reader
	// ContentType is the file's media type. When it is empty, a name ending
	// in .md or .markdown is sent as text/markdown, .txt or .text as
	// text/plain (the API refuses a text file sent as binary), .mp3, .wav,
	// .ogg and .m4a as audio, any other the type the system knows for its
	// extension, and the rest as application/octet-stream.
	ContentType string
}

func (f File) contentType() string {
	if f.ContentType != "" {
		return f.ContentType
	}
	switch strings.ToLower(path.Ext(f.Name)) {
	case ".md", ".markdown":
		return "text/markdown"
	case ".txt", ".text":
		return "text/plain"
	case ".mp3":
		return "audio/mpeg"
	case ".wav":
		return "audio/wav"
	case ".ogg":
		return "audio/ogg"
	case ".m4a":
		return "audio/mp4"
	}
	if t := mime.TypeByExtension(path.Ext(f.Name)); t != "" {
		return t
	}
	return "application/octet-stream"
}

var fileType = reflect.TypeOf(File{})

// quoteEscaper is mime/multipart's own, for a quoted header parameter.
var quoteEscaper = strings.NewReplacer("\\", "\\\\", `"`, "\\\"")

// buildForm writes the fields of params tagged form, then Client.Request's
// form and the extra body fields, as multipart/form-data. An extra field
// replaces the field of the same name. Absent and null fields are left out;
// with no fields at all, the form is still sent, empty.
//
// It reads each file whole before the request is sent, so a Content that
// blocks blocks the call.
func buildForm(op *operation, extra map[string]any) ([]byte, string, error) {
	if op.only != nil {
		if err := checkOnly(op); err != nil {
			return nil, "", err
		}
	}
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	params := op.params
	if v := reflect.ValueOf(params); v.Kind() == reflect.Pointer && v.IsNil() {
		// nil params are empty params: a required file is still missing.
		params = reflect.New(v.Type().Elem()).Interface()
	}
	err := eachField(params, "form", func(name string, v reflect.Value) error {
		if _, replaced := extra[name]; replaced {
			return nil
		}
		if _, ok := v.Interface().(optional); ok {
			value, ok := optGet(v)
			if !ok {
				return nil
			}
			v = value
		}
		if f := fileOf(v.Interface()); f != nil {
			return writeFile(w, name, *f)
		}
		for _, s := range queryValues(v) {
			if err := w.WriteField(name, s); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, "", err
	}
	if len(op.form) > 0 {
		merged := make(map[string]any, len(op.form)+len(extra))
		for k, v := range op.form {
			merged[k] = v
		}
		for k, v := range extra {
			merged[k] = v
		}
		extra = merged
	}
	keys := make([]string, 0, len(extra))
	for k := range extra {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if strings.ContainsAny(k, "\r\n") {
			return nil, "", inputErrorf("fishaudio: the form field %q has a line break in its name", k)
		}
		value := extra[k]
		if _, ok := value.(optional); ok {
			// An absent or null Opt, or a nil *Opt, is left out; a value is
			// sent as itself.
			v, ok := optGet(reflect.ValueOf(value))
			if !ok {
				continue
			}
			value = v.Interface()
		}
		if f := fileOf(value); f != nil {
			err = writeFile(w, k, *f)
		} else if value != nil {
			// A nil *File is a nil pointer here, and sends nothing.
			for _, text := range queryValues(reflect.ValueOf(value)) {
				if err = w.WriteField(k, text); err != nil {
					break
				}
			}
		}
		if err != nil {
			return nil, "", err
		}
	}
	if err := w.Close(); err != nil {
		return nil, "", err
	}
	return buf.Bytes(), w.FormDataContentType(), nil
}

// onlyCalls names the method that sets operation.only, by endpoint, for the
// message.
var onlyCalls = map[string]string{
	"POST /v1/agent/knowledge-sources": "CreateFromURL",
}

// checkOnly refuses, before any request, a call of a method with
// operation.only whose params are nil or leave a required field blank (a
// required field is a plain string). Nothing else is checked: the params
// type has no field for a refused field or a file, and the extra body fields
// are sent as on every other method, so a caller who overrides fields owns
// the result.
func checkOnly(op *operation) error {
	if v := reflect.ValueOf(op.params); !v.IsValid() || (v.Kind() == reflect.Pointer && v.IsNil()) {
		name := cmp.Or(onlyCalls[op.endpoint()], "this call")
		return inputErrorf("fishaudio: %s needs params: %s is required and cannot be blank", name, strings.Join(op.only.require, ", "))
	}
	given := map[string]bool{}
	_ = eachField(op.params, "form", func(field string, v reflect.Value) error {
		s, ok := v.Interface().(string)
		given[field] = ok && strings.TrimSpace(s) != ""
		return nil
	})
	for _, field := range op.only.require {
		if !given[field] {
			return inputErrorf("fishaudio: %s is required and cannot be blank", field)
		}
	}
	return nil
}

// fileOf returns the File that v is or points to, or nil.
func fileOf(v any) *File {
	switch f := v.(type) {
	case File:
		return &f
	case *File:
		return f
	}
	return nil
}

func writeFile(w *multipart.Writer, name string, f File) error {
	if f.Content == nil {
		return inputErrorf("fishaudio: %s has no Content. Pass the file's bytes, such as fishaudio.File{Name: \"faq.md\", Content: f} with f from os.Open", name)
	}
	if f.Name == "" {
		return inputErrorf("fishaudio: %s has no Name. The API needs the file name, such as \"faq.md\"", name)
	}
	if strings.ContainsAny(name+f.Name+f.ContentType, "\r\n") {
		return inputErrorf("fishaudio: %s: a field name, file name or content type cannot have a line break", name)
	}
	h := make(textproto.MIMEHeader)
	h.Set("Content-Disposition", fmt.Sprintf(`form-data; name="%s"; filename="%s"`, quoteEscaper.Replace(name), quoteEscaper.Replace(f.Name)))
	h.Set("Content-Type", f.contentType())
	part, err := w.CreatePart(h)
	if err != nil {
		return err
	}
	if _, err := io.Copy(part, f.Content); err != nil {
		return fmt.Errorf("fishaudio: cannot read %s: %w", name, err)
	}
	return nil
}
