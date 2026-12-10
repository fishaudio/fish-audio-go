package fishaudio

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"reflect"
	"sort"
	"strings"
)

// RequestParams is what Client.Request sends besides the method and path.
type RequestParams struct {
	// Query holds the query parameters. A list is sent as one parameter per
	// item; a nil value, an absent Opt and a null Opt are left out.
	Query map[string]any
	// Body is sent as JSON. Not together with Form.
	Body any
	// Form is sent as multipart/form-data; a File value is a file.
	Form map[string]any
}

// Response is the answer to Client.Request: its status, headers and whole
// body.
type Response struct {
	StatusCode int
	Header     http.Header
	Body       []byte
}

// JSON decodes the body into v.
func (r *Response) JSON(v any) error { return json.Unmarshal(r.Body, v) }

// Request sends a request to an operation of the API that this version of
// the SDK has no method for, with the client's key, headers, timeouts and
// errors: an error status is an error, as for any other call. The body of a
// success is returned as it came, so it may be JSON, audio or anything else.
//
// A GET is sent again as the reads of client.Agents are; the SDK sends any
// other method once (net/http itself may send a HEAD, OPTIONS or TRACE again
// on a reused connection that closed).
//
// path is sent as written: escape an id you put in it with url.PathEscape.
//
//	resp, err := client.Request(ctx, "GET", "/v1/agent/llm-models", nil)
//	…
//	var models struct {
//		LLMModels []map[string]any `json:"llm_models"`
//	}
//	err = resp.JSON(&models)
func (c *Client) Request(ctx context.Context, method, path string, params *RequestParams, opts ...RequestOptions) (*Response, error) {
	// The API key goes along: only to the client's own base URL.
	if !strings.HasPrefix(path, "/") || strings.HasPrefix(path, "//") {
		return nil, fmt.Errorf("fishaudio: path must start with one \"/\", such as \"/model\": %q", path)
	}
	if strings.ContainsAny(path, "?#") {
		return nil, fmt.Errorf("fishaudio: put the query parameters of %q in RequestParams.Query, and escape a \"#\" in it as %%23", path)
	}
	method = strings.ToUpper(method)
	if method == "" {
		return nil, errors.New("fishaudio: Request needs a method, such as \"GET\"")
	}
	op := &operation{method: method, path: path, retry: retryNever}
	if method == http.MethodGet {
		op.retry = retryRead
	}
	if params == nil {
		params = &RequestParams{}
	}
	query := url.Values{}
	for k, v := range params.Query {
		if v != nil {
			query[k] = queryValues(reflect.ValueOf(v))
		}
	}
	op.rawQuery = query
	switch {
	case params.Body != nil && params.Form != nil:
		return nil, errors.New("fishaudio: pass Body (sent as JSON) or Form (sent as multipart/form-data), not both")
	case params.Body != nil || params.Form != nil:
		if method == http.MethodGet || method == http.MethodHead {
			return nil, fmt.Errorf("fishaudio: a %s request has no body. Use Query instead", method)
		}
	}
	switch {
	case params.Form != nil:
		op.body = "multipart"
		op.form = params.Form
	case params.Body != nil:
		data, err := json.Marshal(params.Body)
		if err != nil {
			return nil, fmt.Errorf("fishaudio: Body: %w", err)
		}
		op.body, op.raw = "raw", data
	}
	status, header, body, err := c.exchange(ctx, op, mergeOptions(opts))
	if err != nil {
		return nil, err
	}
	return &Response{StatusCode: status, Header: header, Body: body}, nil
}

// rawBody is a JSON body given whole, with the extra body fields added.
func rawBody(data []byte, extra map[string]any) ([]byte, error) {
	if len(extra) == 0 {
		return data, nil
	}
	var object map[string]json.RawMessage
	if json.Unmarshal(data, &object) != nil || object == nil {
		return nil, errors.New("fishaudio: AdditionalBodyParams need a Body that is a JSON object")
	}
	keys := make([]string, 0, len(object))
	for k := range object {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	fields := make([]jsonField, 0, len(keys))
	for _, k := range keys {
		fields = append(fields, jsonField{k, object[k]})
	}
	return writeObject(fields, extra)
}
