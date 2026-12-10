package fishaudio

import (
	"bytes"
	"fmt"
	"io"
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
	// text/plain, and anything else as application/octet-stream: the API
	// refuses a text file sent as binary.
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
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	err := eachField(op.params, "form", func(name string, v reflect.Value) error {
		if _, replaced := extra[name]; replaced {
			return nil
		}
		if _, ok := v.Interface().(optional); ok {
			out := v.MethodByName("Get").Call(nil)
			if !out[1].Bool() {
				return nil
			}
			v = out[0]
		}
		if v.Type() == fileType {
			return writeFile(w, name, v.Interface().(File))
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
			return nil, "", fmt.Errorf("fishaudio: the form field %q has a line break in its name", k)
		}
		switch v := extra[k].(type) {
		case nil:
		case File:
			err = writeFile(w, k, v)
		case *File:
			if v != nil {
				err = writeFile(w, k, *v)
			}
		default:
			for _, text := range queryValues(reflect.ValueOf(v)) {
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

func writeFile(w *multipart.Writer, name string, f File) error {
	if f.Content == nil {
		return fmt.Errorf("fishaudio: %s has no Content. Pass the file's bytes, such as fishaudio.File{Name: \"faq.md\", Content: f} with f from os.Open", name)
	}
	if f.Name == "" {
		return fmt.Errorf("fishaudio: %s has no Name. The API needs the file name, such as \"faq.md\"", name)
	}
	if strings.ContainsAny(name+f.Name+f.ContentType, "\r\n") {
		return fmt.Errorf("fishaudio: %s: a field name, file name or content type cannot have a line break", name)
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
