//go:build go1.23

package fishaudio

import "iter"

// All returns the items of p and of the pages after it, for a range loop:
//
//	for agent, err := range page.All() {
//		if err != nil { … }
//	}
//
// An error ends the loop after it is yielded. It asks for the next page with
// the context of the List call.
func (p *Page[T]) All() iter.Seq2[T, error] {
	return func(yield func(T, error) bool) {
		it := p.Iter()
		for it.Next() {
			if !yield(it.Current(), nil) {
				return
			}
		}
		if err := it.Err(); err != nil {
			var zero T
			yield(zero, err)
		}
	}
}
