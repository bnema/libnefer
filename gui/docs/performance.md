# Performance

The renderer builds a frame only when something asks: input, a resize, `Invalidate`, `Wake` or `Deadline`. An idle window builds nothing. A frame runs your whole view, so keep the view cheap.

- Do slow work on another goroutine. Never read files or call the network in the view.
- Call `Invalidate` only when the data on screen changed.
- Use `VirtualList` or `Table` for long lists: they build only the visible rows. `Scroll` builds everything. Give the list a bounded height.
- Style with a style sheet and `Class`. `Inline` parses its CSS on every frame.
- Use `TextInt` for a label with a number, instead of `fmt.Sprintf`.
- Keep the same `CellGrid` pointer across frames: only changed rows are rebuilt.
- Pass the same `image.Image` value while its pixels do not change. For pixels that change all the time, use one `Video`.
- Call `Measure` when you open a surface, not on every frame.
- An indeterminate `Progress` redraws about every 16 ms. Stop building it when the work ends.

## Profile your view

Benchmark the view with [`guitest`](../README.md#test-a-view). It measures the view, styles and layout, not GPU work.

```go
for b.Loop() {
	r.Invalidate()
	if _, err := r.Render(&out, &m, view); err != nil {
		b.Fatal(err)
	}
}
```

```sh
go test -run '^$' -bench . -benchmem -memprofile mem.out
go tool pprof -sample_index=alloc_objects -top mem.out
```
