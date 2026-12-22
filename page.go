package fishaudio

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"math/big"
	"net/url"
	"strings"
)

// Page is one page of a list of the Agent API. Items holds this page's
// items; Iter, NextPage and (with Go 1.23 or later) All go on to the pages
// after it, which are requested as they are needed.
type Page[T any] struct {
	// Items are the items of this page. An item the API sent as null is
	// the zero value, and its RawJSON is "null".
	Items []T
	// HasMore is true when there are more pages.
	HasMore bool
	// NextCursor is the cursor of the next page; absent or null on the
	// last.
	NextCursor Opt[string]
	// Total is how many items there are on all pages, when the API counted
	// them.
	Total Opt[int]

	raw  json.RawMessage
	list *pageList[T]
	// seen are the cursors asked for on the way to this page.
	seen map[string]bool
}

// RawJSON returns the page as the API sent it, with every field.
func (p *Page[T]) RawJSON() json.RawMessage { return p.raw }

// Format prints the exported fields, as fmt would, each item by its own
// Format method; never RawJSON, which may hold a credential an item has.
func (p Page[T]) Format(f fmt.State, verb rune) { formatObject(f, verb, p) }

// LogValue gives log/slog the text %+v prints, each item by its own Format
// method; slog would otherwise write the items through MarshalJSON, with any
// credential an item has.
func (p Page[T]) LogValue() slog.Value { return slog.StringValue(fmt.Sprintf("%+v", p)) }

// pageList is what the pages of one list share: how to ask for the next one.
type pageList[T any] struct {
	ctx    context.Context
	client *Client
	op     operation
	items  string
	opts   []RequestOptions
}

// list sends op and returns its first page; the items are in the field items
// of the response.
func list[T any](ctx context.Context, c *Client, op *operation, items string, opts []RequestOptions) (*Page[T], error) {
	l := &pageList[T]{ctx: ctx, client: c, op: *op, items: items, opts: opts}
	page, err := l.fetch(ctx, op)
	if err != nil {
		return nil, err
	}
	page.seen = map[string]bool{}
	// The caller's own first cursor coming back would repeat the same pages.
	if q := buildQuery(op, mergeOptions(opts)); q.Get("cursor") != "" {
		page.seen[q.Get("cursor")] = true
	}
	return page, nil
}

func (l *pageList[T]) fetch(ctx context.Context, op *operation) (*Page[T], error) {
	status, header, body, err := l.client.exchange(ctx, op, mergeOptions(l.opts))
	if err != nil {
		return nil, err
	}
	if !isObject(body) {
		return nil, unexpected(op, status, header, body, "a body that is not a JSON object", l.client.credentials(l.opts))
	}
	var envelope map[string]json.RawMessage
	_ = json.Unmarshal(body, &envelope)
	items, ok := envelope[l.items]
	page := &Page[T]{raw: body, list: l}
	// A raw value from Unmarshal starts with its first byte. The item types
	// tolerate a value of another type, so the list fails only when it is
	// not a list.
	if !ok || len(items) == 0 || items[0] != '[' || json.Unmarshal(items, &page.Items) != nil {
		return nil, unexpected(op, status, header, body, fmt.Sprintf("no list in %q", l.items), l.client.credentials(l.opts))
	}
	// A paging field of another type counts as absent: the list ends.
	_ = json.Unmarshal(envelope["has_more"], &page.HasMore)
	_ = json.Unmarshal(envelope["next_cursor"], &page.NextCursor)
	if !page.NextCursor.IsSet() {
		page.NextCursor = wholeNumberCursor(envelope["next_cursor"])
	}
	_ = json.Unmarshal(envelope["total"], &page.Total)
	return page, nil
}

// NextPage returns the page after p, or nil and no error when p is the last.
// The list stops when HasMore is false, when there is no cursor, or when a
// cursor comes back that was asked for before.
func (p *Page[T]) NextPage(ctx context.Context) (*Page[T], error) {
	cursor, _ := p.NextCursor.Get()
	if p.list == nil || !p.HasMore || cursor == "" || p.seen[cursor] {
		return nil, nil
	}
	op := p.list.op
	// cursor and page exclude each other.
	op.query = url.Values{"cursor": {cursor}, "page": {""}}
	next, err := p.list.fetch(ctx, &op)
	if err != nil {
		// p is unchanged: NextPage may be called again.
		return nil, err
	}
	next.seen = make(map[string]bool, len(p.seen)+1)
	for k := range p.seen {
		next.seen[k] = true
	}
	next.seen[cursor] = true
	return next, nil
}

// Iter returns an iterator over the items of p and of the pages after it.
// It fetches the later pages with the context given to the List call; use
// NextPage(ctx) for a context per page.
func (p *Page[T]) Iter() *PageIter[T] { return &PageIter[T]{page: p, index: -1} }

// PageIter goes over the items of a list, page by page:
//
//	it := page.Iter()
//	for it.Next() {
//		agent := it.Current()
//	}
//	if err := it.Err(); err != nil { … }
type PageIter[T any] struct {
	page  *Page[T]
	index int
	err   error
}

// Next moves to the next item and reports whether there is one. It returns
// false at the end of the list and after an error.
func (it *PageIter[T]) Next() bool {
	for it.page != nil && it.err == nil {
		if it.index+1 < len(it.page.Items) {
			it.index++
			return true
		}
		var ctx context.Context
		if it.page.list != nil {
			ctx = it.page.list.ctx
		}
		if ctx == nil {
			ctx = context.Background()
		}
		it.page, it.err = it.page.NextPage(ctx)
		it.index = -1
	}
	return false
}

// Current returns the item Next moved to, or the zero value before the
// first Next and after Next returned false.
func (it *PageIter[T]) Current() T {
	if it.page == nil || it.index < 0 || it.index >= len(it.page.Items) {
		var zero T
		return zero
	}
	return it.page.Items[it.index]
}

// Err returns the error that ended the iteration, if any.
func (it *PageIter[T]) Err() error { return it.err }

// wholeNumberCursor reads a next_cursor sent as a JSON number, as Python and
// TypeScript do: a whole number (5, 5.0, 5e0, -0, or one past int64) is
// followed as its integer digits ("5", "0"); any other value ends the list.
func wholeNumberCursor(raw json.RawMessage) Opt[string] {
	var number json.Number
	text := strings.TrimSpace(string(raw))
	// The size limits keep a hostile exponent from costing time or memory.
	if len(text) > 64 || json.Unmarshal(raw, &number) != nil {
		return Opt[string]{}
	}
	if i := strings.IndexAny(text, "eE"); i >= 0 && len(strings.TrimLeft(text[i+1:], "+-")) > 2 {
		return Opt[string]{}
	}
	r, ok := new(big.Rat).SetString(number.String())
	if !ok || !r.IsInt() {
		return Opt[string]{}
	}
	return Value(r.Num().String())
}
